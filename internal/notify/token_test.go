package notify

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

// a stored token that breaks the platform's charset never reaches a sender, stays in the db and is logged.
func TestDeliverSkipsBadStoredTokens(t *testing.T) { // not parallel: swaps the logger
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	// small fixed ids: generated ids are far above them
	sid := int64(0)
	ins := func(hash, platform, tok string) int64 {
		var id int64
		sid++
		if err := db.DB().QueryRow(`INSERT INTO sessions (id, user_id, token_hash, platform, push_token) VALUES (?, ?, ?, ?, ?) RETURNING id`, sid, admin, hash, platform, tok).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	good := ins("a", "ios", "abc123")
	goodFCM := ins("b", "android", "fcm-token_1:x")
	bad := []int64{
		ins("c", "ios", "not hex"),
		ins("d", "android", "bad token!"),
		ins("e", "ios", "../../x"),
		ins("f", "android", "a\r\nb"),
	}
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f}
	toks, _ := db.Sessions().PushTokens(ctx, admin)
	if len(toks) != 6 {
		t.Fatalf("tokens: %d", len(toks))
	}
	check := func(what string) {
		t.Helper()
		if len(f.sent) != 2 {
			t.Fatalf("%s: %d requests: %+v", what, len(f.sent), f.sent)
		}
		for _, m := range f.sent {
			if m.Token != "abc123" && m.Token != "fcm-token_1:x" {
				t.Fatalf("%s: sent token %q", what, m.Token)
			}
		}
		f.sent = nil
	}
	d.Send(ctx, Push{WS: ws, UserID: admin, ChannelID: 4, MessageID: 9, Tokens: toks})
	check("send")
	d.Clear(ctx, ws, admin, 4, 0)
	check("clear")
	d.Digest(ctx, ws, admin, 3)
	check("digest")
	// nothing is deleted, the warning names the session
	var n int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&n)
	if n != 6 {
		t.Fatalf("rows with a token: %d", n)
	}
	for _, id := range bad {
		if !strings.Contains(logs.String(), "session="+strconv.FormatInt(id, 10)+"\n") && !strings.Contains(logs.String(), "session="+strconv.FormatInt(id, 10)+" ") {
			t.Errorf("no warning for session %d: %s", id, logs.String())
		}
	}
	if strings.Contains(logs.String(), "level=WARN msg=\"push skipped, bad token\" session="+strconv.FormatInt(good, 10)+"\n") || strings.Contains(logs.String(), "session="+strconv.FormatInt(goodFCM, 10)+"\n") {
		t.Errorf("warned for a good token: %s", logs.String())
	}
}
