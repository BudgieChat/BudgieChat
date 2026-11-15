package settings

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

type item struct {
	Key     string `json:"key"`
	Value   any    `json:"value"`
	Default any    `json:"default"`
	Min     *int   `json:"min,omitempty"`
	Max     *int   `json:"max,omitempty"`
	Secret  bool   `json:"secret,omitempty"` // value is "" and set says whether there is one
	Set     bool   `json:"set,omitempty"`
	Last4   string `json:"last4,omitempty"`
}

// HandleList is GET /api/admin/settings: every key with its value, default and bounds.
func (s *Store) HandleList(w http.ResponseWriter, r *http.Request) {
	ws := auth.FromContext(r.Context()).WorkspaceID
	var items []item
	for _, key := range slices.Sorted(maps.Keys(Registry)) {
		d := Registry[key]
		it := item{Key: key, Value: s.value(ws, key), Default: d.Default, Min: &d.Min, Max: &d.Max, Secret: d.Secret}
		if d.Secret {
			if v, _ := it.Value.(string); d.Last4 && len(v) >= 4 {
				it.Last4 = v[len(v)-4:]
			}
			it.Set, it.Value = it.Value != d.Default, d.Default
		}
		items = append(items, it)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"settings": items})
}

// HandlePatch is PATCH /api/admin/settings with {key: value, ...}. All or nothing.
func (s *Store) HandlePatch(w http.ResponseWriter, r *http.Request) {
	sess := auth.FromContext(r.Context())
	var values map[string]json.RawMessage
	if !httpx.Decode(w, r, &values) {
		return
	}
	err := s.Set(r.Context(), sess.WorkspaceID, sess.UserID, values)
	var inv *InvalidError
	if errors.As(err, &inv) {
		httpx.Error(w, http.StatusBadRequest, "invalid_setting", inv.Error())
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	s.HandleList(w, r)
}
