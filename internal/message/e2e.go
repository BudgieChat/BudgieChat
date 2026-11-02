package message

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/store"
)

// Encrypted direct messages: the client sends an envelope instead of a body
// (see the Pro module's Check). The server never sees the text, so a body of
// "" goes to the search index, mentions and pushes.

var (
	errLicense     = errors.New("encrypted direct messages need Budgie Pro")
	errNotDM       = errors.New("only direct messages are encrypted")
	errDMEncrypted = errors.New("this direct message is encrypted; send the message encrypted")
	errKeysChanged = errors.New("a member's key changed; read their keys again and seal the message again")
)

// badEnvelope is an envelope the Pro module turned away.
type badEnvelope struct{ error }

// envelope is the e2e of a request, nil for a plain message.
func envelope(raw json.RawMessage) []byte {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return raw
}

// checkEnvelope writes a 400 and returns false for an envelope with a body, or
// one bigger than the longest message could make: base64 of up to 4 bytes a
// character, the keys and the file list.
func (h *Handler) checkEnvelope(w http.ResponseWriter, ws int64, body string, env []byte) bool {
	if env == nil {
		return true
	}
	if body != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "an encrypted message keeps its body in e2e")
		return false
	}
	if max := 6*settings.Get[int](h.settings, ws, "message.max_chars") + 64<<10; len(env) > max {
		httpx.Error(w, http.StatusBadRequest, "too_long", "e2e is longer than "+strconv.Itoa(max)+" bytes")
		return false
	}
	return true
}

// mayWrite checks a message for the channel's encryption, inside the transaction.
// With Pro on, an encrypted dm takes no plain text, and any dm none over https
// from a sender with a key, not even its first message: there the client can
// always encrypt. With Pro off a dm goes on in plain text; clients say so.
func (h *Handler) mayWrite(ctx context.Context, tx store.Store, ws, channelID, userID int64, env []byte, https bool) error {
	on := h.license.On(ws, license.EncryptedDMs)
	if env != nil && !on {
		return errLicense
	}
	a, err := tx.Channels().Access(ctx, ws, channelID, userID)
	switch {
	case err != nil:
		return err
	case env != nil && a.Kind != "dm":
		return errNotDM
	case env == nil && a.Encrypted && on:
		return errDMEncrypted
	case env == nil && a.Kind == "dm" && on && https:
		kids, err := tx.Keys().Current(ctx, []int64{userID})
		if err != nil {
			return err
		}
		if kids[userID] != 0 {
			return errDMEncrypted
		}
	}
	return nil
}

// seal stores the envelope of message m, once the Pro module read it, and
// returns m with it.
func (h *Handler) seal(ctx context.Context, tx store.Store, sender int64, m model.Message, env []byte) (model.Message, error) {
	members, err := tx.Channels().MemberIDs(ctx, m.ChannelID)
	if err != nil {
		return m, err
	}
	kids, err := tx.Keys().Current(ctx, members)
	if err != nil {
		return m, err
	}
	stored, keys, err := h.license.Pro().Check(env, sender, kids)
	if errors.Is(err, pro.ErrKeysChanged) {
		return m, errKeysChanged
	}
	if err != nil {
		return m, badEnvelope{err}
	}
	if err := tx.Messages().SetE2E(ctx, m.ID, stored, keys); err != nil {
		return m, err
	}
	return tx.Messages().Get(ctx, m.ID)
}

// sealFailed writes the answer for an error of mayWrite or seal; false for any other.
func sealFailed(w http.ResponseWriter, err error) bool {
	var bad badEnvelope
	switch {
	case errors.Is(err, errLicense):
		httpx.Error(w, http.StatusForbidden, "license_required", err.Error())
	case errors.Is(err, errNotDM):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, errDMEncrypted):
		httpx.Error(w, http.StatusConflict, "dm_encrypted", err.Error())
	case errors.Is(err, errKeysChanged):
		httpx.Error(w, http.StatusConflict, "keys_changed", err.Error())
	case errors.As(err, &bad):
		httpx.Error(w, http.StatusBadRequest, "invalid_input", bad.Error())
	default:
		return false
	}
	return true
}
