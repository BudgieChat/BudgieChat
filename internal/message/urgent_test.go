package message

import (
	"testing"
	"time"
)

func TestUrgentLimit(t *testing.T) {
	var u urgentLimit
	now := time.Now()
	if u.take(1, 9, now) != 0 {
		t.Fatal("first one waits")
	}
	if w := u.take(1, 9, now.Add(time.Minute)); w != 4*time.Minute {
		t.Fatalf("second one: %v", w)
	}
	if u.take(2, 9, now) != 0 || u.take(1, 8, now) != 0 {
		t.Fatal("another sender or dm waits")
	}
	u.undo(1, 9, now.Add(time.Second)) // not this booking
	if u.take(1, 9, now.Add(time.Minute)) == 0 {
		t.Fatal("undo of another booking freed it")
	}
	u.undo(1, 9, now)
	if u.take(1, 9, now.Add(time.Minute)) != 0 {
		t.Fatal("undo did not free it")
	}
	// old bookings go when a new one comes
	u.take(3, 9, now.Add(10*time.Minute))
	if len(u.last) != 1 {
		t.Fatalf("old bookings kept: %v", u.last)
	}
}
