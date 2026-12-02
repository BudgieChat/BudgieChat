package call

import (
	"cmp"
	"slices"
	"time"
)

// candidate is someone whose voice may be forwarded: unmuted, mic track running.
type candidate struct {
	id      int64
	speakAt time.Time // zero: has not spoken yet
}

// pickActive returns the people to forward: everyone who spoke within hold, and
// while there is room under quiet, the rest too, so small calls never lose the
// first syllable. Speakers come first and keep their order, so the list only moves
// when someone starts or stops speaking, not with every packet.
func pickActive(prev []int64, cands []candidate, now time.Time, quiet int, hold time.Duration) []int64 {
	byID := make(map[int64]candidate, len(cands))
	for _, c := range cands {
		byID[c.id] = c
	}
	speaking := func(c candidate) bool { return !c.speakAt.IsZero() && now.Sub(c.speakAt) < hold }
	// most recent first; ties by id so the answer does not depend on map order
	order := slices.Clone(cands)
	slices.SortFunc(order, func(a, b candidate) int {
		if c := b.speakAt.Compare(a.speakAt); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	var list, stay []int64
	for _, id := range prev {
		if c, ok := byID[id]; ok && speaking(c) {
			list = append(list, id)
		} else if ok {
			stay = append(stay, id)
		}
	}
	for _, c := range order {
		if speaking(c) && !slices.Contains(prev, c.id) {
			list = append(list, c.id)
		}
	}
	// free places: the quiet who were in, who spoke last first, then the others
	slices.SortStableFunc(stay, func(a, b int64) int { return byID[b].speakAt.Compare(byID[a].speakAt) })
	for _, c := range order {
		if !speaking(c) && !slices.Contains(stay, c.id) {
			stay = append(stay, c.id)
		}
	}
	for _, id := range stay {
		if len(list) >= quiet {
			break
		}
		list = append(list, id)
	}
	return list
}

// assignSlots gives one listener the voices in want, skipping the listener's
// own. A voice that already has a slot keeps it. Zero is an empty slot.
func assignSlots(prev [audioSlots]int64, want []int64, self int64) [audioSlots]int64 {
	var keep []int64
	for _, id := range want {
		if id != self && len(keep) < audioSlots {
			keep = append(keep, id)
		}
	}
	var next [audioSlots]int64
	for i, id := range prev {
		if id != 0 && slices.Contains(keep, id) {
			next[i] = id
		}
	}
	for _, id := range keep {
		if slices.Contains(next[:], id) {
			continue
		}
		next[slices.Index(next[:], 0)] = id
	}
	return next
}
