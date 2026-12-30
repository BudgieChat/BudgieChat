package user

import (
	"errors"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const exportEvery = time.Hour

var errTooSoon = errors.New("an export was made less than an hour ago")

type exportInfo struct {
	State       string     `json:"state"` // none, preparing, ready or failed
	Size        int64      `json:"size"`
	RequestedAt *time.Time `json:"requested_at"`
	ExpiresAt   *time.Time `json:"expires_at"` // when a ready one is deleted
}

func infoOf(e model.Export) exportInfo {
	out := exportInfo{State: e.State, Size: e.Size, RequestedAt: &e.RequestedAt}
	if e.State == "ready" {
		out.ExpiresAt = e.ExpiresAt
	}
	return out
}

func expired(e model.Export) bool { return e.ExpiresAt != nil && !e.ExpiresAt.After(time.Now()) }

// StartExport is POST /api/me/export {"auth_key": "..."}: a background job
// makes a zip of the user's own data. One at a time, and one an hour. It needs
// the password: a stolen session must not carry everything away at once.
func (h *Handler) StartExport(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		AuthKey string `json:"auth_key"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	u, l, ok := h.authKey(w, r, req.AuthKey)
	if !ok {
		return
	}
	ctx := r.Context()
	f, err := h.st.Privacy().Footprint(ctx, s.WorkspaceID, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !h.files.Disk.Room(f.Bytes) {
		httpx.Error(w, http.StatusInsufficientStorage, "disk_full", "the server disk has no room for this file")
		return
	}
	now := time.Now()
	var e model.Export
	err = h.st.Tx(ctx, func(tx store.Store) error {
		if err := stillProven(ctx, tx, u, l); err != nil {
			return err
		}
		var err error
		if e, err = tx.Privacy().Export(ctx, s.UserID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err == nil && e.State == "preparing" {
			return nil
		}
		if err == nil && e.State == "ready" && now.Sub(e.RequestedAt) < exportEvery {
			return errTooSoon
		}
		if err := tx.Privacy().StartExport(ctx, s.WorkspaceID, s.UserID, file.NewExportName(), now); err != nil {
			return err
		}
		e, err = tx.Privacy().Export(ctx, s.UserID)
		return err
	})
	switch {
	case errors.Is(err, errWrongPassword):
		eraseFailed(w, r, err)
	case errors.Is(err, errTooSoon):
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(time.Until(e.RequestedAt.Add(exportEvery)).Seconds()))))
		httpx.Error(w, http.StatusTooManyRequests, "export_too_soon", "one copy of your data an hour")
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		h.Wake()
		httpx.JSON(w, http.StatusAccepted, infoOf(e))
	}
}

// ExportStatus is GET /api/me/export.
func (h *Handler) ExportStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	e, err := h.st.Privacy().Export(r.Context(), auth.FromContext(r.Context()).UserID)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && expired(e):
		httpx.JSON(w, http.StatusOK, exportInfo{State: "none"})
	case err != nil:
		httpx.Internal(w, r, err)
	default:
		httpx.JSON(w, http.StatusOK, infoOf(e))
	}
}

// ExportFile is GET /api/me/export/file: the zip, with Range so a download
// that stopped goes on. Only the session's own.
func (h *Handler) ExportFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	e, err := h.st.Privacy().Export(r.Context(), auth.FromContext(r.Context()).UserID)
	if err == nil && (e.State != "ready" || expired(e)) {
		err = store.ErrNotFound
	}
	var f *os.File
	if err == nil {
		f, err = os.Open(h.files.Disk.ExportPath(e.File))
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment",
		map[string]string{"filename": "budgie-data-" + e.RequestedAt.UTC().Format("2006-01-02") + ".zip"}))
	http.ServeContent(w, r, "", e.RequestedAt, f)
}
