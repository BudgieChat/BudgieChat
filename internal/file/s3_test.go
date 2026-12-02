package file

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/file/s3test"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
)

// The GET examples of AWS's SigV4 for S3 docs ("Examples: Signature
// Calculations in AWS Signature Version 4").
func TestSigV4Examples(t *testing.T) {
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	empty := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for _, c := range []struct {
		url, rng, want string
	}{
		{"https://examplebucket.s3.amazonaws.com/test.txt", "bytes=0-9", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"https://examplebucket.s3.amazonaws.com/?lifecycle", "", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", "", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		req := httptest.NewRequest("GET", c.url, nil)
		req.Host = "examplebucket.s3.amazonaws.com"
		if c.rng != "" {
			req.Header.Set("Range", c.rng)
		}
		req.Header.Set("X-Amz-Content-Sha256", empty)
		req.Header.Set("X-Amz-Date", "20130524T000000Z")
		got := authorization(req, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1", at)
		if !strings.HasSuffix(got, "Signature="+c.want) || !strings.Contains(got, "Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request") {
			t.Errorf("%s:\n%s", c.url, got)
		}
	}
}

func TestS3(t *testing.T) {
	fake := s3test.New(t)
	s := S3{Endpoint: fake.URL, Region: "auto", Bucket: "files", AccessKey: "a", SecretKey: "b"}
	ctx := context.Background()
	if err := s.Check(ctx); err != nil || len(fake.Keys()) != 0 {
		t.Fatalf("check: %v, left %v", err, fake.Keys())
	}
	key := s.NewKey(3, 7)
	if !strings.HasPrefix(key, "files/ws/3/07/00/7-") || key == s.NewKey(3, 7) {
		t.Fatalf("keys: %s", key)
	}
	tmp := filepath.Join(t.TempDir(), "up")
	os.WriteFile(tmp, []byte("hello world"), 0o600)
	if err := s.Put(ctx, key, tmp, 11); err != nil {
		t.Fatal(err)
	}
	if b, _ := fake.Get(key); string(b) != "hello world" {
		t.Fatalf("stored %q", b)
	}
	rc, err := s.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(rc); string(b) != "hello world" {
		t.Fatalf("read %q", b)
	}
	rc.Close()

	// Range passes through
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/files/7", nil)
	req.Header.Set("Range", "bytes=6-")
	if err := s.Serve(rec, req, key, 0, time.Time{}); err != nil || rec.Code != 206 || rec.Body.String() != "world" ||
		rec.Header().Get("Content-Range") != "bytes 6-10/11" {
		t.Fatalf("serve: %v %d %q %v", err, rec.Code, rec.Body, rec.Header())
	}
	rec = httptest.NewRecorder()
	req.Header.Set("Range", "bytes=999-")
	if err := s.Serve(rec, req, key, 0, time.Time{}); err != nil || rec.Code != 416 || rec.Header().Get("Content-Range") != "bytes */11" {
		t.Fatalf("range past the end: %v %d %v", err, rec.Code, rec.Header())
	}
	if err := s.Serve(httptest.NewRecorder(), req, "files/nope", 0, time.Time{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}

	if err := s.Delete(ctx, key); err != nil || len(fake.Keys()) != 0 {
		t.Fatalf("delete: %v %v", err, fake.Keys())
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("delete twice: %v", err)
	}

	// s3's own words come back
	bad := S3{Endpoint: fake.URL, Region: "auto", Bucket: "files", AccessKey: "a", SecretKey: "b", Client: &http.Client{Transport: noAuth{}}}
	if err := bad.Check(ctx); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("refused: %v", err)
	}
	if err := (S3{}).Check(ctx); !errors.Is(err, ErrStorageNotSet) {
		t.Fatalf("not set: %v", err)
	}
}

// An s3 that takes the request and never answers gives an error, not a hang.
// Not parallel: it shortens the shared client's timeouts.
func TestS3Silent(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c) // reads, never writes
		}
	}()
	tr, _ := noRedirects.Transport.(*http.Transport)
	if tr == nil || tr.ResponseHeaderTimeout == 0 {
		t.Fatal("the s3 client has no response header timeout")
	}
	header := tr.ResponseHeaderTimeout
	t.Cleanup(func() { tr.ResponseHeaderTimeout, removeTimeout = header, 30*time.Second })
	s := S3{Endpoint: "http://" + ln.Addr().String(), Region: "auto", Bucket: "files", AccessKey: "a", SecretKey: "b"}
	ctx := context.WithoutCancel(context.Background())

	tr.ResponseHeaderTimeout = 200 * time.Millisecond
	start := time.Now()
	if err := s.Delete(ctx, "files/x"); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("delete: %v after %v", err, time.Since(start))
	}

	// Remove has its own limit per file, for whatever the header timeout does not cover
	tr.ResponseHeaderTimeout = time.Minute
	removeTimeout = 200 * time.Millisecond
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	st, _ := settings.Load(ctx, db)
	raw := func(v string) json.RawMessage { b, _ := json.Marshal(v); return b }
	if err := st.Set(ctx, ws, user, map[string]json.RawMessage{"s3.endpoint": raw(s.Endpoint), "s3.bucket": raw("files"),
		"s3.access_key": raw("a"), "s3.secret_key": raw("b")}); err != nil {
		t.Fatal(err)
	}
	stores := Stores{Disk: Disk{Dir: t.TempDir()}, Settings: st}
	start = time.Now()
	stores.Remove(ctx, model.StoredFile{ID: 1, WS: ws, Storage: "s3", Key: "files/x"})
	if time.Since(start) > 5*time.Second {
		t.Fatalf("remove took %v", time.Since(start))
	}
}

// noAuth drops the signature on the way, like a wrong secret would make s3 refuse.
type noAuth struct{}

func (noAuth) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Del("Authorization")
	return http.DefaultTransport.RoundTrip(r)
}

// TestRealS3 runs against a real s3 compatible service when BUDGIE_S3 is set:
// BUDGIE_S3="https://endpoint region bucket access_key secret_key". The bucket must exist.
func TestRealS3(t *testing.T) {
	f := strings.Fields(os.Getenv("BUDGIE_S3"))
	if len(f) != 5 {
		t.Skip("BUDGIE_S3 is not set")
	}
	s := S3{Endpoint: f[0], Region: f[1], Bucket: f[2], AccessKey: f[3], SecretKey: f[4]}
	ctx := context.Background()
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	key := s.NewKey(3, 42)
	tmp := filepath.Join(t.TempDir(), "up")
	os.WriteFile(tmp, []byte("hello from budgie"), 0o600)
	if err := s.Put(ctx, key, tmp, 17); err != nil {
		t.Fatal(err)
	}
	defer s.Delete(ctx, key)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Range", "bytes=0-4")
	if err := s.Serve(rec, req, key, 0, time.Time{}); err != nil || rec.Code != 206 || rec.Body.String() != "hello" {
		t.Fatalf("serve: %v %d %q", err, rec.Code, rec.Body)
	}
	if err := s.Serve(httptest.NewRecorder(), req, s.Bucket+"/nope", 0, time.Time{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}
