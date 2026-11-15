package call

import (
	"cmp"
	"context"
	"log/slog"
	"time"

	"github.com/budgiechat/budgiechat/model"
)

const (
	endGrace       = 30 * time.Second // whoever comes back this soon is still in the same call
	maxQueuedLines = 256              // past it a line is lost; a call goes on without it
)

// drainWithin is all the time Close gives the queued lines: the sockets wait for it.
var drainWithin = 5 * time.Second

// Lines writes what a call leaves in its conversation; message.Handler is one.
type Lines interface {
	// DMSize says how many people a dm has, 0 for a channel.
	DMSize(ctx context.Context, ws, channel, user int64) (int, error)
	// WriteCall limits its own time, once its turn to write has come.
	WriteCall(ctx context.Context, ws, channel int64, line model.CallLine) error
}

// line is a CallLine on its way to the database.
type line struct {
	ws, channel int64
	body        model.CallLine
}

// record is what a call's lines need. It outlives its empty room by endGrace.
type record struct {
	ws, channel int64
	dmSize      int // 0 for a channel
	by          int64
	startedAt   time.Time
	leftAt      time.Time // when the last person so far went
	people      map[int64]struct{}
	together    bool // two people were in the room at once
}

// direct is a dm of two people.
func (c *record) direct() bool { return c.dmSize == 2 }

// left notes someone going. A lost socket went when it was lost, not when its grace ended.
func (c *record) left(p *peer, now time.Time) {
	if gone := cmp.Or(p.socketLost, now); gone.After(c.leftAt) {
		c.leftAt = gone
	}
}

// openRecordLocked goes on with the call nobody has come back to yet, or starts one.
// A dm of two gets its one line at the end, a dm with yourself none. In a dm of two
// the other one calling back into an unanswered call is a new call, so both are missed.
func (m *Manager) openRecordLocked(ws, channel, by int64, dmSize int, now time.Time) *record {
	if c := m.waiting[channel]; c != nil {
		delete(m.waiting, channel)
		if _, same := c.people[by]; !c.direct() || c.together || same {
			return c
		}
		m.endRecordLocked(c)
	}
	c := &record{ws: ws, channel: channel, dmSize: dmSize, by: by, startedAt: now, people: map[int64]struct{}{}}
	if !c.direct() && dmSize != 1 {
		m.queueLineLocked(c, model.CallLine{Event: "started", By: by})
	}
	return c
}

// closeRecordLocked runs when the room is empty. An empty reason is call_leave: the
// last person of a dm of two left on purpose, so nobody has to wait for a missed call.
// Everything else can still come back; Close ends what waits.
func (m *Manager) closeRecordLocked(c *record, reason string) {
	if c.direct() && reason == "" {
		m.endRecordLocked(c)
		return
	}
	m.waiting[c.channel] = c
}

func (m *Manager) endWaitingLocked(now time.Time) {
	for channel, c := range m.waiting {
		if now.Sub(c.leftAt) >= endGrace {
			delete(m.waiting, channel)
			m.endRecordLocked(c)
		}
	}
}

func (m *Manager) endRecordLocked(c *record) {
	if c.dmSize == 1 {
		return
	}
	seconds, people := int(c.leftAt.Sub(c.startedAt).Seconds()), len(c.people)
	m.queueLineLocked(c, model.CallLine{Event: "ended", By: c.by, Seconds: &seconds, People: &people,
		Missed: c.direct() && !c.together})
}

// queueLineLocked hands the line to lineLoop, in the order the calls went: the lock
// is held here, and a slow database must not hold it or the tick.
func (m *Manager) queueLineLocked(c *record, body model.CallLine) {
	if m.Lines == nil {
		return
	}
	select {
	case m.lines <- line{ws: c.ws, channel: c.channel, body: body}:
	default:
		slog.Warn("call: line lost", "channel", c.channel, "event", body.Event)
	}
}

// lineLoop writes the lines; what is queued at Close goes out while there is time.
// From Close on every write, also one already running, shares drainWithin.
func (m *Manager) lineLoop() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	within := drainWithin
	go func() {
		select {
		case <-m.stop:
		case <-ctx.Done():
			return
		}
		t := time.NewTimer(within)
		defer t.Stop()
		select {
		case <-t.C:
			cancel()
		case <-ctx.Done():
		}
	}()
	for {
		select {
		case l := <-m.lines:
			m.writeLine(ctx, l)
		case <-m.stop:
			for ctx.Err() == nil {
				select {
				case l := <-m.lines:
					m.writeLine(ctx, l)
				default:
					return
				}
			}
			return
		}
	}
}

func (m *Manager) writeLine(ctx context.Context, l line) {
	defer guard("line", l.body.By)
	if err := m.Lines.WriteCall(ctx, l.ws, l.channel, l.body); err != nil {
		slog.Error("call: line not written", "channel", l.channel, "event", l.body.Event, "err", err)
	}
}
