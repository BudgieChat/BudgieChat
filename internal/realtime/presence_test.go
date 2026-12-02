package realtime

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	now := time.Now()
	away := 15 * time.Minute
	desk := func(idleS int, locked bool, ago time.Duration) device {
		return device{act: activity{IdleS: idleS, Locked: locked, at: now.Add(-ago)}}
	}
	phone := func(foreground bool) device {
		return device{mobile: true, act: activity{Foreground: foreground, at: now}}
	}
	tests := []struct {
		name    string
		devices []device
		want    string
	}{
		{"nothing open", nil, "offline"},
		{"desktop in use", []device{desk(5, false, 0)}, "online"},
		{"desktop idle 15 minutes", []device{desk(900, false, 0)}, "away"},
		{"desktop idle 14 minutes", []device{desk(840, false, 0)}, "online"},
		// the report is old: its idle time keeps growing
		{"idle 10 minutes, reported 6 minutes ago", []device{desk(600, false, 6*time.Minute)}, "away"},
		{"desktop locked", []device{desk(0, true, 0)}, "away"},
		{"phone in front", []device{phone(true)}, "online"},
		{"phone in background", []device{phone(false)}, "away"},
		{"away desktop, phone in front", []device{desk(0, true, 0), phone(true)}, "online"},
		{"two away devices", []device{desk(2000, false, 0), phone(false)}, "away"},
	}
	for _, tt := range tests {
		if got := status(tt.devices, now, away); got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.name, got, tt.want)
		}
	}
}

// events empties a fake connection's buffer.
func events(cn *conn) []string {
	var out []string
	for {
		select {
		case b := <-cn.send:
			out = append(out, string(b))
		default:
			return out
		}
	}
}

func TestPresenceEvents(t *testing.T) {
	h := newHub()
	watcher, _ := fake(h, 1, 1, 100, 16)
	h.handle(context.Background(), watcher, []byte(`{"type":"presence_sub","user_ids":["2","3"]}`))
	if got := events(watcher); !slices.Equal(got, []string{`{"statuses":{},"type":"presence_list"}`}) {
		t.Fatalf("first list: %v", got)
	}

	desk, _ := fakeDevice(h, 1, 2, 200, 16, device{act: activity{at: time.Now()}})
	h.handle(context.Background(), desk, []byte(`{"type":"activity","idle_s":0,"locked":true}`))
	h.handle(context.Background(), desk, []byte(`{"type":"activity","idle_s":5,"locked":true}`)) // still away: no event
	h.handle(context.Background(), desk, []byte(`not json`))
	h.handle(context.Background(), desk, []byte(`{"type":"something new"}`))
	want := []string{
		`{"type":"presence","user_id":"2","status":"online"}`,
		`{"type":"presence","user_id":"2","status":"away"}`,
	}
	if got := events(watcher); !slices.Equal(got, want) {
		t.Fatalf("events:\n got %v\nwant %v", got, want)
	}

	phone, _ := fakeDevice(h, 1, 2, 201, 16, device{mobile: true, act: activity{Foreground: true, at: time.Now()}})
	if got := h.Online([]int64{2, 3}); !slices.Equal(got, []int64{2}) {
		t.Fatalf("online: %v", got)
	}
	// a new subscriber gets the current status at once
	late, _ := fake(h, 1, 4, 400, 16)
	h.handle(context.Background(), late, []byte(`{"type":"presence_sub","user_ids":["2"]}`))
	if got := events(late); !slices.Equal(got, []string{`{"statuses":{"2":"online"},"type":"presence_list"}`}) {
		t.Fatalf("late list: %v", got)
	}

	// the watcher now watches only 3, so 2 going offline is not sent to it
	h.handle(context.Background(), watcher, []byte(`{"type":"presence_sub","user_ids":["3"]}`))
	events(watcher)
	h.remove(phone)
	h.remove(desk)
	if got := events(watcher); len(got) != 0 {
		t.Fatalf("unwatched user: %v", got)
	}
	if got := events(late); !slices.Equal(got, []string{`{"type":"presence","user_id":"2","status":"away"}`, `{"type":"presence","user_id":"2","status":"offline"}`}) {
		t.Fatalf("late events: %v", got)
	}
	h.remove(late)
	if _, ok := h.watchers[2]; ok {
		t.Fatal("watcher list not cleaned")
	}
}

func TestPresenceStaysInWorkspace(t *testing.T) {
	h := newHub()
	ctx := context.Background()
	outsider, _ := fake(h, 2, 50, 500, 16) // another workspace
	h.handle(ctx, outsider, []byte(`{"type":"presence_sub","user_ids":["1"]}`))
	events(outsider)

	user, _ := fakeDevice(h, 1, 1, 100, 16, device{act: activity{at: time.Now()}})
	h.handle(ctx, user, []byte(`{"type":"activity","locked":true}`))
	if got := events(outsider); len(got) != 0 {
		t.Fatalf("events across workspaces: %v", got)
	}
	h.handle(ctx, outsider, []byte(`{"type":"presence_sub","user_ids":["1"]}`))
	if got := events(outsider); !slices.Equal(got, []string{`{"statuses":{},"type":"presence_list"}`}) {
		t.Fatalf("list across workspaces: %v", got)
	}
}

func TestPresenceAcrossSocketsOfSameSession(t *testing.T) {
	h := newHub()
	ctx := context.Background()
	watcher, _ := fake(h, 1, 1, 100, 16)
	h.handle(ctx, watcher, []byte(`{"type":"presence_sub","user_ids":["2"]}`))
	events(watcher)

	phone := device{mobile: true, act: activity{Foreground: true, at: time.Now()}}
	old, _ := fakeDevice(h, 1, 2, 200, 16, phone)
	newSocket, _ := fakeDevice(h, 1, 2, 200, 16, phone)
	h.handle(ctx, old, []byte(`{"type":"activity","foreground":false}`))
	h.remove(old)
	h.handle(ctx, old, []byte(`{"type":"activity","foreground":false}`))
	h.handle(ctx, newSocket, []byte(`{"type":"activity","foreground":false}`))
	h.remove(newSocket)
	want := []string{
		`{"type":"presence","user_id":"2","status":"online"}`,
		`{"type":"presence","user_id":"2","status":"away"}`,
		`{"type":"presence","user_id":"2","status":"offline"}`,
	}
	if got := events(watcher); !slices.Equal(got, want) {
		t.Fatalf("presence changes: got %v, want %v", got, want)
	}
}
