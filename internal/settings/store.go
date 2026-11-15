package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/budgiechat/budgiechat/store"
)

// Store keeps the overrides of every workspace in memory.
type Store struct {
	st      store.Store
	writeMu sync.Mutex // keeps memory in the same order as the table
	mu      sync.RWMutex
	vals    map[int64]map[string]any
}

// InvalidError is returned for an unknown key or a bad value.
type InvalidError struct{ Key, Reason string }

func (e *InvalidError) Error() string { return e.Key + ": " + e.Reason }

// Load reads the settings table. Rows that do not fit the registry any more are skipped.
func Load(ctx context.Context, st store.Store) (*Store, error) {
	s := &Store{st: st, vals: map[int64]map[string]any{}}
	rows, err := st.Settings().All(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		d, ok := Registry[r.Key]
		if !ok {
			slog.Warn("unknown setting in table, skipped", "key", r.Key)
			continue
		}
		v, err := d.parse(r.Value)
		if err != nil {
			slog.Warn("bad setting in table, default used", "key", r.Key, "err", err)
			continue
		}
		s.put(r.WorkspaceID, r.Key, v)
	}
	return s, nil
}

// Get returns the value of key for the workspace. It panics on an unknown key or wrong type.
func Get[T int | string](s *Store, ws int64, key string) T {
	v, ok := s.value(ws, key).(T)
	if !ok {
		panic(fmt.Sprintf("settings: %q is not a %T setting", key, v))
	}
	return v
}

func (s *Store) value(ws int64, key string) any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v, ok := s.vals[ws][key]; ok {
		return v
	}
	return Registry[key].Default
}

// Set checks all values first and writes them in one transaction.
// A value equal to the default removes the row.
func (s *Store) Set(ctx context.Context, ws, by int64, values map[string]json.RawMessage) error {
	parsed := map[string]any{}
	for key, raw := range values {
		d, ok := Registry[key]
		if !ok {
			return &InvalidError{key, "unknown setting"}
		}
		v, err := d.parse(raw)
		if err != nil {
			return &InvalidError{key, err.Error()}
		}
		parsed[key] = v
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	// the saved smtp password never goes to a new host; the admin types it again
	if h, ok := parsed["smtp.host"]; ok && h != s.value(ws, "smtp.host") {
		if _, ok := parsed["smtp.password"]; !ok {
			parsed["smtp.password"] = Registry["smtp.password"].Default
		}
	}
	err := s.st.Tx(ctx, func(tx store.Store) error {
		for key, v := range parsed {
			var err error
			if v == Registry[key].Default {
				err = tx.Settings().Delete(ctx, ws, key)
			} else {
				b, _ := json.Marshal(v)
				err = tx.Settings().Put(ctx, ws, key, b, by)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for key, v := range parsed {
		s.put(ws, key, v)
	}
	return nil
}

func (s *Store) put(ws int64, key string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v == Registry[key].Default {
		delete(s.vals[ws], key)
		return
	}
	if s.vals[ws] == nil {
		s.vals[ws] = map[string]any{}
	}
	s.vals[ws][key] = v
}
