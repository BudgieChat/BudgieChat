package pro

import (
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

// Host is what the server gives the routes of the Pro module.
type Host struct {
	// Store's write transactions check the session again, like every handler's
	Store store.Store
	// ToUsers sends an event to the users' sockets
	ToUsers func(users []int64, event map[string]any)
	// Licensed says if a Pro feature is on in the workspace right now
	Licensed func(ws int64, feature string) bool
}

// Session is who sent a request to a Pro route; the server checked the login.
type Session struct {
	UserID, WorkspaceID int64
}

func SessionOf(r *http.Request) Session {
	s := auth.FromContext(r.Context())
	return Session{UserID: s.UserID, WorkspaceID: s.WorkspaceID}
}

// The server's own answers, so Pro routes answer like every other route.
var (
	JSON     = httpx.JSON
	Error    = httpx.Error
	Decode   = httpx.Decode
	Internal = httpx.Internal
	NotFound = httpx.NotFound
	PathID   = httpx.PathID
)
