package user

import (
	"errors"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/mail"
)

// TestMail is POST /api/admin/mail/test: a mail to the admin's own address
// with the saved smtp settings. The smtp server's answer goes back as it is,
// so the admin sees why it failed.
func (h *Handler) TestMail(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	u, err := h.st.Users().Get(r.Context(), s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	err = mail.Send(r.Context(), mail.FromSettings(h.settings, s.WorkspaceID), u.Email, "Budgie test mail",
		"This is a test mail from Budgie. Mail from this workspace works.\n")
	if errors.Is(err, mail.ErrNotSet) {
		httpx.Error(w, http.StatusBadRequest, "smtp_not_set", "set smtp.host and smtp.from first")
		return
	}
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, "mail_failed", err.Error())
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"to": u.Email})
}
