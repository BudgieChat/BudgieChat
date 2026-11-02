package server

import (
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/file/s3test"
)

// Uploads go to s3 once the admin says so; old ones stay on disk and both open.
func TestFilesInS3(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)

	if code, out := call(t, srv, "GET", "/api/admin/storage", admin, nil); code != 200 || len(out["use"].([]any)) != 0 {
		t.Fatalf("use with no files: %d %v", code, out)
	}
	_, onDisk := upload(t, srv, admin, "old.txt", "text/plain", []byte("on disk"))
	if code, out := call(t, srv, "POST", "/api/admin/storage/test", admin, nil); code != 400 || out["error"] != "storage_not_set" {
		t.Fatalf("test without settings: %d %v", code, out)
	}
	// s3 chosen before its settings: uploads say why they fail
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"files.storage": "s3"})
	if code, out := upload(t, srv, admin, "a.txt", "text/plain", []byte("x")); code != 503 || out["error"] != "storage_not_set" {
		t.Fatalf("upload without s3 settings: %d %v", code, out)
	}

	fake := s3test.New(t)
	code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"s3.endpoint": fake.URL, "s3.bucket": "budgie",
		"s3.access_key": "key", "s3.secret_key": "secret"})
	if code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/admin/storage/test", admin, nil); code != 204 {
		t.Fatalf("test: %d %v", code, out)
	}
	// a wrong endpoint: the admin sees why
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"s3.endpoint": "http://127.0.0.1:1"})
	if code, out := call(t, srv, "POST", "/api/admin/storage/test", admin, nil); code != 502 || out["error"] != "storage_failed" {
		t.Fatalf("test with a dead endpoint: %d %v", code, out)
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"s3.endpoint": fake.URL})
	code, inS3 := upload(t, srv, admin, "new.txt", "text/plain", []byte("hello from s3"))
	if code != 201 || len(fake.Keys()) != 1 || !strings.HasPrefix(fake.Keys()[0], "budgie/") {
		t.Fatalf("upload: %d %v, s3 %v", code, inS3, fake.Keys())
	}
	for id, want := range map[string]string{onDisk["id"].(string): "on disk", inS3["id"].(string): "hello from s3"} {
		if resp, body := download(t, srv, admin, id); resp.StatusCode != 200 || body != want || resp.Header.Get("Content-Type") != "text/plain" {
			t.Errorf("download %s: %d %q", id, resp.StatusCode, body)
		}
	}
	if resp, body := download(t, srv, admin, inS3["id"].(string), "Range", "bytes=6-9"); resp.StatusCode != 206 || body != "from" {
		t.Errorf("range: %d %q", resp.StatusCode, body)
	}
	_, use := call(t, srv, "GET", "/api/admin/storage", admin, nil)
	if got := use["use"].([]any); len(got) != 2 {
		t.Errorf("use: %v", use)
	}

	// deleting the message deletes the object
	m := map[string]any{"client_id": clientID(), "body": "see", "file_ids": []string{inS3["id"].(string)}}
	code, msg := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, m)
	if code != 201 {
		t.Fatalf("send: %d %v", code, msg)
	}
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+msg["id"].(string), admin, nil); code != 204 || len(fake.Keys()) != 0 {
		t.Fatalf("delete: %d, s3 %v", code, fake.Keys())
	}
}
