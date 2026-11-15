package message

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Getting old messages back after a lost password. Whoever reset asks in each
// encrypted dm; another member checks a code with them, by phone or face to
// face, then seals the old message keys to the new kid page by page. The
// server never sees a message key: it only keeps what members send.

// maxKeyPage is how many keys one call moves
const maxKeyPage = 500

// maxMissing is how many whole messages one page of missing keys has
const maxMissing = 100

var errNoRequest = errors.New("no open key request")

// recoveryDM checks that the caller is in the encrypted dm of the path; it
// writes the answer and returns false otherwise.
func (h *Handler) recoveryDM(w http.ResponseWriter, r *http.Request) (auth.Session, int64, bool) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return s, 0, false
	}
	a, err := h.st.Channels().Access(r.Context(), s.WorkspaceID, id, s.UserID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!a.Member || a.Kind != "dm" || !a.Encrypted) {
		httpx.NotFound(w)
		return s, 0, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return s, 0, false
	}
	return s, id, true
}

// AskKeys is POST /api/dms/{id}/key-requests {"kid","again"}: the caller's newest
// kid, to which the others seal the old keys. A kid asked for before is asked
// again only with again, so every login can call this. The others hear
// key_request when a request opens.
func (h *Handler) AskKeys(w http.ResponseWriter, r *http.Request) {
	s, dm, ok := h.recoveryDM(w, r)
	if !ok {
		return
	}
	var body struct {
		Kid   string `json:"kid"`
		Again bool   `json:"again"`
	}
	if !httpx.Decode(w, r, &body) {
		return
	}
	ctx := r.Context()
	kids, err := h.st.Keys().Current(ctx, []int64{s.UserID})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// no key at all would make kid "0" pass
	if own, ok := kids[s.UserID]; !ok || body.Kid != strconv.FormatInt(own, 10) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "kid must be your newest key")
		return
	}
	var opened bool
	err = h.st.Tx(ctx, func(tx store.Store) (err error) {
		opened, err = tx.Keys().RequestKeys(ctx, dm, s.UserID, kids[s.UserID], body.Again)
		return err
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !opened {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.tellDM(r, dm, s.UserID, map[string]any{"type": "key_request", "channel_id": strconv.FormatInt(dm, 10),
		"user_id": strconv.FormatInt(s.UserID, 10), "kid": body.Kid})
	w.WriteHeader(http.StatusNoContent)
}

// KeyRequests is GET /api/key-requests: open requests in the caller's dms, their own too.
func (h *Handler) KeyRequests(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	list, err := h.st.Keys().KeyRequests(r.Context(), s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if list == nil {
		list = []model.KeyRequest{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"requests": list})
}

// openRequest finds the open request of user_id in the dm; kid, when given, must be its kid.
func (h *Handler) openRequest(w http.ResponseWriter, r *http.Request, dm int64, user, kid string) (int64, int64, bool) {
	u, err1 := strconv.ParseInt(user, 10, 64)
	want, err2 := strconv.ParseInt(kid, 10, 64)
	if err1 != nil || err2 != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "user_id and kid are needed")
		return 0, 0, false
	}
	got, err := h.st.Keys().KeyRequest(r.Context(), dm, u)
	if errors.Is(err, store.ErrNotFound) || err == nil && got != want {
		httpx.Error(w, http.StatusConflict, "no_key_request", "this person has no open request for this key")
		return 0, 0, false
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return 0, 0, false
	}
	return u, got, true
}

// MissingKeys is GET /api/dms/{id}/missing-keys?user_id=&kid=&after=&limit=: the
// dm's encrypted messages the requester has no key of, whole, with the
// caller's copies of their keys in them. Whole, so the caller's client checks
// each signature for this dm before it gives a key away: a server that slipped
// in another dm's message would get that message's key sealed to its own.
func (h *Handler) MissingKeys(w http.ResponseWriter, r *http.Request) {
	s, dm, ok := h.recoveryDM(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	user, kid, ok := h.openRequest(w, r, dm, q.Get("user_id"), q.Get("kid"))
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	limit := maxMissing
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 && v < maxMissing {
		limit = v
	}
	msgs, err := h.st.Keys().Held(r.Context(), dm, s.UserID, user, kid, after, limit+1)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[:limit]
	}
	if msgs == nil {
		msgs = []model.Message{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs, "has_more": more})
}

// GiveKeys is POST /api/dms/{id}/message-keys {"user_id","kid","keys":[{"message_id","enc"}]}:
// the keys sealed to the requester's kid. Someone else's request only. Each
// giver's copies are kept apart, so junk from one member blocks nobody.
func (h *Handler) GiveKeys(w http.ResponseWriter, r *http.Request) {
	s, dm, ok := h.recoveryDM(w, r)
	if !ok {
		return
	}
	var body struct {
		UserID string `json:"user_id"`
		Kid    string `json:"kid"`
		Keys   []struct {
			MessageID string `json:"message_id"`
			Enc       string `json:"enc"`
		} `json:"keys"`
	}
	if !httpx.Decode(w, r, &body) {
		return
	}
	// as a number: "07" is user 7 too
	if u, err := strconv.ParseInt(body.UserID, 10, 64); err == nil && u == s.UserID {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "someone else gives your keys back")
		return
	}
	if len(body.Keys) > maxKeyPage {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "at most 500 keys a call")
		return
	}
	keys := map[int64]string{}
	for _, k := range body.Keys {
		id, err := strconv.ParseInt(k.MessageID, 10, 64)
		if b, e := base64.StdEncoding.DecodeString(k.Enc); err != nil || e != nil || len(b) != 80 {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "each key needs a message_id and an 80 byte enc")
			return
		}
		keys[id] = k.Enc
	}
	user, kid, ok := h.openRequest(w, r, dm, body.UserID, body.Kid)
	if !ok {
		return
	}
	var added int
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) (err error) {
		// the request may have closed, or moved to a new kid, since openRequest read it
		if now, err := tx.Keys().KeyRequest(ctx, dm, user); err != nil || now != kid {
			return errors.Join(errNoRequest, err)
		}
		added, err = tx.Keys().AddMessageKeys(ctx, dm, user, kid, s.UserID, keys)
		return err
	})
	if errors.Is(err, errNoRequest) {
		httpx.Error(w, http.StatusConflict, "no_key_request", "this person has no open request for this key")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"added": added})
}

// CloseKeyRequest is DELETE /api/dms/{id}/key-requests/{user_id}. The requester ends
// their request for every member. Anyone else, given back or turned down, only
// hides it from themselves, so no member can end it for the rest; once every
// other member did, it ends. The requester hears key_request.given when the
// caller gave keys back, to load the dm again.
func (h *Handler) CloseKeyRequest(w http.ResponseWriter, r *http.Request) {
	s, dm, ok := h.recoveryDM(w, r)
	if !ok {
		return
	}
	user, ok := httpx.PathID(w, r, "user_id")
	if !ok {
		return
	}
	ctx := r.Context()
	closed := user == s.UserID
	var gave bool
	err := h.st.Tx(ctx, func(tx store.Store) error {
		if closed {
			return tx.Keys().CloseKeyRequest(ctx, dm, user)
		}
		kid, err := tx.Keys().KeyRequest(ctx, dm, user)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err == nil {
			gave, err = tx.Keys().Gave(ctx, dm, s.UserID, user, kid)
		}
		if err == nil {
			closed, err = tx.Keys().DismissKeyRequest(ctx, dm, user, s.UserID)
		}
		return err
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	ch, u := strconv.FormatInt(dm, 10), strconv.FormatInt(user, 10)
	if closed {
		h.tellDM(r, dm, 0, map[string]any{"type": "key_request.closed", "channel_id": ch, "user_id": u})
	} else if gave {
		h.hub.Publish([]int64{user}, map[string]any{"type": "key_request.given", "channel_id": ch, "user_id": u,
			"by": strconv.FormatInt(s.UserID, 10)}, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

// tellDM sends an event to the dm's members but one (0 for all).
func (h *Handler) tellDM(r *http.Request, dm, except int64, event map[string]any) {
	members, err := h.st.Channels().MemberIDs(r.Context(), dm)
	if err != nil {
		return
	}
	to := members[:0]
	for _, m := range members {
		if m != except {
			to = append(to, m)
		}
	}
	h.hub.Publish(to, event, nil)
}
