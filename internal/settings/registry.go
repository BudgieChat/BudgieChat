// Package settings keeps the values an admin can change without a restart.
// Defaults live here; the settings table only holds values that differ.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// Def describes one setting. Default is an int or a string; a string is one
// line of at most Max bytes.
type Def struct {
	Default  any
	Min, Max int  // Max is the length of a string
	Secret   bool // the list never shows the value, only whether it is set
	Last4    bool // a secret whose last 4 characters the list shows, to tell which one it is
	Check    func(string) error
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
	"notify.away_after_s":          {Default: 900, Min: 60, Max: 86400},
	"notify.route_idle_s":          {Default: 120, Min: 10, Max: 3600},
	"notify.escalate_after_s":      {Default: 120, Min: 10, Max: 3600},
	"notify.recheck_s":             {Default: 60, Min: 10, Max: 3600},
	"notify.debounce_s":            {Default: 0, Min: 0, Max: 300},
	"notify.job_ttl_h":             {Default: 24, Min: 1, Max: 168},
	"sync.changes_retention_days":  {Default: 30, Min: 1, Max: 365},
	"write.burst":                  {Default: 10, Min: 1, Max: 1000},  // messages, edits, reactions, uploads and invites a user sends at once
	"write.per_min":                {Default: 60, Min: 1, Max: 6000},  // and a minute after that
	"reminder.max_pending":         {Default: 100, Min: 1, Max: 1000}, // reminders a user has waiting
	"webhook.per_s":                {Default: 10, Min: 1, Max: 1000},  // posts a webhook makes at once, and a second after that
	// the workspace's key from Budgie Cloud; PUSH_MODE=relay sends no push without one
	"push.relay_key": {Default: "", Max: 64, Secret: true, Last4: true, Check: relayKey},
	// mail goes out through the workspace's own smtp server; empty host means no mail
	"smtp.host":     {Default: "", Max: 253, Check: hostname},
	"smtp.port":     {Default: 587, Min: 1, Max: 65535}, // 465 is tls from the start, any other starttls
	"smtp.username": {Default: "", Max: 254},
	"smtp.password": {Default: "", Max: 256, Secret: true},
	"smtp.from":     {Default: "", Max: 254, Check: address},
	// where new uploads go; files already stored stay where their row says
	"files.storage": {Default: "disk", Max: 4, Check: oneOf("disk", "s3")},
	"s3.endpoint":   {Default: "", Max: 255, Check: endpoint},
	"s3.region":     {Default: "us-east-1", Max: 64, Check: hostname}, // r2 wants auto
	"s3.bucket":     {Default: "", Max: 63, Check: bucket},
	"s3.access_key": {Default: "", Max: 128},
	"s3.secret_key": {Default: "", Max: 256, Secret: true},
}

func relayKey(s string) error {
	rest, ok := strings.CutPrefix(s, "bdg_")
	if s != "" && (!ok || rest == "" || strings.Trim(rest, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "") {
		return errors.New("must be a key from Budgie Cloud, it starts with bdg_")
	}
	return nil
}

func oneOf(values ...string) func(string) error {
	return func(s string) error {
		if !slices.Contains(values, s) {
			return fmt.Errorf("must be one of %s", strings.Join(values, ", "))
		}
		return nil
	}
}

// endpoint is the s3 service's base url, without the bucket. Plain http only
// to a host on this machine or network: the files and the signed requests
// would cross the internet in the clear.
func endpoint(s string) error {
	u, err := url.Parse(s)
	if s != "" && (err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.User != nil || u.Fragment != "") {
		return errors.New("must be a url like https://s3.eu-central-1.amazonaws.com")
	}
	if s != "" && u.Scheme == "http" && !localHost(u.Hostname()) {
		return errors.New("must be https, or http to a local address like http://minio:9000")
	}
	return nil
}

// localHost is a loopback or private address, or a name only a local network
// resolves: one label (a docker service), .local, .internal or .localhost.
func localHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	return h != "" && !strings.Contains(h, ".") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".localhost")
}

func bucket(s string) error {
	if len(s) == 1 || len(s) == 2 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" {
		return errors.New("must be a bucket name: 3 to 63 lower case letters, digits, dots and dashes")
	}
	return nil
}

func hostname(s string) error {
	if s != "" && strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '.' || r == '-' || r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)))
	}) {
		return errors.New("must be a host name like smtp.gmail.com")
	}
	return nil
}

func address(s string) error {
	if a, err := mail.ParseAddress(s); s != "" && (err != nil || a.Address != s) {
		return errors.New("must be an email address")
	}
	return nil
}

// parse decodes a JSON value and checks it against the def.
func (d Def) parse(raw []byte) (any, error) {
	if _, ok := d.Default.(string); ok {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, errors.New("must be a string")
		}
		// these go into smtp lines and mail headers
		if len(s) > d.Max || strings.ContainsFunc(s, unicode.IsControl) {
			return nil, fmt.Errorf("must be at most %d characters on one line", d.Max)
		}
		if d.Check != nil {
			if err := d.Check(s); err != nil {
				return nil, err
			}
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
