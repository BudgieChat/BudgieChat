package message

import (
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

const maxSearchWords = 10

// searchWords splits what people type into words: only letters and digits
// pass, at most maxSearchWords. The store matches them as prefixes, so "deploy
// fri" finds "deployed on Friday".
func searchWords(q string) []string {
	words := strings.FieldsFunc(q, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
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
	msgs, err := h.st.Messages().Search(r.Context(), s.UserID, words, before, limit+1)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}
	h.render(s.WorkspaceID, msgs)
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs, "has_more": hasMore})
}
