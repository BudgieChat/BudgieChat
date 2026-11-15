package channel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

// A session that ends after Require let the request in joins and leaves nothing.
func TestJoinLeaveAfterSessionEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	ch, err := db.Channels().Create(ctx, ws, "public", "general", admin)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(auth.Guard(db), nil, realtime.NewHub(func(int64) {}, func(int64) time.Duration { return time.Minute }))
	a := auth.New(db, func(int64) int { return 30 })
	// logout lands between Require and the handler's write
	ended := func(next http.HandlerFunc) http.Handler {
		return a.Require(func(w http.ResponseWriter, r *http.Request) {
			if err := db.Sessions().Delete(ctx, auth.FromContext(r.Context()).ID); err != nil {
				t.Fatal(err)
			}
			next(w, r)
		})
	}
	member := func() bool {
		ids, err := db.Channels().MemberIDs(ctx, ch)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids) == 1
	}
	try := func(path string, next http.HandlerFunc) int {
		token, err := auth.CreateSession(ctx, db, admin, "web", "test")
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", path, nil)
		req.SetPathValue("id", strconv.FormatInt(ch, 10))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		ended(next).ServeHTTP(rec, req)
		return rec.Code
	}

	if code := try("/api/channels/x/join", h.Join); code != 401 || member() {
		t.Fatalf("join: %d, member %v", code, member())
	}
	if err := db.Channels().AddMember(ctx, ch, admin, "mentions"); err != nil {
		t.Fatal(err)
	}
	if code := try("/api/channels/x/leave", h.Leave); code != 401 || !member() {
		t.Fatalf("leave: %d, member %v", code, member())
	}
}
