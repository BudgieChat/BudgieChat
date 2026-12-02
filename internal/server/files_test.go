package server

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/push"
)

// upload sends one file and returns the status and the decoded body.
func upload(t *testing.T, srv *httptest.Server, token, name, typ string, data []byte) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	h.Set("Content-Type", typ)
	pw, _ := mw.CreatePart(h)
	pw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/api/files", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	// like real clients: a rejected upload never sends its body
	req.Header.Set("Expect", "100-continue")
	client := &http.Client{Transport: &http.Transport{ExpectContinueTimeout: 5 * time.Second}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, decode(t, resp)
}

func download(t *testing.T, srv *httptest.Server, token, id string, header ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+"/api/files/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestUploadAndDownload(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1000, "write.per_min": 6000}) // many writes in a row
	bob, _ := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": func() string {
		_, me := call(t, srv, "GET", "/api/me", bob, nil)
		return me["id"].(string)
	}()})

	code, f := upload(t, srv, admin, "../notes.txt", "text/plain; charset=utf-8", []byte("hello world"))
	if code != 201 || f["name"] != "notes.txt" || f["mime"] != "text/plain" || f["size"] != 11.0 {
		t.Fatalf("upload: %d %v", code, f)
	}
	id := f["id"].(string)
	_, img := upload(t, srv, admin, "a.png", "image/png", []byte("\x89PNG fake"))

	// before it is sent only the uploader can get it
	if resp, _ := download(t, srv, bob, id); resp.StatusCode != 404 {
		t.Fatalf("someone else before send: %d", resp.StatusCode)
	}
	if resp, body := download(t, srv, admin, id); resp.StatusCode != 200 || body != "hello world" {
		t.Fatalf("uploader before send: %d %q", resp.StatusCode, body)
	}

	code, m := call(t, srv, "POST", "/api/channels/"+secret+"/messages", admin, map[string]any{
		"client_id": clientID(), "body": "", "file_ids": []string{id, img["id"].(string)},
	})
	if code != 201 || len(m["files"].([]any)) != 2 || m["files"].([]any)[0].(map[string]any)["name"] != "notes.txt" {
		t.Fatalf("send with files: %d %v", code, m)
	}
	// a message with files keeps them without a caption
	if code, out := call(t, srv, "PATCH", "/api/messages/"+m["id"].(string), admin, map[string]any{"body": "caption"}); code != 200 {
		t.Fatalf("add caption: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+m["id"].(string), admin, map[string]any{"body": ""}); code != 200 || out["body"] != "" || len(out["files"].([]any)) != 2 {
		t.Fatalf("empty the caption: %d %v", code, out)
	}

	resp, body := download(t, srv, bob, id)
	if resp.StatusCode != 200 || body != "hello world" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") || resp.Header.Get("Content-Type") != "text/plain" {
		t.Fatalf("member download: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if resp, _ := download(t, srv, bob, img["id"].(string)); !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("image disposition: %v", resp.Header)
	}
	if resp, body := download(t, srv, bob, id, "Range", "bytes=6-"); resp.StatusCode != 206 || body != "world" {
		t.Fatalf("range: %d %q", resp.StatusCode, body)
	}
	if resp, _ := download(t, srv, carol, id); resp.StatusCode != 404 {
		t.Fatalf("outside the private channel: %d", resp.StatusCode)
	}
	// a row whose file is gone from the disk is a 404, not a crash
	_, lost := upload(t, srv, admin, "lost.txt", "text/plain", []byte("x"))
	lostID, _ := strconv.ParseInt(lost["id"].(string), 10, 64)
	dir, _ := dataDirs.Load(srv.URL)
	os.Remove(storedPath(t, db, dir.(string), lostID))
	if resp, _ := download(t, srv, admin, lost["id"].(string)); resp.StatusCode != 404 {
		t.Fatalf("file missing on disk: %d", resp.StatusCode)
	}

	// a used file cannot be attached again; someone else's file never
	_, other := upload(t, srv, bob, "b.txt", "text/plain", []byte("b"))
	for _, ids := range [][]string{{id}, {other["id"].(string)}} {
		if code, _ := call(t, srv, "POST", "/api/channels/"+secret+"/messages", admin, map[string]any{
			"client_id": clientID(), "body": "x", "file_ids": ids,
		}); code != 400 {
			t.Fatalf("attach %v: %d", ids, code)
		}
	}

	// deleting the message frees the files
	var before int64
	db.DB().QueryRowContext(t.Context(), "SELECT storage_used FROM workspaces").Scan(&before)
	call(t, srv, "DELETE", "/api/messages/"+m["id"].(string), admin, nil)
	var after int64
	db.DB().QueryRowContext(t.Context(), "SELECT storage_used FROM workspaces").Scan(&after)
	if before-after != 11+9 {
		t.Fatalf("storage_used went from %d to %d", before, after)
	}
	if resp, _ := download(t, srv, admin, id); resp.StatusCode != 404 {
		t.Fatalf("download after delete: %d", resp.StatusCode)
	}
}

func TestUploadLimits(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"upload.max_file_mb": 1, "upload.max_files_per_message": 1})

	// over the file limit: 413, and nothing is kept
	code, out := upload(t, srv, admin, "big.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 2<<20))
	if code != 413 || out["error"] != "file_too_large" {
		t.Fatalf("big file: %d %v", code, out)
	}
	// just over the limit but inside the request slack: written to tmp, then dropped
	code, _ = upload(t, srv, admin, "edge.bin", "application/octet-stream", bytes.Repeat([]byte("x"), 1<<20+1))
	if code != 413 {
		t.Fatalf("edge file: %d", code)
	}
	var files, used int64
	db.DB().QueryRowContext(t.Context(), "SELECT count(*), (SELECT storage_used FROM workspaces) FROM files").Scan(&files, &used)
	if files != 0 || used != 0 {
		t.Fatalf("after rejected uploads: %d files, %d bytes used", files, used)
	}

	// over the quota
	db.DB().ExecContext(t.Context(), "UPDATE workspaces SET storage_used = (50 << 30) - 100")
	if code, out := upload(t, srv, admin, "a.txt", "text/plain", []byte("hello")); code != 413 || out["error"] != "quota_exceeded" {
		t.Fatalf("quota: %d %v", code, out)
	}
	db.DB().ExecContext(t.Context(), "UPDATE workspaces SET storage_used = 0")

	// no length, not multipart, too many files
	pr, pw := io.Pipe()
	go func() { pw.Write([]byte("x")); pw.Close() }()
	req, _ := http.NewRequest("POST", srv.URL+"/api/files", pr)
	req.Header.Set("Authorization", "Bearer "+admin)
	if resp, err := srv.Client().Do(req); err != nil || resp.StatusCode != 411 {
		t.Fatalf("no length: %v %v", resp, err)
	}
	if code, _ := call(t, srv, "POST", "/api/files", admin, map[string]any{"x": 1}); code != 400 {
		t.Fatalf("json body: %d", code)
	}
	var wrong bytes.Buffer
	mw := multipart.NewWriter(&wrong)
	fw, _ := mw.CreateFormFile("photo", "a.txt") // the part must be named file
	fw.Write([]byte("a"))
	mw.Close()
	req, _ = http.NewRequest("POST", srv.URL+"/api/files", &wrong)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+admin)
	if resp, err := srv.Client().Do(req); err != nil || resp.StatusCode != 400 {
		t.Fatalf("wrong part name: %v %v", resp, err)
	}
	_, a := upload(t, srv, admin, "a.txt", "text/plain", []byte("a"))
	_, b := upload(t, srv, admin, "b.txt", "text/plain", []byte("b"))
	if code, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{
		"client_id": clientID(), "body": "two", "file_ids": []string{a["id"].(string), b["id"].(string)},
	}); code != 400 || out["error"] != "too_many_files" {
		t.Fatalf("too many files: %d %v", code, out)
	}
}

// A disk that fails is a 500 in the log, not the client's 400; the reservation
// goes back. A stored file that cannot be opened is a 500 too, only a missing one is 404.
func TestUploadDiskErrors(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	v, _ := dataDirs.Load(srv.URL)
	dir := v.(string)

	code, out := upload(t, srv, admin, "a.txt", "text/plain", []byte("hello"))
	if code != 201 {
		t.Fatalf("upload: %d %v", code, out)
	}
	id := out["id"].(string)
	n, _ := strconv.ParseInt(id, 10, 64)
	stored := storedPath(t, db, dir, n)
	os.Chmod(stored, 0)
	t.Cleanup(func() { os.Chmod(stored, 0o600) })
	if resp, _ := download(t, srv, admin, id); resp.StatusCode != 500 {
		t.Fatalf("unreadable file: %d", resp.StatusCode)
	}
	os.Remove(stored)
	if resp, _ := download(t, srv, admin, id); resp.StatusCode != 404 {
		t.Fatalf("missing file: %d", resp.StatusCode)
	}

	// tmp is a file, so nothing can be written
	os.RemoveAll(filepath.Join(dir, "tmp"))
	os.WriteFile(filepath.Join(dir, "tmp"), nil, 0o600)
	var before int64
	db.DB().QueryRow("SELECT storage_used FROM workspaces").Scan(&before)
	if code, out := upload(t, srv, admin, "b.txt", "text/plain", []byte("world")); code != 500 || out["error"] != "internal" {
		t.Fatalf("broken disk: %d %v", code, out)
	}
	var after, uploading int64
	db.DB().QueryRow("SELECT storage_used FROM workspaces").Scan(&after)
	db.DB().QueryRow("SELECT count(*) FROM files WHERE state = 'uploading'").Scan(&uploading)
	if after != before || uploading != 0 {
		t.Fatalf("reservation kept: used %d -> %d, uploading %d", before, after, uploading)
	}
}

// A failed upload leaves nothing in tmp, and a file still uploading is not served.
func TestUploadLeftovers(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	v, _ := dataDirs.Load(srv.URL)
	tmp := filepath.Join(v.(string), "tmp")
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"upload.max_file_mb": 1}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	// over the limit by one byte: the length check lets it in, the copy does not
	if code, out := upload(t, srv, admin, "big.bin", "application/octet-stream", make([]byte, 1<<20+1)); code != 413 || out["error"] != "file_too_large" {
		t.Fatalf("too large: %d %v", code, out)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Fatalf("tmp files left: %v", left)
	}

	code, out := upload(t, srv, admin, "a.txt", "text/plain", []byte("hello"))
	if code != 201 {
		t.Fatalf("upload: %d %v", code, out)
	}
	id := out["id"].(string)
	if _, err := db.DB().Exec("UPDATE files SET state = 'uploading' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if resp, _ := download(t, srv, admin, id); resp.StatusCode != 404 {
		t.Fatalf("file still uploading: %d", resp.StatusCode)
	}
}

// A disk without room turns an upload away before it reads the body. The data
// dir sits on a file system that always reads as full.
func TestUploadDiskFull(t *testing.T) {
	t.Parallel()
	full := map[string]string{"darwin": "/dev", "linux": "/proc"}[runtime.GOOS]
	if full == "" {
		t.Skip("no file system that is always full on " + runtime.GOOS)
	}
	db := testdb.New(t)
	st, err := settings.Load(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(Deps{Store: db, Settings: st, Auth: auth.New(db, func(int64) int { return 30 }), Hub: realtime.NewHub(nil, nil),
		Disk: file.Disk{Dir: filepath.Join(full, "budgie-test")}, Push: push.Log{}, SetupCode: setupCode}))
	t.Cleanup(srv.Close)
	admin := setup(t, srv)
	if code, out := upload(t, srv, admin, "a.txt", "text/plain", []byte("hello")); code != 507 || out["error"] != "disk_full" {
		t.Fatalf("full disk: %d %v", code, out)
	}
}

func TestAvatarNeedsLength(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	req, _ := http.NewRequest("PUT", srv.URL+"/api/me/avatar", io.MultiReader(strings.NewReader("x")))
	req.ContentLength = -1 // chunked
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 411 {
		t.Fatalf("chunked avatar: %d", resp.StatusCode)
	}
}

// Two guards keep an uploaded page from running as this site: sandbox CSP on
// every download and attachment for anything but plain images. Either alone
// hides the other being gone, so both are checked.
func TestDownloadGuards(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	for _, f := range []struct{ name, typ, data, disposition string }{
		{"x.svg", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`, "attachment"},
		{"x.html", "text/html", "<script>alert(1)</script>", "attachment"},
		{"x.png", "image/png", string(pngOf(t, 2, 2)), "inline"},
	} {
		code, out := upload(t, srv, admin, f.name, f.typ, []byte(f.data))
		if code != 201 {
			t.Fatalf("%s: %d %v", f.name, code, out)
		}
		resp, _ := download(t, srv, admin, out["id"].(string))
		h := resp.Header
		if h.Get("Content-Security-Policy") != "sandbox" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(h.Get("Content-Disposition"), f.disposition) {
			t.Errorf("%s: %v", f.name, h)
		}
	}
}

// storedPath is where a disk file is, read from its row.
func storedPath(t *testing.T, db *sqlite.Store, dir string, id int64) string {
	t.Helper()
	var key string
	if err := db.DB().QueryRow("SELECT storage_key FROM files WHERE id = ?", id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, filepath.FromSlash(key))
}
