// Package license keeps each workspace's Pro license in memory and says which
// Pro features are on. The Pro module (package pro) checks the files; the open
// source build has none, so nothing is ever on there.
package license

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/store"
)

// Grace is how long Pro stays on after a license ends, so a late payment does
// not turn it off overnight.
const Grace = 10 * 24 * time.Hour

type Store struct {
	st      store.Store
	pro     pro.Pro // nil in the open source build
	hub     *realtime.Hub
	writeMu sync.Mutex // keeps memory in the same order as the table
	mu      sync.RWMutex
	by      map[int64]pro.License
	now     func() time.Time
}

// New is a store with no license loaded.
func New(st store.Store, p pro.Pro, hub *realtime.Hub) *Store {
	return &Store{st: st, pro: p, hub: hub, by: map[int64]pro.License{}, now: time.Now}
}

// Load checks every workspace's license file again. A file that does not check
// out any more is skipped with a warning: Pro is off there until a new upload.
func Load(ctx context.Context, st store.Store, p pro.Pro, hub *realtime.Hub) (*Store, error) {
	s := New(st, p, hub)
	if p == nil {
		return s, nil
	}
	ids, err := st.Workspaces().IDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		w, err := st.Workspaces().Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if w.License == "" {
			continue
		}
		l, err := p.Verify([]byte(w.License), w.UID)
		if err != nil {
			slog.Warn("license not loaded", "workspace", w.UID, "err", err)
			continue
		}
		s.by[id] = l
	}
	return s, nil
}

// On says if a Pro feature works in the workspace right now. A nil store is a build without Pro.
func (s *Store) On(ws int64, feature string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	l, ok := s.by[ws]
	s.mu.RUnlock()
	return ok && slices.Contains(l.Features, feature) && s.now().Before(l.ExpiresAt.Add(Grace))
}

// DNDRule is the Pro rule of d's mode while the workspace's license has it. nil for
// no dnd, plain dnd, or a mode that is off or unknown: d then works as plain dnd.
func (s *Store) DNDRule(ws int64, d *model.DND) func(since, now time.Time) (quiet bool, until time.Time) {
	if d == nil || d.Mode == "" || s.Pro() == nil {
		return nil
	}
	m, ok := s.pro.DNDModes()[d.Mode]
	if !ok || !s.On(ws, m.Feature) {
		return nil
	}
	return m.Quiet
}

// Built says if this binary has the Pro module in it.
func (s *Store) Built() bool { return s != nil && s.pro != nil }

// Pro is the Pro module, nil without it.
func (s *Store) Pro() pro.Pro {
	if s == nil {
		return nil
	}
	return s.pro
}

// Info is a license as GET /api/me shows it.
type Info struct {
	Customer   string    `json:"customer"`
	Plan       string    `json:"plan"`
	Features   []string  `json:"features"`
	ExpiresAt  time.Time `json:"expires_at"`
	GraceUntil time.Time `json:"grace_until"`
	On         bool      `json:"on"` // before grace_until
}

// Info is the workspace's license, nil for none.
func (s *Store) Info(ws int64) *Info {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	l, ok := s.by[ws]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	end := l.ExpiresAt.Add(Grace)
	return &Info{Customer: l.Customer, Plan: l.Plan, Features: l.Features, ExpiresAt: l.ExpiresAt,
		GraceUntil: end, On: s.now().Before(end)}
}

// HandlePut is PUT /api/admin/license {"license": "<file>"}; "" removes it.
// Clients hear license.updated and read /api/me again.
func (s *Store) HandlePut(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var req struct {
		License string `json:"license"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	file := strings.TrimSpace(req.License)
	ws, err := s.st.Workspaces().Get(ctx, sess.WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	var l pro.License
	if file != "" {
		if s.pro == nil {
			httpx.Error(w, http.StatusBadRequest, "invalid_license",
				"this build has no Pro code; install the official Budgie binary, the database stays as it is")
			return
		}
		if l, err = s.pro.Verify([]byte(file), ws.UID); err != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid_license", err.Error())
			return
		}
	}

	s.writeMu.Lock()
	err = s.st.Tx(ctx, func(tx store.Store) error {
		return tx.Workspaces().SetLicense(ctx, sess.WorkspaceID, file)
	})
	if err == nil {
		s.mu.Lock()
		if file == "" {
			delete(s.by, sess.WorkspaceID)
		} else {
			s.by[sess.WorkspaceID] = l
		}
		s.mu.Unlock()
	}
	s.writeMu.Unlock()
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	s.hub.ToWorkspace(sess.WorkspaceID, map[string]any{"type": "license.updated"})
	httpx.JSON(w, http.StatusOK, map[string]any{"license": s.Info(sess.WorkspaceID)})
}
