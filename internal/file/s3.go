package file

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/budgiechat/budgiechat/internal/settings"
)

// S3 keeps files in a bucket of any s3 compatible service: AWS, Cloudflare R2,
// Hetzner, MinIO and the like. Requests are path style (Endpoint/bucket/object)
// and signed with SigV4. A key holds its bucket, so a file is still found after
// the bucket setting changes.
type S3 struct {
	Endpoint             string // https://s3.eu-central-1.amazonaws.com
	Region               string
	Bucket               string
	AccessKey, SecretKey string
	Client               *http.Client
	now                  func() time.Time // tests set it
}

// S3FromSettings is the s3.* settings of a workspace.
func S3FromSettings(st *settings.Store, ws int64) S3 {
	if st == nil {
		return S3{}
	}
	return S3{
		Endpoint:  strings.TrimSuffix(settings.Get[string](st, ws, "s3.endpoint"), "/"),
		Region:    settings.Get[string](st, ws, "s3.region"),
		Bucket:    settings.Get[string](st, ws, "s3.bucket"),
		AccessKey: settings.Get[string](st, ws, "s3.access_key"),
		SecretKey: settings.Get[string](st, ws, "s3.secret_key"),
	}
}

func (s S3) set() bool {
	return s.Endpoint != "" && s.Region != "" && s.Bucket != "" && s.AccessKey != "" && s.SecretKey != ""
}

// NewKey has a random part: an older copy of the database hands out ids again,
// and its files must not land on the objects of another copy.
func (s S3) NewKey(ws, id int64) string { return s.Bucket + "/" + Key(ws, id) + "-" + randomHex() }

func randomHex() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s S3) Put(ctx context.Context, key, tmp string, size int64) error {
	f, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	resp, err := s.do(ctx, "PUT", key, f, size, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (s S3) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	resp, err := s.do(ctx, "GET", key, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Serve passes the file through this server: the bucket stays private and
// the auth check stays the one in Download. Range goes to s3 as it came.
func (s S3) Serve(w http.ResponseWriter, r *http.Request, key string, _ int64, _ time.Time) error {
	h := http.Header{}
	if v := r.Header.Get("Range"); v != "" {
		h.Set("Range", v)
	}
	resp, err := s.do(r.Context(), r.Method, key, nil, 0, h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
	return nil
}

func (s S3) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, "DELETE", key, nil, 0, nil)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Check writes, reads and deletes a small object, so the admin sees at once
// whether the settings work. The error is s3's own answer.
func (s S3) Check(ctx context.Context) error {
	if !s.set() {
		return ErrStorageNotSet
	}
	tmp, err := os.CreateTemp("", "budgie-s3-check")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	const text = "budgie s3 check"
	tmp.WriteString(text)
	tmp.Close()
	key := s.Bucket + "/budgie-check-" + randomHex()
	if err := s.Put(ctx, key, tmp.Name(), int64(len(text))); err != nil {
		return err
	}
	defer s.Delete(context.WithoutCancel(ctx), key)
	rc, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); string(b) != text {
		return errors.New("s3 gave back other bytes than it was sent")
	}
	return nil
}

// s3Error is an answer that is not 2xx, with s3's own words for it.
type s3Error struct {
	status        int
	Code, Message string
}

func (e *s3Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("s3: %d", e.status)
	}
	return fmt.Sprintf("s3: %d %s: %s", e.status, e.Code, e.Message)
}

// do sends one signed request. 404 is fs.ErrNotExist; other errors but 416 are *s3Error.
func (s S3) do(ctx context.Context, method, key string, body io.Reader, size int64, h http.Header) (*http.Response, error) {
	u, err := url.Parse(s.Endpoint + "/" + escapePath(key))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	if body != nil {
		req.ContentLength = size
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	s.sign(req, now())
	client := s.Client
	if client == nil {
		client = noRedirects
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	// a range past the end is the client's answer, with s3's Content-Range
	if resp.StatusCode < 300 || resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return resp, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fs.ErrNotExist
	}
	e := &s3Error{status: resp.StatusCode}
	xml.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(e)
	return nil, e
}

// sign adds SigV4 headers. The body is not hashed (UNSIGNED-PAYLOAD), so a
// big file is not read twice; TLS keeps it whole on the way.
func (s S3) sign(req *http.Request, t time.Time) {
	t = t.UTC()
	date := t.Format("20060102T150405Z")
	req.Header.Set("X-Amz-Date", date)
	if req.Header.Get("X-Amz-Content-Sha256") == "" {
		req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	}
	req.Header.Set("Authorization", authorization(req, s.AccessKey, s.SecretKey, s.Region, t))
}

// authorization is the SigV4 Authorization header for req. It signs host and
// every header req has that s3 checks: x-amz-*, range, content-md5, content-type.
func authorization(req *http.Request, access, secret, region string, t time.Time) string {
	var names []string
	for k := range req.Header {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "x-amz-") || k == "range" || k == "content-md5" || k == "content-type" {
			names = append(names, k)
		}
	}
	names = append(names, "host")
	slices.Sort(names)
	var headers strings.Builder
	for _, k := range names {
		v := req.Host
		if k != "host" {
			v = strings.Join(req.Header.Values(k), ",")
		} else if v == "" {
			v = req.URL.Host
		}
		headers.WriteString(k + ":" + strings.TrimSpace(v) + "\n")
	}
	signed := strings.Join(names, ";")
	query := req.URL.Query()
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range query {
			if !yield(k) {
				return
			}
		}
	})
	var q []string
	for _, k := range keys {
		for _, v := range query[k] {
			q = append(q, url.QueryEscape(k)+"="+strings.ReplaceAll(url.QueryEscape(v), "+", "%20"))
		}
	}
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), strings.Join(q, "&"),
		headers.String(), signed, req.Header.Get("X-Amz-Content-Sha256")}, "\n")
	day := t.Format("20060102")
	scope := day + "/" + region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + t.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := mac([]byte("AWS4"+secret), day)
	for _, part := range []string{region, "s3", "aws4_request"} {
		k = mac(k, part)
	}
	return "AWS4-HMAC-SHA256 Credential=" + access + "/" + scope + ", SignedHeaders=" + signed +
		", Signature=" + hex.EncodeToString(mac(k, toSign))
}

// noRedirects: s3 never needs one, and a redirect could send the server to
// a place the endpoint setting does not name.
// The header timeout stops an s3 that takes a request and never answers; it
// starts after the body is sent, so big uploads and downloads still take their time.
var noRedirects = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: func() *http.Transport {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 30 * time.Second
		return t
	}(),
}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

// escapePath encodes each part of a key the way SigV4 wants: everything but
// letters, digits and -._~ , with / kept between parts.
func escapePath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(url.PathEscape(p), "+", "%2B")
	}
	return strings.Join(parts, "/")
}
