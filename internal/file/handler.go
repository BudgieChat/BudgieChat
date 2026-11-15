// Package file stores uploads and serves them to people who may see them. The
// bytes are in a Storage: this server's disk, or an s3 bucket.
package file

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// the multipart wrapping around one file is far below this
const multipartSlack = 64 << 10

type Handler struct {
	st       store.Store
	settings *settings.Store
	Files    Stores
}

func NewHandler(st store.Store, settings *settings.Store, files Stores) *Handler {
	return &Handler{st: st, settings: settings, Files: files}
}

// Upload is POST /api/files with one multipart part named "file".
// The request length is reserved from the quota before any byte reaches the disk.
func (h *Handler) Upload(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	maxFile := int64(settings.Get[int](h.settings, s.WorkspaceID, "upload.max_file_mb")) << 20
	quota := int64(settings.Get[int](h.settings, s.WorkspaceID, "storage.quota_gb")) << 30
	if r.ContentLength < 0 {
		httpx.Error(w, http.StatusLengthRequired, "length_required", "send a Content-Length")
		return
	}
	if r.ContentLength > maxFile+multipartSlack {
		tooLarge(w)
		return
	}
	// the quota alone does not do: on a small disk it can be bigger than the
	// disk, and every upload lands in its tmp folder first
	if !h.Files.Disk.room(r.ContentLength) {
		httpx.Error(w, http.StatusInsufficientStorage, "disk_full", "the server disk has no room for this file")
		return
	}
	SetBodyDeadline(w, r.ContentLength)
	p, err := filePart(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "send the file as a multipart part named file")
		return
	}
	defer p.Close()
	h.store(w, r, s, p.FileName(), p.Header.Get("Content-Type"), p, maxFile, quota)
}

// SetBodyDeadline gives the client a minute plus a minute per 10 MB to send a
// body of n bytes: a stalled upload must not sit on its quota reservation.
func SetBodyDeadline(w http.ResponseWriter, n int64) {
	// the recorder in tests has no deadline, that is fine
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTimeout(n)))
}

func bodyTimeout(n int64) time.Duration {
	return time.Duration(1+n/(10<<20)) * time.Minute
}

// filePart returns the first part of the body; it must be named file.
func filePart(r *http.Request) (*multipart.Part, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	p, err := mr.NextPart()
	if err != nil {
		return nil, err
	}
	if p.FormName() != "file" {
		p.Close()
		return nil, errors.New("no file part")
	}
	return p, nil
}

func tooLarge(w http.ResponseWriter) {
	httpx.Error(w, http.StatusRequestEntityTooLarge, "file_too_large", "the file is over upload.max_file_mb")
}

func (h *Handler) store(w http.ResponseWriter, r *http.Request, s auth.Session, name, typ string, body io.Reader, maxFile, quota int64) {
	ctx := r.Context()
	reserved := r.ContentLength
	f, to, err := reserve(ctx, h.st, h.Files, s.WorkspaceID, s.UserID, "attachment", cleanName(name), cleanMime(typ), reserved, quota)
	if errors.Is(err, ErrQuota) {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "the workspace has no room for this file")
		return
	}
	if errors.Is(err, ErrStorageNotSet) {
		httpx.Error(w, http.StatusServiceUnavailable, "storage_not_set", "files go to s3, but the s3 settings are not complete")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}

	rd := &bodyReader{r: body}
	n, err := h.Files.Disk.writeTmp(f.ID, io.LimitReader(rd, maxFile+1))
	if err == nil && n <= maxFile {
		err = confirm(ctx, h.st, to, h.Files.Disk.tmp(f.ID), f, reserved, n)
		if err == nil {
			h.Files.Disk.removeTmp(f.ID) // s3 read it; on disk it moved
			httpx.JSON(w, http.StatusCreated, Info{ID: f.ID, Name: cleanName(name), Mime: cleanMime(typ), Size: n})
			return
		}
	}
	// the client may be gone, so do not tie the cleanup to its context
	h.Files.Disk.removeTmp(f.ID) // confirm removed the stored file if it was ours
	if cerr := h.st.Files().Cancel(context.WithoutCancel(ctx), s.WorkspaceID, f.ID, reserved); cerr != nil && !errors.Is(cerr, store.ErrNotFound) {
		slog.Warn("upload not canceled, cleanup will do it", "id", f.ID, "err", cerr)
	}
	switch {
	case n > maxFile:
		tooLarge(w)
	case rd.err != nil:
		// the client stopped sending; the disk is fine
		httpx.Error(w, http.StatusBadRequest, "upload_failed", "the upload did not finish")
	default:
		// a full or broken disk is the server's problem, and it must be in the log
		httpx.Internal(w, r, err)
	}
}

// bodyReader remembers a read error, so a failed upload can tell the client
// stopping from the disk failing.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// Info is a file as messages show it.
type Info struct {
	ID   int64  `json:"id,string"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

// cleanName drops what cannot be seen, so a name shows what the file is.
func cleanName(name string) string {
	if !utf8.ValidString(name) {
		return "file"
	}
	name = strings.Map(func(r rune) rune {
		if httpx.Hidden(r) {
			return -1
		}
		return r
	}, name)
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == "" {
		return "file"
	}
	if len(name) > 255 {
		name = name[:255]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	return name
}

func cleanMime(typ string) string {
	t, _, err := mime.ParseMediaType(typ)
	if err != nil {
		return "application/octet-stream"
	}
	return t
}

// browsers may show these inline; anything else downloads
var inline = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// Download is GET /api/files/{id}, with Range support. An attachment is for the
// readers of its channel (or its uploader before it is sent); an avatar is for
// the whole workspace.
func (h *Handler) Download(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	meta, err := h.st.Files().Meta(ctx, s.WorkspaceID, id)
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	name, typ, channelID := meta.Name, meta.Mime, meta.ChannelID
	allowed := meta.Kind == "avatar" || channelID == nil && meta.UploaderID == s.UserID
	if channelID != nil {
		allowed, err = h.st.Channels().CanRead(ctx, s.WorkspaceID, *channelID, s.UserID)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
	}
	if !allowed {
		httpx.NotFound(w)
		return
	}

	from, err := h.Files.For(s.WorkspaceID, meta.Storage)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	disposition := "attachment"
	if slices.Contains(inline, typ) {
		disposition = "inline"
	}
	// user files must never run as a page of this site
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // an id never gets other bytes
	err = from.Serve(w, r, meta.Key, meta.Size, meta.CreatedAt)
	if errors.Is(err, fs.ErrNotExist) {
		slog.Error("file is in the db but not in its storage", "id", id, "storage", meta.Storage, "err", err)
		for _, k := range []string{"Content-Type", "Content-Disposition", "Cache-Control"} {
			w.Header().Del(k)
		}
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
	}
}

// Storage is GET /api/admin/storage: how many files each storage holds, so the
// admin sees what a move would take.
func (h *Handler) Storage(w http.ResponseWriter, r *http.Request) {
	use, err := h.st.Files().Use(r.Context(), auth.FromContext(r.Context()).WorkspaceID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if use == nil {
		use = []model.StorageUse{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"use": use})
}

// TestStorage is POST /api/admin/storage/test: it writes, reads and deletes a
// small object with the saved s3 settings and answers with s3's own words.
func (h *Handler) TestStorage(w http.ResponseWriter, r *http.Request) {
	err := S3FromSettings(h.settings, auth.FromContext(r.Context()).WorkspaceID).Check(r.Context())
	if errors.Is(err, ErrStorageNotSet) {
		httpx.Error(w, http.StatusBadRequest, "storage_not_set", "set s3.endpoint, s3.region, s3.bucket, s3.access_key and s3.secret_key first")
		return
	}
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, "storage_failed", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
