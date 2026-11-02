// Package s3test is a fake s3 for tests: it keeps objects in memory, serves
// Range, and refuses a request without a SigV4 Authorization header.
package s3test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type Server struct {
	URL string
	mu  sync.Mutex
	obj map[string][]byte // path without the leading slash: bucket/key
}

func New(t testing.TB) *Server {
	s := &Server{obj: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Keys lists the stored objects.
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.obj {
		keys = append(keys, k)
	}
	return keys
}

func (s *Server) Get(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.obj[key]
	return b, ok
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=") || r.Header.Get("X-Amz-Date") == "" {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>no signature</Message></Error>`)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case "PUT":
		b, _ := io.ReadAll(r.Body)
		s.obj[key] = b
	case "GET", "HEAD":
		b, ok := s.obj[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	case "DELETE":
		delete(s.obj, key)
		w.WriteHeader(http.StatusNoContent)
	}
}
