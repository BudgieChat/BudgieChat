// Package file stores uploads on local disk and serves them to people who may see them.
package file

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// the multipart wrapping around one file is far below this
const multipartSlack = 64 << 10

type Handler struct {
	st       store.Store
	settings *settings.Store
	Disk     Disk
}

func NewHandler(st store.Store, settings *settings.Store, d Disk) *Handler {
	return &Handler{st: st, settings: settings, Disk: d}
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
	p, err := filePart(r)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "send the file as a multipart part named file")
		return
	}
	defer p.Close()
	h.store(w, r, s, p.FileName(), p.Header.Get("Content-Type"), p, maxFile, quota)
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
	id, err := h.st.Files().Reserve(ctx, s.WorkspaceID, s.UserID, "attachment", cleanName(name), cleanMime(typ), reserved, quota)
	if errors.Is(err, ErrQuota) {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "the workspace has no room for this file")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}

	n, err := h.Disk.writeTmp(id, io.LimitReader(body, maxFile+1))
	if err != nil || n > maxFile {
		// the client may be gone, so do not tie the cleanup to its context
		bg := context.WithoutCancel(ctx)
		h.Disk.Remove(id)
		if cerr := h.st.Files().Cancel(bg, s.WorkspaceID, id, reserved); cerr != nil {
			slog.Warn("upload not canceled, cleanup will do it", "id", id, "err", cerr)
		}
		if n > maxFile {
			tooLarge(w)
		} else {
			httpx.Error(w, http.StatusBadRequest, "upload_failed", "the upload did not finish")
		}
		return
	}
	if err := confirm(ctx, h.st, h.Disk, s.WorkspaceID, id, reserved, n); err != nil {
		h.Disk.Remove(id)
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, Info{ID: id, Name: cleanName(name), Mime: cleanMime(typ), Size: n})
}

// Info is a file as messages show it.
type Info struct {
	ID   int64  `json:"id,string"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

func cleanName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == "" || !utf8.ValidString(name) {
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

	f, err := os.Open(h.Disk.path(Key(id)))
	if err != nil {
		slog.Error("file is in the db but not on disk", "id", id, "err", err)
		httpx.NotFound(w)
		return
	}
	defer f.Close()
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
	http.ServeContent(w, r, name, meta.CreatedAt, f)
}
