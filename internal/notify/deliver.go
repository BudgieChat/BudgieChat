package notify

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

// Deliverer sends a worker's push to every phone of the user. A push holds
// only ids: no text, sender or channel name goes through the relay, Apple or
// Google. The app fetches the message with GET /api/messages/{id} and writes
// the notification itself.
type Deliverer struct {
	Store  store.Store
	Sender push.Sender
	// RelayKey gives the workspace's key for the relay; nil when pushes do not go through it
	RelayKey func(ws int64) string
}

var retryAfter = time.Second

// Send sends p to each token and drops tokens the platform says are dead.
func (d Deliverer) Send(ctx context.Context, p Push) {
	w, ok := d.workspace(ctx, p.WS)
	if !ok {
		return
	}
	uid := w.UID
	collapse := collapseID(uid, p.ChannelID, p.RootID)
	data := map[string]string{
		"workspace":  uid,
		"channel_id": strconv.FormatInt(p.ChannelID, 10),
		"message_id": strconv.FormatInt(p.MessageID, 10),
	}
	if p.RootID != 0 {
		data["root_id"] = strconv.FormatInt(p.RootID, 10)
	}
	for _, t := range p.Tokens {
		d.send(ctx, t, push.Message{Platform: t.Platform, Token: t.Value, Badge: p.Badge, Collapse: collapse, Data: data,
			RelaySecret: w.RelaySecret, RelayKey: d.key(p.WS)})
	}
}

// Digest tells the user's phones how many notifications a dnd mode's quiet phase
// kept back. The app writes "N unread messages" itself.
func (d Deliverer) Digest(ctx context.Context, ws, userID int64, count int) {
	w, ok := d.workspace(ctx, ws)
	if !ok {
		return
	}
	tokens, err := d.Store.Sessions().PushTokens(ctx, userID)
	var badge int
	if err == nil {
		badge, err = d.Store.Notify().Badge(ctx, userID)
	}
	if err != nil {
		slog.Warn("digest push not sent", "user", userID, "err", err)
		return
	}
	data := map[string]string{"workspace": w.UID, "kind": "digest", "count": strconv.Itoa(count)}
	for _, t := range tokens {
		d.send(ctx, t, push.Message{Platform: t.Platform, Token: t.Value, Badge: badge, Collapse: "d:" + w.UID, Data: data,
			RelaySecret: w.RelaySecret, RelayKey: d.key(ws)})
	}
}

// Clear takes the shown notifications of a channel (or thread) off the user's
// phones after they read it somewhere else, and sets the new badge.
func (d Deliverer) Clear(ctx context.Context, ws, userID, channelID, rootID int64) {
	w, ok := d.workspace(ctx, ws)
	if !ok {
		return
	}
	tokens, err := d.Store.Sessions().PushTokens(ctx, userID)
	var badge int
	if err == nil {
		badge, err = d.Store.Notify().Badge(ctx, userID)
	}
	if err != nil {
		slog.Warn("clear push not sent", "user", userID, "err", err)
		return
	}
	for _, t := range tokens {
		d.send(ctx, t, push.Message{Platform: t.Platform, Token: t.Value, Badge: badge, Clear: true, Collapse: collapseID(w.UID, channelID, rootID),
			Data: map[string]string{"workspace": w.UID}, RelaySecret: w.RelaySecret, RelayKey: d.key(ws)})
	}
}

func (d Deliverer) key(ws int64) string {
	if d.RelayKey == nil {
		return ""
	}
	return d.RelayKey(ws)
}

// workspace has the uid that every push carries and the secret that proves it to the relay.
func (d Deliverer) workspace(ctx context.Context, ws int64) (model.Workspace, bool) {
	w, err := d.Store.Workspaces().Get(ctx, ws)
	if err != nil {
		slog.Warn("push not sent, no workspace", "workspace", ws, "err", err)
		return w, false
	}
	return w, true
}

func (d Deliverer) send(ctx context.Context, t Token, m push.Message) {
	// old rows may hold junk the PUT now refuses; skip it but keep the row
	if !t.Valid() {
		slog.Warn("push skipped, bad token", "session", t.SessionID)
		return
	}
	err := d.Sender.Send(ctx, m)
	if errors.Is(err, push.ErrUnavailable) {
		// one more try; pushes go one at a time, so not more and not later
		select {
		case <-time.After(retryAfter):
			err = d.Sender.Send(ctx, m)
		case <-ctx.Done():
		}
	}
	if errors.Is(err, push.ErrQuota) || errors.Is(err, push.ErrNoKey) || errors.Is(err, push.ErrPaused) {
		return // the relay sender logged it
	}
	if errors.Is(err, push.ErrBadToken) {
		// only if it is still the same token; the app may have sent a new one
		// a dev build's sandbox token lands here too, so leave a trace
		slog.Info("push token dropped", "session", t.SessionID, "platform", t.Platform, "err", err)
		err = d.Store.Sessions().DropPushToken(ctx, t.SessionID, t.Value)
	}
	if err != nil {
		slog.Warn("push failed", "session", t.SessionID, "err", err)
	}
}

// collapseID groups the pushes of a channel, or of a thread. The workspace is in
// it: the apps of every server share one APNs topic, and channel 4 of one server
// must not replace or clear the push of channel 4 of another. At most 54 bytes,
// APNs takes 64.
func collapseID(uid string, channelID, rootID int64) string {
	if rootID != 0 {
		return "t:" + uid + ":" + strconv.FormatInt(rootID, 10)
	}
	return "c:" + uid + ":" + strconv.FormatInt(channelID, 10)
}
