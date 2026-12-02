package call

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/model"
)

// fakeLines keeps the lines; a channel is a dm when sizes says so.
type fakeLines struct {
	mu      sync.Mutex
	sizes   map[int64]int
	sizeErr error
	failing bool
	block   chan struct{}
	slow    time.Duration
	written []model.CallLine
}

func (f *fakeLines) DMSize(ctx context.Context, ws, channel, user int64) (int, error) {
	return f.sizes[channel], f.sizeErr
}

func (f *fakeLines) WriteCall(ctx context.Context, ws, channel int64, l model.CallLine) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	time.Sleep(f.slow)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return errors.New("disk full")
	}
	f.written = append(f.written, l)
	return nil
}

func (f *fakeLines) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.written)
}

func (f *fakeLines) last() model.CallLine {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written[len(f.written)-1]
}

const (
	channelCall = 5
	dmOfTwo     = 6
	dmAlone     = 7
	groupDM     = 8
)

func newLinesEnv(t *testing.T) (*env, *fakeLines) {
	t.Helper()
	e := newEnv(t)
	f := &fakeLines{sizes: map[int64]int{dmOfTwo: 2, dmAlone: 1, groupDM: 3}}
	e.m.Lines = f
	return e, f
}

// enter joins without a media connection.
func (e *env) enter(user, channel int64) (realtime.Socket, string) {
	e.t.Helper()
	e.ready(user)
	s := e.socket(user)
	session, _ := e.offer(s, channel)
	return s, session
}

func (e *env) leave(s realtime.Socket, session string) {
	e.frame(s, "call_leave", map[string]any{"session": session})
}

// sinceEmpty runs the tick as if the room emptied this long ago.
func (e *env) sinceEmpty(d time.Duration) {
	e.m.tick(time.Now().Add(d))
}

func wantLines(t *testing.T, f *fakeLines, n int) {
	t.Helper()
	eventually(t, "lines", func() bool { return f.count() == n })
}

func checkEnded(t *testing.T, l model.CallLine, by int64, people int, missed bool) {
	t.Helper()
	if l.Event != "ended" || l.By != by || l.People == nil || *l.People != people || l.Seconds == nil || l.Missed != missed {
		t.Fatalf("ended line: %+v", l)
	}
}

func TestChannelCallWritesStartedAndEndedAfterTheWait(t *testing.T) {
	for _, channel := range []int64{channelCall, groupDM} {
		e, f := newLinesEnv(t)
		a, as := e.enter(1, channel)
		wantLines(t, f, 1)
		if l := f.last(); l.Event != "started" || l.By != 1 || l.Seconds != nil || l.People != nil || l.Missed {
			t.Fatalf("started line: %+v", l)
		}
		b, bs := e.enter(2, channel)
		e.leave(a, as)
		e.leave(b, bs)
		e.sinceEmpty(endGrace - time.Second)
		if f.count() != 1 {
			t.Fatalf("ended before the wait: %+v", f.last())
		}
		e.sinceEmpty(endGrace + time.Second)
		wantLines(t, f, 2)
		checkEnded(t, f.last(), 1, 2, false)
	}
}

func TestComingBackInTheWaitIsTheSameCall(t *testing.T) {
	e, f := newLinesEnv(t)
	a, as := e.enter(1, channelCall)
	wantLines(t, f, 1)
	e.leave(a, as)
	b, bs := e.enter(2, channelCall)
	e.leave(b, bs)
	a, as = e.enter(1, channelCall)
	e.leave(a, as)
	e.sinceEmpty(endGrace + time.Second)
	wantLines(t, f, 2)
	// started by the first one, and someone who came twice is one person
	checkEnded(t, f.last(), 1, 2, false)

	// after the wait it is a new call
	e.enter(3, channelCall)
	wantLines(t, f, 3)
	if l := f.last(); l.Event != "started" || l.By != 3 {
		t.Fatalf("new call: %+v", l)
	}
}

func TestSecondsLeaveOutTheWait(t *testing.T) {
	e, f := newLinesEnv(t)
	a, as := e.enter(1, channelCall)
	e.m.mu.Lock()
	e.m.rooms[channelCall].record.startedAt = time.Now().Add(-100 * time.Second)
	e.m.mu.Unlock()
	e.leave(a, as)
	e.sinceEmpty(endGrace + time.Hour)
	wantLines(t, f, 2)
	if s := *f.last().Seconds; s < 100 || s > 110 {
		t.Fatalf("seconds: %d", s)
	}
}

func TestALostSocketCountsFromWhenItWasLost(t *testing.T) {
	e, f := newLinesEnv(t)
	e.enter(1, channelCall)
	wantLines(t, f, 1)
	lost := time.Now().Add(-socketGrace)
	e.m.mu.Lock()
	e.m.rooms[channelCall].record.startedAt = lost.Add(-100 * time.Second)
	e.m.byUser[1].socketLost = lost
	e.m.mu.Unlock()
	e.m.removePeer(e.peer(1), endFailed)

	// the wait runs from the loss, so the grace of the socket is not added to it
	e.m.tick(lost.Add(endGrace - time.Second))
	if f.count() != 1 {
		t.Fatalf("ended too early: %+v", f.last())
	}
	e.m.tick(lost.Add(endGrace + time.Second))
	wantLines(t, f, 2)
	if s := *f.last().Seconds; s < 100 || s > 105 {
		t.Fatalf("seconds: %d", s)
	}
}

func TestDMOfTwoEndsWhenTheLastOneLeaves(t *testing.T) {
	e, f := newLinesEnv(t)

	// nobody answers
	a, as := e.enter(1, dmOfTwo)
	wantLines(t, f, 1)
	if l := f.last(); l.Event != "started" || l.By != 1 {
		t.Fatalf("started line: %+v", l)
	}
	e.leave(a, as)
	wantLines(t, f, 2)
	checkEnded(t, f.last(), 1, 1, true)

	// answered: the caller leaves and the call goes on with the other one
	a, as = e.enter(1, dmOfTwo)
	b, bs := e.enter(2, dmOfTwo)
	wantLines(t, f, 3)
	e.leave(a, as)
	e.m.mu.Lock()
	waiting := len(e.m.waiting)
	e.m.mu.Unlock()
	if waiting != 0 || f.count() != 3 {
		t.Fatalf("the call ended while someone is in: waiting %d, lines %d", waiting, f.count())
	}
	e.leave(b, bs)
	wantLines(t, f, 4)
	checkEnded(t, f.last(), 1, 2, false)
}

func TestDMOfTwoWaitsWhenTheConnectionIsLost(t *testing.T) {
	e, f := newLinesEnv(t)
	e.enter(1, dmOfTwo)
	wantLines(t, f, 1)
	e.m.removePeer(e.peer(1), endFailed)
	if f.count() != 1 {
		t.Fatalf("ended at once: %+v", f.last())
	}
	// back in time and answered: not a missed call and not a second call
	a, as := e.enter(1, dmOfTwo)
	b, bs := e.enter(2, dmOfTwo)
	e.leave(a, as)
	e.leave(b, bs)
	wantLines(t, f, 2)
	checkEnded(t, f.last(), 1, 2, false)

	e.enter(1, dmOfTwo)
	e.m.removePeer(e.peer(1), endFailed)
	e.sinceEmpty(endGrace + time.Second)
	wantLines(t, f, 4)
	checkEnded(t, f.last(), 1, 1, true)
}

// A calls and drops, B calls back in the wait and A never answers: two missed calls.
func TestCallBackInTheWaitIsTwoMissedCalls(t *testing.T) {
	e, f := newLinesEnv(t)
	e.enter(1, dmOfTwo)
	e.m.removePeer(e.peer(1), endFailed)
	b, bs := e.enter(2, dmOfTwo)
	e.leave(b, bs)
	wantLines(t, f, 4)
	f.mu.Lock()
	defer f.mu.Unlock()
	checkEnded(t, f.written[1], 1, 1, true)
	if l := f.written[2]; l.Event != "started" || l.By != 2 {
		t.Fatalf("second call: %+v", l)
	}
	checkEnded(t, f.written[3], 2, 1, true)
}

func TestJoiningAgainOnASocketIsNoNewCall(t *testing.T) {
	e, f := newLinesEnv(t)
	e.enter(1, dmOfTwo)
	e.enter(1, dmOfTwo)
	wantLines(t, f, 1)
	if f.count() != 1 {
		t.Fatalf("a line: %+v", f.last())
	}
	e.m.mu.Lock()
	people := len(e.m.rooms[dmOfTwo].record.people)
	waiting := len(e.m.waiting)
	e.m.mu.Unlock()
	if people != 1 || waiting != 0 {
		t.Fatalf("people %d, waiting %d", people, waiting)
	}
}

func TestDMWithYourselfWritesNothing(t *testing.T) {
	e, f := newLinesEnv(t)
	a, as := e.enter(1, dmAlone)
	e.leave(a, as)
	e.enter(1, dmAlone)
	e.m.removePeer(e.peer(1), endFailed)
	e.sinceEmpty(endGrace + time.Second)
	e.m.Close()
	if f.count() != 0 {
		t.Fatalf("a line: %+v", f.last())
	}
}

func TestCloseWritesTheEndOfEveryCall(t *testing.T) {
	e, f := newLinesEnv(t)
	e.enter(1, channelCall)
	e.enter(2, dmOfTwo)
	g, gs := e.enter(3, groupDM)
	e.leave(g, gs) // waits
	e.m.Close()
	started, ended, missed := 0, 0, 0
	for _, l := range f.written {
		switch {
		case l.Event == "started":
			started++
		case l.Missed:
			missed++
			checkEnded(t, l, 2, 1, true)
		default:
			ended++
		}
	}
	if started != 3 || ended != 2 || missed != 1 {
		t.Fatalf("lines after close: %+v", f.written)
	}
}

// A write stuck on the database gets drainWithin after Close, not forever.
func TestAStuckDatabaseDoesNotHoldUpClose(t *testing.T) {
	old := drainWithin
	drainWithin = 50 * time.Millisecond
	t.Cleanup(func() { drainWithin = old })
	e, f := newLinesEnv(t)
	f.block = make(chan struct{})
	defer close(f.block)
	e.enter(1, channelCall) // its started line blocks in WriteCall
	done := make(chan struct{})
	go func() {
		e.m.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close waits for a stuck write")
	}
}

func TestLineProblemsDoNotTouchTheCall(t *testing.T) {
	e, f := newLinesEnv(t)
	f.failing = true
	e.enter(1, channelCall)
	e.m.Close()
	if f.count() != 0 {
		t.Fatalf("written: %v", f.written)
	}

	// a stuck database loses lines past the queue and holds nobody up
	e, f = newLinesEnv(t)
	f.block = make(chan struct{})
	c := &record{ws: 1, channel: channelCall}
	done := make(chan struct{})
	go func() {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		for range maxQueuedLines + 5 {
			e.m.queueLineLocked(c, model.CallLine{Event: "started", By: 1})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(within):
		t.Fatal("the queue blocks")
	}
	close(f.block)
}

func TestASlowDatabaseDoesNotHoldUpClose(t *testing.T) {
	old := drainWithin
	drainWithin = 50 * time.Millisecond
	t.Cleanup(func() { drainWithin = old })
	e, f := newLinesEnv(t)
	f.slow = 100 * time.Millisecond
	c := &record{ws: 1, channel: channelCall}
	e.m.mu.Lock()
	for range 50 {
		e.m.queueLineLocked(c, model.CallLine{Event: "started", By: 1})
	}
	e.m.mu.Unlock()
	start := time.Now()
	e.m.Close()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("close took %v", d)
	}
}

func TestNoJoinWithoutKnowingTheConversation(t *testing.T) {
	e, f := newLinesEnv(t)
	f.sizeErr = errors.New("disk gone")
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "5", "ref": "r"})
	errs := e.hub.socketEvents(s.ID, "call.error")
	if len(errs) != 1 || errs[0]["code"] != errFailed || e.roomCount() != 0 {
		t.Fatalf("errors %v, rooms %d", errs, e.roomCount())
	}
}

func TestNoLinesWithoutAWriter(t *testing.T) {
	e := newEnv(t)
	s, session := e.enter(1, channelCall)
	e.leave(s, session)
	e.sinceEmpty(endGrace + time.Second)
}
