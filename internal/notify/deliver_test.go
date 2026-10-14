package notify

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

type fakeSender struct{ sent []push.Message }

func (f *fakeSender) Send(_ context.Context, m push.Message) error {
	f.sent = append(f.sent, m)
	if m.Token == "dead" {
		return push.ErrBadToken
	}
	return nil
}

func TestDeliver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	_, admin := testdb.Seed(t, db)
	var phone, tablet int64
	db.DB().QueryRow(`INSERT INTO sessions (user_id, token_hash, platform, push_token) VALUES (?, 'a', 'ios', 'alive') RETURNING id`, admin).Scan(&phone)
	db.DB().QueryRow(`INSERT INTO sessions (user_id, token_hash, platform, push_token) VALUES (?, 'b', 'android', 'dead') RETURNING id`, admin).Scan(&tablet)
	f := &fakeSender{}
	d := Deliverer{Store: db, Sender: f}

	d.Send(ctx, Push{UserID: admin, ChannelID: 4, MessageID: 9, ChannelName: "general", SenderName: "Bob",
		Body:   "hi <@" + itoa(admin) + "> **now**",
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "alive"}, {SessionID: tablet, Platform: "android", Value: "dead"}}})
	if len(f.sent) != 2 {
		t.Fatalf("sent %d", len(f.sent))
	}
	m := f.sent[0]
	if m.Title != "#general" || m.Body != "Bob: hi @Admin now" || m.Collapse != "c:4" || m.Data["message_id"] != "9" || m.Data["root_id"] != "" {
		t.Fatalf("channel push: %+v", m)
	}
	var left int
	db.DB().QueryRow("SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&left)
	if left != 1 {
		t.Fatalf("dead token not dropped: %d tokens left", left)
	}

	f.sent = nil
	d.Send(ctx, Push{ChannelID: 4, RootID: 7, DM: true, SenderName: "Bob", Body: strings.Repeat("ç", 300),
		Tokens: []Token{{SessionID: phone, Platform: "ios", Value: "alive"}}})
	m = f.sent[0]
	if m.Title != "Bob" || len([]rune(m.Body)) != maxPushText || !strings.HasSuffix(m.Body, "…") || m.Collapse != "t:7" || m.Data["root_id"] != "7" {
		t.Fatalf("dm push: %q %q %s", m.Title, m.Body, m.Collapse)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
