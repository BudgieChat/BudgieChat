// Package id makes row ids: milliseconds since Epoch in the high bits and 22
// random bits below, so ids sort by time and two servers rarely pick the same one.
package id

import (
	"crypto/rand"
	"encoding/binary"
	"sync"
	"time"
)

// Epoch is 2026-01-01T00:00:00Z in unix milliseconds.
const Epoch int64 = 1767225600000

const randBits = 22

// Gen hands out ids that only grow. It is safe for concurrent use.
type Gen struct {
	mu   sync.Mutex
	last int64
	now  func() time.Time
	rand func() int64
}

// NewGen starts after last: no id it returns is <= last.
func NewGen(last int64) *Gen {
	return &Gen{last: last, now: time.Now, rand: random}
}

// Next is max(time based id, last id + 1).
func (g *Gen) Next() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	ms := max(g.now().UnixMilli()-Epoch, 0) // a clock before the epoch counts as 0
	g.last = max(ms<<randBits|g.rand()&(1<<randBits-1), g.last+1)
	return g.last
}

func random() int64 {
	var b [4]byte
	rand.Read(b[:]) // never fails
	return int64(binary.BigEndian.Uint32(b[:]))
}
