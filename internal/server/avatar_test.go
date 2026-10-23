package server

import (
	"bytes"
	"crypto/rand"
	"image"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func putAvatar(t *testing.T, srv *httptest.Server, token string, data []byte) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	pw, _ := mw.CreateFormFile("file", "me.png")
	pw.Write(data)
	mw.Close()
	req, _ := http.NewRequest("PUT", srv.URL+"/api/me/avatar", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, decode(t, resp)
}

func TestAvatar(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	bobWS := dial(t, srv, bob)

	code, me := putAvatar(t, srv, admin, pngOf(t, 64, 64))
	first, _ := me["avatar_url"].(string)
	if code != 200 || first == "" || me["limits"] == nil {
		t.Fatalf("put: %d %v", code, me)
	}
	if e := next(t, bobWS); e["type"] != "user.updated" || e["user"].(map[string]any)["avatar_url"] != first {
		t.Fatalf("event: %v", e)
	}
	// everyone in the workspace can get it, inline
	req, _ := http.NewRequest("GET", srv.URL+first, nil)
	req.Header.Set("Authorization", "Bearer "+bob)
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("download: %v %v", resp, err)
	}
	resp.Body.Close()

	// a new avatar replaces the old file
	_, me = putAvatar(t, srv, admin, pngOf(t, 32, 32))
	second := me["avatar_url"].(string)
	next(t, bobWS)
	if second == first {
		t.Fatal("same url for a new avatar")
	}
	if resp, _ := download(t, srv, bob, first[len("/api/files/"):]); resp.StatusCode != 404 {
		t.Fatalf("old avatar: %d", resp.StatusCode)
	}
	_, out := call(t, srv, "GET", "/api/users", bob, nil)
	if out["users"].([]any)[0].(map[string]any)["avatar_url"] != second {
		t.Fatalf("users: %v", out)
	}

	if code, out := call(t, srv, "DELETE", "/api/me/avatar", admin, nil); code != 200 || out["avatar_url"] != nil {
		t.Fatalf("delete: %d %v", code, out)
	}
	var files, used int64
	db.DB().QueryRowContext(t.Context(), "SELECT count(*), (SELECT storage_used FROM workspaces) FROM files").Scan(&files, &used)
	if files != 0 || used != 0 {
		t.Fatalf("after delete: %d files, %d bytes", files, used)
	}

	if code, out := putAvatar(t, srv, admin, []byte("not a picture")); code != 400 || out["error"] != "invalid_image" {
		t.Fatalf("text: %d %v", code, out)
	}
	if code, _ := putAvatar(t, srv, admin, pngOf(t, 2000, 10)); code != 400 {
		t.Fatalf("too wide: %d", code)
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"avatar.max_kb": 64})
	big := append(pngOf(t, 10, 10), make([]byte, 70<<10)...)
	if code, out := putAvatar(t, srv, admin, big); code != 413 || out["error"] != "avatar_too_large" {
		t.Fatalf("too large: %d %v", code, out)
	}
	// far too large: refused from the length, before the body is read
	if code, out := putAvatar(t, srv, admin, make([]byte, 200<<10)); code != 413 || out["error"] != "avatar_too_large" {
		t.Fatalf("far too large: %d %v", code, out)
	}
	// avatars count against the quota too
	db.DB().ExecContext(t.Context(), "UPDATE workspaces SET storage_used = (50 << 30) - 10")
	if code, out := putAvatar(t, srv, admin, pngOf(t, 8, 8)); code != 413 || out["error"] != "quota_exceeded" {
		t.Fatalf("quota: %d %v", code, out)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/avatar", admin, map[string]any{}); code != 400 {
		t.Fatalf("not multipart: %d", code)
	}
}

// The limit is on what is stored: a small, low quality JPEG can come out of the
// encoder over avatar.max_kb.
func TestAvatarLimitAfterEncode(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"avatar.max_kb": 64}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	img := image.NewRGBA(image.Rect(0, 0, 320, 320))
	rand.Read(img.Pix) // noise: quality 30 in, quality 90 out roughly doubles it
	var b bytes.Buffer
	jpeg.Encode(&b, img, &jpeg.Options{Quality: 30})
	if b.Len() > 64<<10 {
		t.Fatalf("input is %d bytes, over the limit already", b.Len())
	}
	if code, out := putAvatar(t, srv, admin, b.Bytes()); code != 413 || out["error"] != "avatar_too_large" {
		t.Fatalf("%d byte input: %d %v", b.Len(), code, out)
	}
}
