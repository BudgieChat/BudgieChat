package realtime

import (
	"context"
	"slices"
	"testing"
)

func TestTyping(t *testing.T) {
	ctx := context.Background()
	h := newHub()
	// user 9 is in no channel; channel 5 is open to the rest
	h.Access = func(_ context.Context, _, channelID, userID int64, _ bool) (bool, error) {
		return channelID == 5 && userID != 9, nil
	}
	ada, _ := fake(h, 1, 1, 100, 16)
	adaPhone, _ := fake(h, 1, 1, 101, 16)
	bob, _ := fake(h, 1, 2, 200, 16)
	carol, _ := fake(h, 1, 3, 300, 16)
	spy, _ := fake(h, 1, 9, 900, 16)

	h.handle(ctx, adaPhone, []byte(`{"type":"view","channel_id":"5"}`))
	h.handle(ctx, bob, []byte(`{"type":"view","channel_id":"5"}`))
	h.handle(ctx, carol, []byte(`{"type":"view","channel_id":"5","root_id":"70"}`)) // the thread, not the channel
	h.handle(ctx, spy, []byte(`{"type":"view","channel_id":"5"}`))                  // not allowed: views nothing

	h.handle(ctx, ada, []byte(`{"type":"typing","channel_id":"5"}`))
	want := []string{`{"type":"typing","channel_id":"5","user_id":"1"}`}
	if got := events(bob); !slices.Equal(got, want) {
		t.Fatalf("bob: %v", got)
	}
	for name, cn := range map[string]*conn{"ada's phone": adaPhone, "carol": carol, "spy": spy} {
		if got := events(cn); len(got) != 0 {
			t.Fatalf("%s got %v", name, got)
		}
	}

	// again right away: dropped, and no Access query for it
	h.Access = nil
	h.handle(ctx, ada, []byte(`{"type":"typing","channel_id":"5"}`))
	if got := events(bob); len(got) != 0 {
		t.Fatalf("typing faster than typingEvery: %v", got)
	}
	h.Access = func(_ context.Context, _, channelID, userID int64, _ bool) (bool, error) {
		return channelID == 5 && userID != 9, nil
	}

	h.handle(ctx, bob, []byte(`{"type":"typing","channel_id":"5","root_id":"70"}`))
	if got := events(carol); !slices.Equal(got, []string{`{"type":"typing","channel_id":"5","root_id":"70","user_id":"2"}`}) {
		t.Fatalf("carol in the thread: %v", got)
	}

	// typing where you may not write, or with no channel, goes nowhere
	h.handle(ctx, spy, []byte(`{"type":"typing","channel_id":"5"}`))
	h.handle(ctx, ada, []byte(`{"type":"typing"}`))
	if got := events(bob); len(got) != 0 {
		t.Fatalf("bob got %v", got)
	}

	// an empty view and a closed socket leave the lists
	h.handle(ctx, bob, []byte(`{"type":"view"}`))
	h.remove(adaPhone)
	h.remove(carol)
	if len(h.views) != 0 {
		t.Fatalf("views left: %v", h.views)
	}
}

// A removal between setView's Access check and its register leaves no view.
func TestViewRacingRemoval(t *testing.T) {
	ctx := context.Background()
	h := newHub()
	bob, _ := fake(h, 1, 2, 200, 16)
	ada, _ := fake(h, 1, 1, 100, 16)
	member := true
	h.Access = func(_ context.Context, _, _, userID int64, _ bool) (bool, error) {
		ok := userID != 2 || member
		if userID == 2 && member {
			// the check is done; bob is removed before the register
			member = false
			h.LeftChannel(2, 5)
		}
		return ok, nil
	}
	h.handle(ctx, bob, []byte(`{"type":"view","channel_id":"5"}`))
	h.handle(ctx, ada, []byte(`{"type":"typing","channel_id":"5"}`))
	if got := events(bob); len(got) != 0 {
		t.Fatalf("removed member got %v", got)
	}
}
