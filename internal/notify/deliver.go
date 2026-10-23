package notify

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const maxPushText = 200 // characters; the lock screen shows less anyway

// Deliverer sends a worker's push to every phone of the user.
type Deliverer struct {
	Store   store.Store
	Sender  push.Sender
	Content func(ws int64) string // push.content: full, sender or none
}

var retryAfter = time.Second

// Send formats p, sends it to each token and drops tokens the platform says are dead.
func (d Deliverer) Send(ctx context.Context, p Push) {
	w, ok := d.workspace(ctx, p.WS)
	if !ok {
		return
	}
	uid := w.UID
	title, body := d.text(ctx, p)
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
		d.send(ctx, t, push.Message{Platform: t.Platform, Token: t.Value, Title: title, Body: body, Badge: p.Badge, Collapse: collapse, Data: data,
			RelaySecret: w.RelaySecret})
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
			Data: map[string]string{"workspace": w.UID}, RelaySecret: w.RelaySecret})
	}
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
	err := d.Sender.Send(ctx, m)
	if errors.Is(err, push.ErrUnavailable) {
		// one more try; pushes go one at a time, so not more and not later
		select {
		case <-time.After(retryAfter):
			err = d.Sender.Send(ctx, m)
		case <-ctx.Done():
		}
	}
	if errors.Is(err, push.ErrQuota) {
		return // the relay sender logged it once for the day
	}
	if errors.Is(err, push.ErrBadToken) {
		// only if it is still the same token; the app may have sent a new one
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

// text is the title and body of a push. The message text is only read when push.content
// lets it out; mentions show the current names.
func (d Deliverer) text(ctx context.Context, p Push) (string, string) {
	content := "full"
	if d.Content != nil {
		content = d.Content(p.WS)
	}
	if content == "full" && p.Encrypted {
		content = "sender"
	}
	if content != "full" {
		return pushText(content, p, "")
	}
	tree := markdown.Parse(p.Body)
	users, _, _ := markdown.Mentions(tree)
	names := map[string]string{}
	if len(users) > 0 {
		byID, _ := d.Store.Users().Names(ctx, users) // no names: mentions show as ids
		for id, name := range byID {
			names[strconv.FormatInt(id, 10)] = name
		}
	}
	text := markdown.PlainText(tree, names)
	if utf8.RuneCountInString(text) > maxPushText {
		text = string([]rune(text)[:maxPushText-1]) + "…"
	}
	return pushText(content, p, text)
}

// pushText words a push for push.content. With a relay, everything here passes
// through it, so sender and none keep the message (and with none, who wrote it) out.
func pushText(content string, p Push, text string) (title, body string) {
	switch content {
	case "none":
		return "New message", ""
	case "sender":
		text = "New message"
	}
	if p.DM {
		return p.SenderName, text
	}
	return "#" + p.ChannelName, p.SenderName + ": " + text
}
