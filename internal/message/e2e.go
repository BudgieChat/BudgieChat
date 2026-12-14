package message

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Encrypted direct messages: the client sends an envelope instead of a body
// (see readEnvelope). The server never sees the text, so a body of
// "" goes to the search index, mentions and pushes.

var (
	errNotDM       = errors.New("only direct messages are encrypted")
	errDMEncrypted = errors.New("direct messages are encrypted; send the message encrypted")
	errKeysChanged = errors.New("a member's key changed; read their keys again and seal the message again")
)

// badEnvelope is an envelope readEnvelope turned away.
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
// character, and room for the file list.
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

// mayWrite checks a message for the channel's encryption, inside the
// transaction. A dm takes only encrypted messages, except budgie's own
// reminders; an envelope goes only to a dm.
func (h *Handler) mayWrite(ctx context.Context, tx store.Store, ws, channelID, userID int64, env []byte) error {
	a, err := tx.Channels().Access(ctx, ws, channelID, userID)
	switch {
	case err != nil:
		return err
	case env != nil && a.Kind != "dm":
		return errNotDM
	case env == nil && a.Kind == "dm":
		u, err := tx.Users().Get(ctx, userID)
		if err != nil {
			return err
		}
		if !u.Bot {
			return errDMEncrypted
		}
	}
	return nil
}

// seal stores the envelope of message m and returns m with it. It must be
// sealed to every active member as they are now: a member off or with a new
// key since makes it 409, and the client seals again.
func (h *Handler) seal(ctx context.Context, tx store.Store, sender int64, m model.Message, env []byte) (model.Message, error) {
	members, err := tx.Channels().MemberIDs(ctx, m.ChannelID)
	if err != nil {
		return m, err
	}
	keys, err := tx.Keys().Current(ctx, members)
	if err != nil {
		return m, err
	}
	stored, err := readEnvelope(env, sender, keys)
	if errors.Is(err, errKeysChanged) {
		return m, errKeysChanged
	}
	if err != nil {
		return m, badEnvelope{err}
	}
	if err := tx.Messages().SetE2E(ctx, m.ID, stored); err != nil {
		return m, err
	}
	return tx.Messages().Get(ctx, m.ID)
}

// sealFailed writes the answer for an error of mayWrite or seal; false for any other.
func sealFailed(w http.ResponseWriter, err error) bool {
	var bad badEnvelope
	switch {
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
