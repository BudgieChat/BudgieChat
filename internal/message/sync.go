package message

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// Sync is GET /api/sync?since=<rev>&limit=200. It returns the current state of
// every message changed after since, in the channels the user is in, once each.
// When the log cannot answer, it returns reset and the rev to start from;
// the client then loads its channels again.
func (h *Handler) Sync(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	q := r.URL.Query()
	since, err := strconv.ParseInt(q.Get("since"), 10, 64)
	if err != nil || since < 0 {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "since must be a rev")
		return
	}
	limit := 200
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 500 {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "limit must be 1 to 500")
			return
		}
	}

	ctx := r.Context()
	oldest, newest, err := h.st.Messages().ChangeRange(ctx, s.WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// the rev the client saw was cleaned up, the client is ahead of a server restored
	// from a backup, or the log is empty and the client has seen something
	if newest == nil && since > 0 || newest != nil && (since < *oldest || since > *newest) {
		var rev int64
		if newest != nil {
			rev = *newest
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"reset": true, "rev": rev})
		return
	}

	list, err := h.st.Messages().Changes(ctx, s.WorkspaceID, since, s.UserID, limit+1)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
	}
	msgs := make([]Message, len(list))
	for i := range list {
		msgs[i] = list[i].Message
	}
	h.render(s.WorkspaceID, msgs)
	for i := range list {
		list[i].Message = msgs[i]
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"changes": list, "has_more": hasMore})
}

// PruneChanges deletes changes older than sync.changes_retention_days. Run it daily.
// ponytail: one DELETE per workspace; batch it if a big hosted workspace makes it slow
func PruneChanges(ctx context.Context, st store.Store, set *settings.Store) error {
	workspaces, err := st.Workspaces().IDs(ctx)
	if err != nil {
		return err
	}
	for _, ws := range workspaces {
		days := settings.Get[int](set, ws, "sync.changes_retention_days")
		if err := st.Messages().PruneChanges(ctx, ws, time.Now().Add(-time.Duration(days)*24*time.Hour)); err != nil {
			return err
		}
	}
	return nil
}
