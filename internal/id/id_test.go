package id

import (
	"sync"
	"testing"
	"time"
)

func TestEpoch(t *testing.T) {
	if got := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(); got != Epoch {
		t.Fatalf("epoch %d, want %d", Epoch, got)
	}
}

func TestIncreasing(t *testing.T) {
	g := NewGen(0)
	prev := int64(0)
	for i := range 1_000_000 {
		v := g.Next()
		if v <= prev {
			t.Fatalf("id %d: %d after %d", i, v, prev)
		}
		prev = v
	}
}

func TestConcurrentUnique(t *testing.T) {
	g := NewGen(0)
	var mu sync.Mutex
	seen := map[int64]bool{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10_000 {
				v := g.Next()
				mu.Lock()
				if seen[v] {
					t.Errorf("id %d twice", v)
				}
				seen[v] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
}

func fixed(g *Gen, at time.Time, r int64) {
	g.now = func() time.Time { return at }
	g.rand = func() int64 { return r }
}

func TestTopBitsAreTheClock(t *testing.T) {
	g := NewGen(0)
	at := time.Date(2027, 3, 4, 5, 6, 7, 8_000_000, time.UTC)
	fixed(g, at, 0x2abcde)
	v := g.Next()
	if v>>22 != at.UnixMilli()-Epoch || v&(1<<22-1) != 0x2abcde {
		t.Fatalf("id %x: ms %d, low %x", v, v>>22, v&(1<<22-1))
	}
	// random bits above 22 are dropped
	fixed(g, at.Add(time.Second), -1)
	if v := g.Next(); v>>22 != at.Add(time.Second).UnixMilli()-Epoch || v&(1<<22-1) != 1<<22-1 {
		t.Fatalf("id %x", v)
	}
}

func TestClockBack(t *testing.T) {
	g := NewGen(0)
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	fixed(g, at, 5)
	a := g.Next()
	fixed(g, at.Add(-time.Hour), 7)
	b := g.Next()
	c := g.Next()
	if b != a+1 || c != b+1 {
		t.Fatalf("ids %d %d %d", a, b, c)
	}
}

func TestBeforeEpoch(t *testing.T) {
	g := NewGen(0)
	fixed(g, time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC), 0)
	if v := g.Next(); v <= 0 {
		t.Fatalf("id %d", v)
	}
	if v := g.Next(); v <= 0 {
		t.Fatalf("id %d", v)
	}
	// such a clock is the epoch: the id is just the random bits
	g = NewGen(0)
	fixed(g, time.Date(1999, 1, 1, 0, 0, 0, 0, time.UTC), 5)
	if v := g.Next(); v != 5 {
		t.Fatalf("id %d, want 5", v)
	}
}

func TestAfterLast(t *testing.T) {
	// last is an hour ahead of the clock
	last := (time.Now().Add(time.Hour).UnixMilli() - Epoch) << 22
	g := NewGen(last)
	for range 1000 {
		if v := g.Next(); v <= last {
			t.Fatalf("id %d <= last %d", v, last)
		}
	}
	// a clock far ahead of last gives a time based id, still above last
	g = NewGen(10)
	if v := g.Next(); v <= 10 || v < 1<<40 {
		t.Fatalf("id %d", v)
	}
}
