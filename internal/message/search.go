package message

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

const maxSearchWords = 10

// searchWithin is the longest a search holds a reader.
var searchWithin = 5 * time.Second

// searchWords splits what people type into words: only letters and digits
// pass, at most maxSearchWords. The store matches them as prefixes, so "deploy
// fri" finds "deployed on Friday".
func searchWords(q string) []string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	// a word twice only makes the match slower
	seen := map[string]bool{}
	words = slices.DeleteFunc(words, func(w string) bool {
		k := strings.ToLower(w)
		dup := seen[k]
		seen[k] = true
		return dup
	})
	if len(words) > maxSearchWords {
		words = words[:maxSearchWords]
	}
	return words
}

// Search is GET /api/search?q=...&before=<message_id>: newest first, 50 a page,
// only in channels the user is in.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	words := searchWords(r.URL.Query().Get("q"))
	if len(words) == 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "q has no words")
		return
	}
	before := int64(1<<63 - 1)
	if v := r.URL.Query().Get("before"); v != "" {
		var err error
		if before, err = strconv.ParseInt(v, 10, 64); err != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "before must be a message id")
			return
		}
	}
	const limit = 50
	// waiting for a turn and the search itself, together
	ctx, cancel := context.WithTimeout(r.Context(), searchWithin)
	defer cancel()
	select {
	case h.searching <- struct{}{}:
		defer func() { <-h.searching }()
	case <-ctx.Done():
		httpx.Error(w, http.StatusServiceUnavailable, "busy", "the server is busy, try again")
		return
	}
	msgs, err := h.st.Messages().Search(ctx, s.UserID, words, before, limit+1)
	if err != nil && ctx.Err() != nil && r.Context().Err() == nil {
		httpx.Error(w, http.StatusServiceUnavailable, "busy", "the search took too long, try more words")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	// encrypted messages are not in the index; hidden anyway, like every other read
	for i := range msgs {
		h.hide(s.WorkspaceID, &msgs[i])
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs, "has_more": hasMore})
}
