package user

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/mail"
)

// linkMail is what an invite or reset answer says about its mail: mailed when it
// went out, mail_error when the smtp server said no. Both are left out without smtp.
type linkMail struct {
	Mailed bool
	Error  string
}

func (m linkMail) addTo(out map[string]any) {
	if m.Mailed || m.Error != "" {
		out["mailed"] = m.Mailed
	}
	if m.Error != "" {
		out["mail_error"] = m.Error
	}
}

// mailLink sends a link to its person when the workspace has smtp set up. The admin
// still gets the link, so a failed mail is only told, never an error.
func (h *Handler) mailLink(r *http.Request, ws int64, to, subject, body string) linkMail {
	err := mail.Send(r.Context(), mail.FromSettings(h.settings, ws), to, subject, body)
	switch {
	case errors.Is(err, mail.ErrNotSet):
		return linkMail{}
	case err != nil:
		slog.Warn("link mail failed", "err", err)
		return linkMail{Error: err.Error()}
	}
	return linkMail{Mailed: true}
}

// serverURL is the address the admin reached the server at, the same one the web
// client puts in front of a link. The proxy passes Host, see SELF-HOST.md.
func serverURL(r *http.Request) string {
	if httpx.HTTPS(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func mailDate(t time.Time) string { return t.UTC().Format("2 Jan 2006 15:04 UTC") }
