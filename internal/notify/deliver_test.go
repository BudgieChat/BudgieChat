package notify

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/push"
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
	db.DB().QueryRow(`INSERT INTO sessions (id, user_id, token_hash, platform, push_token) VALUES (1, ?, 'a', 'ios', 'a11ce') RETURNING id`, admin).Scan(&phone)
	db.DB().QueryRow(`INSERT INTO sessions (id, user_id, token_hash, platform, push_token) VALUES (2, ?, 'b', 'android', 'dead') RETURNING id`, admin).Scan(&tablet)
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f}

	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, MessageID: 9, Badge: 2,
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "a11ce"}, {SessionID: tablet, Platform: "android", Value: "dead"}}})
	if len(f.sent) != 2 {
		t.Fatalf("sent %d", len(f.sent))
	}
	m := f.sent[0]
	if m.Badge != 2 || m.Collapse != "c:"+w.UID+":4" || m.Data["message_id"] != "9" || m.Data["channel_id"] != "4" ||
		m.Data["root_id"] != "" || m.Data["workspace"] != w.UID || len(w.UID) != 32 {
		t.Fatalf("channel push: %+v", m)
	}
	var left int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&left)
	if left != 1 {
		t.Fatalf("dead token not dropped: %d tokens left", left)
	}

	f.sent = nil
	d.Send(ctx, Push{WS: ws, ChannelID: 4, RootID: 7, MessageID: 12,
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "a11ce"}}})
	m = f.sent[0]
	if m.Collapse != "t:"+w.UID+":7" || m.Data["root_id"] != "7" || m.Data["message_id"] != "12" || len(m.Data) != 4 {
		t.Fatalf("thread push: %+v", m)
	}
}

// Only a dead token is dropped: an outage or a used up quota keeps it.
func TestDeliverKeepsTokensOnOtherErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	for i, tok := range []string{"busy", "over"} {
		db.DB().Exec(`INSERT INTO sessions (id, user_id, token_hash, platform, push_token) VALUES (?, ?, ?, 'android', ?)`, i+1, admin, tok, tok)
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
	tok := []Token{{Platform: "ios", Value: "ab"}}
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // fails, then works
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // fails twice: given up
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, Tokens: tok}) // quota: no second try
	if len(tries) != 5 {
		t.Fatalf("tries: %v", tries)
	}
}

type senderFunc func(context.Context, push.Message) error

func (f senderFunc) Send(ctx context.Context, m push.Message) error { return f(ctx, m) }

func TestDeliverSendsTheWorkspaceKeyAndSkipsSilentlyWithoutOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	var session int64
	db.DB().QueryRow(`INSERT INTO sessions (id, user_id, token_hash, platform, push_token) VALUES (1, ?, 'a', 'ios', 'a11ce') RETURNING id`, admin).Scan(&session)
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f, RelayKey: func(id int64) string {
		if id != ws {
			t.Errorf("key of workspace %d", id)
		}
		return "bdg_K"
	}}
	tokens := []Token{{SessionID: session, Platform: "ios", Value: "a11ce"}}
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, MessageID: 9, Tokens: tokens})
	d.Clear(ctx, ws, admin, 4, 0)
	d.Digest(ctx, ws, admin, 3)
	if len(f.sent) != 3 {
		t.Fatalf("sent %d", len(f.sent))
	}
	for _, m := range f.sent {
		if m.RelayKey != "bdg_K" {
			t.Errorf("no key: %+v", m)
		}
	}
	// no key: the token stays, the push is gone
	none := Deliverer{Store: db, Sender: senderFunc(func(context.Context, push.Message) error { return push.ErrNoKey })}
	none.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, MessageID: 10, Tokens: tokens})
	var left int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token = 'a11ce'").Scan(&left)
	if left != 1 {
		t.Fatal("the token was dropped")
	}
}
