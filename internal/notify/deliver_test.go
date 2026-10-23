package notify

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

// the second try after a moment's trouble needs no real wait in tests
func init() { retryAfter = time.Millisecond }

type fakeSender struct{ sent []push.Message }

func (f *fakeSender) Send(_ context.Context, m push.Message) error {
	f.sent = append(f.sent, m)
	switch m.Token {
	case "dead":
		return push.ErrBadToken
	case "busy":
		return errors.New("fcm: 500")
	case "over":
		return push.ErrQuota
	}
	return nil
}

func TestDeliver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	w, _ := db.Workspaces().Get(ctx, ws)
	var phone, tablet int64
	db.DB().QueryRow(`INSERT INTO sessions (user_id, token_hash, platform, push_token) VALUES (?, 'a', 'ios', 'alive') RETURNING id`, admin).Scan(&phone)
	db.DB().QueryRow(`INSERT INTO sessions (user_id, token_hash, platform, push_token) VALUES (?, 'b', 'android', 'dead') RETURNING id`, admin).Scan(&tablet)
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f}

	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, MessageID: 9, ChannelName: "general", SenderName: "Bob",
		Body:   "hi <@" + itoa(admin) + "> **now**",
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "alive"}, {SessionID: tablet, Platform: "android", Value: "dead"}}})
	if len(f.sent) != 2 {
		t.Fatalf("sent %d", len(f.sent))
	}
	m := f.sent[0]
	if m.Title != "#general" || m.Body != "Bob: hi @Admin now" || m.Collapse != "c:"+w.UID+":4" || m.Data["message_id"] != "9" ||
		m.Data["root_id"] != "" || m.Data["workspace"] != w.UID || len(w.UID) != 32 {
		t.Fatalf("channel push: %+v", m)
	}
	var left int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&left)
	if left != 1 {
		t.Fatalf("dead token not dropped: %d tokens left", left)
	}

	f.sent = nil
	d.Send(ctx, Push{WS: ws, ChannelID: 4, RootID: 7, DM: true, SenderName: "Bob", Body: strings.Repeat("ç", 300),
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "alive"}}})
	m = f.sent[0]
	if m.Title != "Bob" || len([]rune(m.Body)) != maxPushText || !strings.HasSuffix(m.Body, "…") || m.Collapse != "t:"+w.UID+":7" || m.Data["root_id"] != "7" {
		t.Fatalf("dm push: %q %q %s", m.Title, m.Body, m.Collapse)
	}
}

// Only a dead token is dropped: an outage or a used up quota keeps it.
func TestDeliverKeepsTokensOnOtherErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	for _, tok := range []string{"busy", "over"} {
		db.DB().Exec(`INSERT INTO sessions (user_id, token_hash, platform, push_token) VALUES (?, ?, 'android', ?)`, admin, tok, tok)
	}
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f}
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: []Token{{SessionID: 1, Platform: "android", Value: "busy"}, {SessionID: 2, Platform: "android", Value: "over"}}})
	var left int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&left)
	if left != 2 || len(f.sent) != 2 {
		t.Fatalf("tokens left %d, sent %d", left, len(f.sent))
	}
}

// push.content decides what leaves the server, per workspace.
func TestDeliverContent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, _ := testdb.Seed(t, db)
	for content, want := range map[string][2]string{
		"none":   {"New message", ""},
		"sender": {"#general", "Bob: New message"},
		"full":   {"#general", "Bob: the secret plan"},
	} {
		f := &fakeSender{}
		var asked int64
		d := Deliverer{Store: db, Sender: f, Content: func(w int64) string { asked = w; return content }}
		d.Send(ctx, Push{WS: ws, ChannelID: 4, ChannelName: "general", SenderName: "Bob", Body: "the secret plan",
			Tokens: []Token{{Platform: "ios", Value: "alive"}}})
		if m := f.sent[0]; m.Title != want[0] || m.Body != want[1] || asked != ws {
			t.Errorf("%s: %q %q, asked for workspace %d", content, m.Title, m.Body, asked)
		}
	}
	// an encrypted dm has no text the server could show
	f := &fakeSender{}
	Deliverer{Store: db, Sender: f}.Send(ctx, Push{WS: ws, DM: true, Encrypted: true, SenderName: "Bob",
		Tokens: []Token{{Platform: "ios", Value: "alive"}}})
	if m := f.sent[0]; m.Title != "Bob" || m.Body != "New message" {
		t.Errorf("encrypted: %q %q", m.Title, m.Body)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// A moment's trouble gets one more try; a used up relay quota is quiet.
func TestDeliverRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	var tries []error
	errs := []error{fmt.Errorf("503: %w", push.ErrUnavailable), nil, fmt.Errorf("503: %w", push.ErrUnavailable), fmt.Errorf("503: %w", push.ErrUnavailable), push.ErrQuota}
	sender := senderFunc(func(context.Context, push.Message) error {
		err := errs[len(tries)]
		tries = append(tries, err)
		return err
	})
	d := Deliverer{Store: db, Sender: sender}
	tok := []Token{{Platform: "ios", Value: "x"}}
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // fails, then works
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // fails twice: given up
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // quota: no second try
	if len(tries) != 5 {
		t.Fatalf("tries: %v", tries)
	}
}

type senderFunc func(context.Context, push.Message) error

func (f senderFunc) Send(ctx context.Context, m push.Message) error { return f(ctx, m) }
