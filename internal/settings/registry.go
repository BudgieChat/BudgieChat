// Package settings keeps the values an admin can change without a restart.
// Defaults live here; the settings table only holds values that differ.
package settings

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Def describes one setting. Default is an int or a string.
type Def struct {
	Default  any
	Min, Max int      // ints only
	Enum     []string // strings only
}

var Registry = map[string]Def{
	"upload.max_file_mb":           {Default: 50, Min: 1, Max: 2048},
	"upload.max_files_per_message": {Default: 10, Min: 1, Max: 50},
	"upload.image_max_px":          {Default: 2048, Min: 512, Max: 8192},
	"storage.quota_gb":             {Default: 50, Min: 0, Max: 100000}, // 0 means no quota
	"avatar.max_kb":                {Default: 1024, Min: 64, Max: 10240},
	"avatar.max_px":                {Default: 1024, Min: 128, Max: 4096},
	"message.max_chars":            {Default: 20000, Min: 500, Max: 100000},
	"dm.max_members":               {Default: 9, Min: 2, Max: 9}, // you included
	"auth.login_attempts_per_15m":  {Default: 10, Min: 3, Max: 1000},
	"auth.session_idle_days":       {Default: 90, Min: 1, Max: 3650},
	"push.content":                 {Default: "full", Enum: []string{"full", "sender", "none"}},
	"notify.away_after_s":          {Default: 900, Min: 60, Max: 86400},
	"notify.route_idle_s":          {Default: 120, Min: 10, Max: 3600},
	"notify.escalate_after_s":      {Default: 120, Min: 10, Max: 3600},
	"notify.recheck_s":             {Default: 60, Min: 10, Max: 3600},
	"notify.debounce_s":            {Default: 10, Min: 0, Max: 300},
	"notify.job_ttl_h":             {Default: 24, Min: 1, Max: 168},
	"sync.changes_retention_days":  {Default: 30, Min: 1, Max: 365},
	"write.burst":                  {Default: 10, Min: 1, Max: 1000}, // messages, edits, reactions, uploads and invites a user sends at once
	"write.per_min":                {Default: 60, Min: 1, Max: 6000}, // and a minute after that
}

// parse decodes a JSON value and checks it against the def.
func (d Def) parse(raw []byte) (any, error) {
	if _, ok := d.Default.(string); ok {
		var s string
		if json.Unmarshal(raw, &s) != nil || !slices.Contains(d.Enum, s) {
			return nil, fmt.Errorf("must be one of %s", strings.Join(d.Enum, ", "))
		}
		return s, nil
	}
	var n *int // stays nil for json null
	if json.Unmarshal(raw, &n) != nil || n == nil {
		return nil, fmt.Errorf("must be an integer")
	}
	if *n < d.Min || *n > d.Max {
		return nil, fmt.Errorf("must be between %d and %d", d.Min, d.Max)
	}
	return *n, nil
}
