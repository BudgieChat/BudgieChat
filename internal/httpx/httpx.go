// Package httpx has the JSON helpers every handler uses.
// Errors look like {"error": "code", "message": "text for people"}.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxBody = 1 << 20

// bodyWithin is how long a client has to send a JSON body.
var bodyWithin = 30 * time.Second

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func Error(w http.ResponseWriter, status int, code, msg string) {
	JSON(w, status, map[string]string{"error": code, "message": msg})
}

// ErrSessionEnded: the session went away while the request ran (logout, reset,
// deactivation). Every handler ends up in Internal with it, so the 401 is there.
var ErrSessionEnded = errors.New("session ended")

// Internal logs err and hides it from the client.
func Internal(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrSessionEnded) {
		Error(w, http.StatusUnauthorized, "unauthorized", "log in first")
		return
	}
	// the route, not the path: a path like /api/invites/{token}/accept carries a secret
	slog.Error("request failed", "method", r.Method, "route", r.Pattern, "err", err)
	Error(w, http.StatusInternalServerError, "internal", "something went wrong")
}

// Decode reads a JSON body into v; an empty body leaves v as it is.
// On failure it writes a 400, or a 413 over 1 MB, and returns false.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	// the deadline stays: net/http still reads the rest of the body after the
	// handler. So a JSON request also gets its ctx canceled after bodyWithin,
	// far longer than any of them runs. The recorder in tests has no deadline.
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyWithin))
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(v)
	if _, big := errors.AsType[*http.MaxBytesError](err); big {
		Error(w, http.StatusRequestEntityTooLarge, "too_large", "body is over 1 MB")
		return false
	}
	if err != nil && !errors.Is(err, io.EOF) {
		Error(w, http.StatusBadRequest, "bad_request", "body is not valid json")
		return false
	}
	return true
}

func NotFound(w http.ResponseWriter) {
	Error(w, http.StatusNotFound, "not_found", "not found")
}

// PathID parses the {name} part of the path. On failure it writes a 404 and returns false.
func PathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		NotFound(w)
		return 0, false
	}
	return id, true
}

// TrustedProxies are the proxies whose forwarded headers count; main sets them from
// TRUSTED_PROXIES. By default only a proxy on this machine: a client on the LAN is no proxy.
var TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// Network is the ip, or its /64 for IPv6: one host usually gets a whole /64.
func Network(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4() {
		return ip
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// ParseProxies reads TRUSTED_PROXIES: ips or cidrs, comma separated.
func ParseProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil {
				return nil, err
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		out = append(out, p)
	}
	return out, nil
}

func trusted(a netip.Addr) bool {
	for _, p := range TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// HTTPS says if the client used https: a TLS connection, or a trusted proxy's
// X-Forwarded-Proto. Anyone else's header does not count.
func HTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	addr, err := netip.ParseAddr(host)
	return err == nil && trusted(addr.Unmap()) && r.Header.Get("X-Forwarded-Proto") == "https"
}

// ClientIP is the client's address and whether it really is the client's.
// A direct connection is RemoteAddr; its headers are not trusted, the client sets them.
// A RemoteAddr in TrustedProxies is a proxy: the ip is the last X-Forwarded-For
// entry (the proxy adds it) or X-Real-IP; a proxy that sends neither hides the client.
func ClientIP(r *http.Request) (ip string, known bool) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host, false
	}
	addr = addr.Unmap()
	if !trusted(addr) {
		return addr.String(), true
	}
	// the proxy may add its own header line after the client's: join them, the last entry is the proxy's
	xff := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	last := strings.TrimSpace(xff[strings.LastIndex(xff, ",")+1:])
	for _, h := range []string{last, strings.TrimSpace(r.Header.Get("X-Real-IP"))} {
		if a, err := netip.ParseAddr(h); err == nil {
			return a.Unmap().String(), true
		}
	}
	return host, false
}

// ID is an int64 that travels as a JSON string, like every id in the API.
type ID int64

func (id *ID) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return errors.New("id must be a positive number in a string")
	}
	*id = ID(n)
	return nil
}

// Hidden is a rune people cannot see: control and format characters, like
// bidi overrides (photo\u202egnp.exe shows as photoexe.png) and zero width
// spaces. The zero width joiner and tag characters stay: emoji are made of them.
func Hidden(r rune) bool {
	if r == '\u200d' || r >= 0xe0020 && r <= 0xe007f {
		return false
	}
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r)
}

// Blank is a name with nothing to see in it.
func Blank(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\u200d' }) == ""
}
