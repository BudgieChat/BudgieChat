package message

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// hookUser makes a webhook in the channel and returns its bot user.
func hookUser(t *testing.T, h *Handler, ws, ch, by int64) int64 {
	t.Helper()
	hook, err := h.st.Channels().CreateHook(context.Background(), ws, ch, "CI", []byte(uuid()), nil, by)
	if err != nil {
		t.Fatal(err)
	}
	return hook.UserID
}

func TestWriteHook(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 1)
	ch := channels[0]
	bob, err := db.Users().Create(ctx, s.WorkspaceID, "bob@example.com", "Bob", "", "x", "member")
	if err == nil {
		err = db.Channels().AddMember(ctx, ch, bob.ID, "all")
	}
	if err != nil {
		t.Fatal(err)
	}
	bot := hookUser(t, h, s.WorkspaceID, ch, s.UserID)

	if err := h.WriteHook(ctx, s.WorkspaceID, ch, bot, "build <@1> failed"); err != nil {
		t.Fatal(err)
	}
	if member := ints(t, db, "SELECT count(*) FROM channel_members WHERE user_id = ?", bot); member[0] != 0 {
		t.Fatal("the hook user became a member")
	}
	msgs, err := db.Messages().Page(ctx, ch, 1<<62, 10)
	if err != nil || len(msgs) != 1 || msgs[0].UserID != bot || msgs[0].Body != "build <@1> failed" || msgs[0].ParentID != nil {
		t.Fatalf("stored: %+v %v", msgs, err)
	}
	if seq := ints(t, db, "SELECT last_seq FROM channels WHERE id = ?", ch); seq[0] != 1 {
		t.Fatalf("seq %v", seq)
	}
	if rev := ints(t, db, "SELECT count(*) FROM changes WHERE message_id = ?", msgs[0].ID); rev[0] != 1 {
		t.Fatal("no change recorded")
	}
	// bob listens to everything, so he gets a push; the mention is just text
	if jobs := ints(t, db, "SELECT user_id FROM notify_jobs WHERE channel_id = ?", ch); len(jobs) != 1 || jobs[0] != bob.ID {
		t.Fatalf("push jobs %v", jobs)
	}
	if n := ints(t, db, "SELECT count(*) FROM mentions"); n[0] != 0 {
		t.Fatal("a hook message wrote mentions")
	}
}

// a long body is cut on a rune, never refused
func TestWriteHookCut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 1)
	bot := hookUser(t, h, s.WorkspaceID, channels[0], s.UserID)
	const max = 20000 // message.max_chars default

	for _, body := range []string{
		strings.Repeat("a", 25000),
		strings.Repeat("a", max-2) + strings.Repeat("ğ😀", 100), // multibyte runes at the cut
		strings.Repeat("😀", max+1),
	} {
		if err := h.WriteHook(ctx, s.WorkspaceID, channels[0], bot, body); err != nil {
			t.Fatal(err)
		}
		msgs, err := db.Messages().Page(ctx, channels[0], 1<<62, 1)
		if err != nil {
			t.Fatal(err)
		}
		got := msgs[0].Body
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) != max || !strings.HasSuffix(got, "…") ||
			!strings.HasPrefix(body, strings.TrimSuffix(got, "…")) {
			t.Fatalf("cut: %d runes, valid %v, ends %q", utf8.RuneCountInString(got), utf8.ValidString(got), got[len(got)-8:])
		}
	}
	// exactly max stays as it is
	body := strings.Repeat("ğ", max)
	if err := h.WriteHook(ctx, s.WorkspaceID, channels[0], bot, body); err != nil {
		t.Fatal(err)
	}
	if msgs, _ := db.Messages().Page(ctx, channels[0], 1<<62, 1); msgs[0].Body != body {
		t.Fatal("a body of max_chars was cut")
	}
}

func TestWriteHookClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 3)
	ws := s.WorkspaceID
	archived, encrypted := channels[0], channels[1]
	db.DB().Exec("UPDATE channels SET archived_at = 1 WHERE id = ?", archived)
	db.DB().Exec("UPDATE channels SET encrypted = 1 WHERE id = ?", encrypted)
	dm, _, err := db.Channels().OpenDM(ctx, ws, "dm-key", s.UserID, []int64{s.UserID})
	if err != nil {
		t.Fatal(err)
	}
	for name, ch := range map[string]int64{"archived": archived, "encrypted": encrypted, "dm": dm} {
		bot := hookUser(t, h, ws, ch, s.UserID)
		if err := h.WriteHook(ctx, ws, ch, bot, "hi"); !errors.Is(err, ErrHookClosed) {
			t.Fatalf("%s: %v", name, err)
		}
		if n := ints(t, db, "SELECT count(*) FROM messages WHERE channel_id = ?", ch); n[0] != 0 {
			t.Fatalf("%s: %d messages written", name, n[0])
		}
	}
	// a channel of another workspace is not found
	if err := h.WriteHook(ctx, ws+1, channels[2], 1, "hi"); err == nil {
		t.Fatal("wrote into another workspace's channel")
	}
}
