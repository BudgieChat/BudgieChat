package user

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // DecodeConfig needs the decoders
	_ "image/png"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// checkAvatar returns the mime type of a JPEG or PNG no bigger than maxPx on
// each side, or a message for the client. Only the header is decoded.
func checkAvatar(data []byte, maxPx int) (string, string) {
	typ := http.DetectContentType(data)
	if typ != "image/png" && typ != "image/jpeg" {
		return "", "avatar must be a JPEG or PNG"
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", "avatar is not a valid image"
	}
	if cfg.Width > maxPx || cfg.Height > maxPx {
		return "", fmt.Sprintf("avatar must be at most %dx%d pixels", maxPx, maxPx)
	}
	return typ, ""
}

// PutAvatar is PUT /api/me/avatar with one multipart part named file.
func (h *Handler) PutAvatar(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	maxBytes := int64(settings.Get[int](h.settings, s.WorkspaceID, "avatar.max_kb")) << 10
	if r.ContentLength < 0 || r.ContentLength > maxBytes+64<<10 {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "avatar_too_large", "avatar is over avatar.max_kb")
		return
	}
	mr, err := r.MultipartReader()
	var part *multipart.Part
	if err == nil {
		part, err = mr.NextPart()
	}
	if err != nil || part.FormName() != "file" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "send the image as a multipart part named file")
		return
	}
	data, err := io.ReadAll(io.LimitReader(part, maxBytes+1))
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, "upload_failed", "the upload did not finish")
		return
	}
	if int64(len(data)) > maxBytes {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "avatar_too_large", "avatar is over avatar.max_kb")
		return
	}
	typ, msg := checkAvatar(data, settings.Get[int](h.settings, s.WorkspaceID, "avatar.max_px"))
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_image", msg)
		return
	}

	ctx := r.Context()
	quota := int64(settings.Get[int](h.settings, s.WorkspaceID, "storage.quota_gb")) << 30
	id, err := file.Save(ctx, h.st, h.disk, s.WorkspaceID, s.UserID, "avatar", "avatar", typ, data, quota)
	if errors.Is(err, file.ErrQuota) {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "the workspace has no room for this file")
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if err := h.setAvatar(ctx, s, &id); err != nil {
		// the new file is not used; drop it
		h.st.Files().Free(context.WithoutCancel(ctx), id)
		h.disk.Remove(id)
		httpx.Internal(w, r, err)
		return
	}
	h.Me(w, r)
}

// DeleteAvatar is DELETE /api/me/avatar; clients then draw the initials.
func (h *Handler) DeleteAvatar(w http.ResponseWriter, r *http.Request) {
	if err := h.setAvatar(r.Context(), auth.FromContext(r.Context()), nil); err != nil {
		httpx.Internal(w, r, err)
		return
	}
	h.Me(w, r)
}

// setAvatar points the user at a new avatar (nil for none), deletes the old file
// and tells the workspace. Two changes at once wait on the user row.
func (h *Handler) setAvatar(ctx context.Context, s auth.Session, id *int64) error {
	var old []int64
	err := h.st.Tx(ctx, func(tx store.Store) error {
		prev, err := tx.Users().AvatarID(ctx, s.UserID)
		if err != nil {
			return err
		}
		if err := tx.Users().SetAvatar(ctx, s.UserID, id); err != nil {
			return err
		}
		if prev == nil {
			return nil
		}
		old, err = tx.Files().Free(ctx, *prev)
		return err
	})
	if err != nil {
		return err
	}
	h.disk.Remove(old...)
	h.updated(ctx, s.WorkspaceID, s.UserID)
	return nil
}
