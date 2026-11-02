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

// pickActive returns up to n people to forward. Someone speaking takes a free
// place, or the place of whoever has been quiet longest, but not of anyone who
// spoke within hold. Free places go to everyone else, so small calls never lose
// the first syllable. Speakers come first, because a listener takes the head of
// the list; among themselves people keep their order, so the list only moves when
// someone starts or stops speaking, not with every packet.
func pickActive(prev []int64, cands []candidate, now time.Time, n int, hold time.Duration) []int64 {
	byID := make(map[int64]candidate, len(cands))
	for _, c := range cands {
		byID[c.id] = c
	}
	list := make([]int64, 0, n)
	for _, id := range prev {
		if _, ok := byID[id]; ok && len(list) < n {
			list = append(list, id)
		}
	}
	// most recent first; ties by id so the answer does not depend on map order
	order := slices.Clone(cands)
	slices.SortFunc(order, func(a, b candidate) int {
		if c := b.speakAt.Compare(a.speakAt); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	for _, c := range order {
		if slices.Contains(list, c.id) || c.speakAt.IsZero() || now.Sub(c.speakAt) >= hold {
			continue
		}
		if len(list) < n {
			list = append(list, c.id)
			continue
		}
		victim := -1
		for i, id := range list {
			if now.Sub(byID[id].speakAt) >= hold && (victim < 0 || byID[id].speakAt.Before(byID[list[victim]].speakAt)) {
				victim = i
			}
		}
		if victim >= 0 {
			list[victim] = c.id
		}
	}
	for _, c := range order {
		if len(list) >= n {
			break
		}
		if !slices.Contains(list, c.id) {
			list = append(list, c.id)
		}
	}
	speaking := func(id int64) bool {
		at := byID[id].speakAt
		return !at.IsZero() && now.Sub(at) < hold
	}
	slices.SortStableFunc(list, func(a, b int64) int {
		switch sa, sb := speaking(a), speaking(b); {
		case sa && !sb:
			return -1
		case sb && !sa:
			return 1
		}
		return 0
	})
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
