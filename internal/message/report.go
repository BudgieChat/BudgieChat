package message

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const maxNote = 1000

var reasons = map[string]string{"spam": "spam", "harassment": "harassment", "violence_sexual": "violence or sexual content", "other": "something else"}

var errNoReviewer = errors.New("no admin to review it")

type reportBody struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
	Text   string `json:"text"` // an encrypted message as the reporter's app shows it
}

func (h *Handler) reportBody(w http.ResponseWriter, r *http.Request) (reportBody, bool) {
	var req reportBody
	if !httpx.Decode(w, r, &req) {
		return req, false
	}
	req.Note = strings.TrimSpace(req.Note)
	max := settings.Get[int](h.settings, auth.FromContext(r.Context()).WorkspaceID, "message.max_chars")
	msg := ""
	switch {
	case reasons[req.Reason] == "":
		msg = "reason must be spam, harassment, violence_sexual or other"
	case utf8.RuneCountInString(req.Note) > maxNote:
		msg = "note must be at most " + strconv.Itoa(maxNote) + " characters"
	case utf8.RuneCountInString(req.Text) > max:
		msg = "text is longer than a message can be"
	}
	if msg != "" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", msg)
	}
	return req, msg == ""
}

// ReportMessage is POST /api/messages/{id}/report {"reason", "note", "text"}.
// The admins get the message as it is now. The server cannot read an encrypted
// one, so its text comes from the reporter's app and the report says so.
func (h *Handler) ReportMessage(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	req, ok := h.reportBody(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	m, err := h.load(ctx, s, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	h.report(w, r, m.UserID, func(tx store.Store, rep *model.Report) (string, error) {
		// again inside: it may have been edited or deleted, or the reporter removed
		m, err := tx.Messages().Get(ctx, id)
		if err == nil && (m.Deleted || m.Call != nil) {
			err = errNotFound
		}
		if err != nil {
			return "", err
		}
		a, err := tx.Channels().Access(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
		if err == nil && a.Kind != "public" && !a.Member {
			err = errNotFound
		}
		if err != nil {
			return "", err
		}
		var files []json.RawMessage
		if err := json.Unmarshal(m.Files, &files); err != nil {
			return "", err
		}
		rep.MessageID, rep.Text, rep.Files = &m.ID, m.Body, len(files)
		if m.E2E != nil {
			rep.Text, rep.Sealed = req.Text, true
		}
		switch a.Kind {
		case "public":
			return "a message in #" + a.Name, nil
		case "dm":
			return "a direct message", nil
		}
		return "a message in a private channel", nil
	}, req)
}

// ReportUser is POST /api/users/{id}/report {"reason", "note"}.
func (h *Handler) ReportUser(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	req, ok := h.reportBody(w, r)
	if !ok {
		return
	}
	h.report(w, r, id, func(store.Store, *model.Report) (string, error) { return "a person", nil }, req)
}

// report writes a report about the user target and tells the admins. fill adds
// what is reported and says it in words. A second report of the same thing is
// 200 and tells nobody again.
func (h *Handler) report(w http.ResponseWriter, r *http.Request, target int64, fill func(store.Store, *model.Report) (string, error), req reportBody) {
	s := auth.FromContext(r.Context())
	ctx := r.Context()
	if target == s.UserID {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "you cannot report yourself")
		return
	}
	var id int64
	var created bool
	var admins []int64
	var what string
	err := h.st.Tx(ctx, func(tx store.Store) error {
		u, err := tx.Users().Get(ctx, target)
		if err == nil && (u.WorkspaceID != s.WorkspaceID || u.Bot || u.Deleted) {
			err = errNotFound
		}
		if err != nil {
			return err
		}
		rep := model.Report{WS: s.WorkspaceID, UserID: target, ReporterID: &s.UserID, Reason: req.Reason, Note: req.Note, CreatedAt: time.Now()}
		if what, err = fill(tx, &rep); err != nil {
			return err
		}
		// the reported admin does not see it, so someone else must
		if admins, err = tx.Reports().Admins(ctx, s.WorkspaceID, target); err != nil {
			return err
		}
		if len(admins) == 0 {
			return errNoReviewer
		}
		id, created, err = tx.Reports().Create(ctx, rep)
		return err
	})
	if errors.Is(err, errNoReviewer) {
		httpx.Error(w, http.StatusConflict, "no_reviewer", "there is no other admin here who could review this")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	if !created {
		httpx.JSON(w, http.StatusOK, map[string]any{"created": false})
		return
	}
	// only what kind of thing it is: the content stays on the admin screen
	body := fmt.Sprintf("New report: %s, for %s. Open Admin in the web app to review it.", what, reasons[req.Reason])
	// without the request's session: the bot writes, and a client that hangs up must not stop it
	h.tellAll(auth.Detached(ctx), s.WorkspaceID, admins, "report "+strconv.FormatInt(id, 10), body)
	httpx.JSON(w, http.StatusCreated, map[string]any{"created": true})
}

func (h *Handler) tellAll(ctx context.Context, ws int64, users []int64, what, body string) {
	for _, u := range users {
		if err := h.tell(ctx, ws, u, what, body); err != nil {
			slog.Warn("report not announced", "err", err)
		}
	}
}

// Reports is GET /api/admin/reports?state=open|closed. Reports about the admin
// who asks are not in it.
func (h *Handler) Reports(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	state := r.URL.Query().Get("state")
	if !slices.Contains([]string{"", "open", "closed"}, state) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "state must be open or closed")
		return
	}
	list, err := h.st.Reports().List(r.Context(), s.WorkspaceID, s.UserID, state == "closed")
	if err != nil {
		fail(w, r, err)
		return
	}
	if list == nil {
		list = []model.Report{}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"reports": list})
}

// CloseReport is POST /api/admin/reports/{id}/close; twice is fine.
func (h *Handler) CloseReport(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	err := h.st.Tx(r.Context(), func(tx store.Store) error {
		return tx.Reports().Close(r.Context(), s.WorkspaceID, s.UserID, id, time.Now())
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteReported is DELETE /api/admin/reports/{id}/message: the reported
// message goes, also from a dm or private channel the admin cannot read. The
// report is what gives the right, and only over that one message.
func (h *Handler) DeleteReported(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	rep, err := h.st.Reports().Get(ctx, s.WorkspaceID, s.UserID, id)
	if err == nil && rep.MessageID == nil {
		err = errNotFound
	}
	var m Message
	if err == nil {
		m, err = h.st.Messages().Get(ctx, *rep.MessageID)
	}
	if err == nil {
		err = h.remove(ctx, s.WorkspaceID, m)
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
