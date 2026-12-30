package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/budgiechat/budgiechat/internal/auth"
	callsrv "github.com/budgiechat/budgiechat/internal/call"
	"github.com/budgiechat/budgiechat/internal/channel"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/user"
	"github.com/budgiechat/budgiechat/internal/webui"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

// Deps is what the routes need from main.
type Deps struct {
	Store    store.Store
	Settings *settings.Store
	Auth     *auth.Auth
	Hub      *realtime.Hub
	Disk     file.Disk
	Push     push.Sender
	// License says which Pro features are on; nil is a build without Pro
	License *license.Store
	// SetupCode is what POST /api/setup asks for; main prints it while the server has no workspace
	SetupCode string
	// Worker gets the reminders; New runs before the worker starts
	Worker *notify.Worker
	// Calls is the voice and screen server; nil means calls are off
	Calls *callsrv.Manager
}

// New returns the handler with every route of the server.
func New(d Deps) http.Handler {
	// write transactions of handlers check the session again
	db, st, a, hub := auth.Guard(d.Store), d.Settings, d.Auth, d.Hub
	files := file.Stores{Disk: d.Disk, Settings: st}
	hub.Access = func(ctx context.Context, ws, channelID, userID int64, write bool) (bool, error) {
		if write {
			return db.Channels().CanWrite(ctx, ws, channelID, userID)
		}
		return db.Channels().CanRead(ctx, ws, channelID, userID)
	}
	hub.Recheck = a.Check
	if d.Calls != nil {
		hub.Calls = d.Calls
	}
	lic := d.License
	if lic == nil {
		lic = license.New(db, nil, hub)
	}
	users := user.NewHandler(db, st, hub, files, lic, d.SetupCode)
	channels := channel.NewHandler(db, st, hub)
	deliver := notify.Deliverer{Store: db, Sender: d.Push, RelayKey: func(ws int64) string { return settings.Get[string](st, ws, "push.relay_key") }}
	messages := message.NewHandler(db, st, hub, files, deliver, lic)
	if d.Calls != nil {
		d.Calls.Lines = messages
	}
	if d.Worker != nil {
		d.Worker.Reminders = messages
		d.Worker.Jobs = messages.Jobs()
		d.Worker.DNDRule = lic.DNDRule
		d.Worker.Publish = hub.Publish
		d.Worker.Digest = deliver.Digest
	}
	users.Wake = messages.Wake
	uploads := file.NewHandler(db, st, files)
	writes := newWriteLimit(st)
	reads := newReadLimit()
	account, reports := newAccountLimit(), newReportLimit()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("GET /api/setup", users.SetupNeeded)
	mux.HandleFunc("POST /api/setup", users.Setup)
	mux.HandleFunc("POST /api/prelogin", users.Prelogin)
	mux.HandleFunc("POST /api/login", users.Login)
	mux.HandleFunc("GET /api/reset/{token}", users.ResetKey)
	mux.HandleFunc("POST /api/reset/{token}", users.Reset)
	mux.Handle("POST /api/logout", a.Require(users.Logout))
	mux.Handle("GET /api/ws", a.Require(hub.Serve))
	mux.Handle("GET /api/calls", a.Require(d.Calls.List))
	mux.Handle("POST /api/invites", a.RequireAdmin(writes.wrap(users.CreateInvite)))
	mux.Handle("GET /api/invites", a.RequireAdmin(users.ListInvites))
	mux.Handle("DELETE /api/invites/{id}", a.RequireAdmin(users.DeleteInvite))
	mux.HandleFunc("POST /api/invites/{token}/accept", users.AcceptInvite)

	mux.Handle("GET /api/me", a.Require(users.Me))
	mux.Handle("PATCH /api/me", a.Require(writes.wrap(users.PatchMe)))
	mux.Handle("PUT /api/me/push-token", a.Require(writes.wrap(users.PutPushToken)))
	mux.Handle("POST /api/me/keys", a.Require(users.MyKeys))
	mux.Handle("PUT /api/me/recovery", a.Require(writes.wrap(users.SetRecovery)))
	mux.Handle("POST /api/me/password", a.Require(users.ChangePassword))
	mux.Handle("PUT /api/me/avatar", a.Require(writes.wrap(users.PutAvatar)))
	mux.Handle("DELETE /api/me/avatar", a.Require(writes.wrap(users.DeleteAvatar)))
	mux.Handle("POST /api/me/verify", a.Require(account.wrap(users.Verify)))
	mux.Handle("DELETE /api/me", a.Require(account.wrap(users.DeleteMe)))
	mux.Handle("POST /api/me/export", a.Require(account.wrap(users.StartExport)))
	mux.Handle("GET /api/me/export", a.Require(users.ExportStatus))
	mux.Handle("GET /api/me/export/file", a.Require(users.ExportFile))
	mux.Handle("GET /api/users", a.Require(users.List))
	mux.Handle("DELETE /api/users/{id}", a.RequireAdmin(account.wrap(users.DeleteUser)))
	mux.Handle("POST /api/users/{id}/report", a.Require(reports.wrap(messages.ReportUser)))
	mux.Handle("GET /api/admin/erasures", a.RequireAdmin(users.Erasures))
	mux.Handle("POST /api/admin/erasures/{id}/retry", a.RequireAdmin(writes.wrap(users.RetryErasure)))
	mux.Handle("POST /api/users/{id}/reset-link", a.RequireAdmin(users.CreateResetLink))
	mux.Handle("POST /api/users/{id}/deactivate", a.RequireAdmin(users.Deactivate))

	mux.Handle("GET /api/channels", a.Require(channels.List))
	mux.Handle("GET /api/channels/browse", a.Require(channels.Browse))
	mux.Handle("POST /api/channels", a.Require(writes.wrap(channels.Create)))
	mux.Handle("POST /api/channels/{id}/join", a.Require(writes.wrap(channels.Join)))
	mux.Handle("POST /api/channels/{id}/leave", a.Require(writes.wrap(channels.Leave)))
	mux.Handle("GET /api/channels/{id}/members", a.Require(channels.Members))
	mux.Handle("POST /api/channels/{id}/members", a.Require(writes.wrap(channels.AddMember)))
	mux.Handle("DELETE /api/channels/{id}/members/{user_id}", a.Require(channels.RemoveMember))
	mux.Handle("PATCH /api/channels/{id}/prefs", a.Require(reads.wrap(channels.Prefs)))
	mux.Handle("POST /api/dms", a.Require(writes.wrap(channels.OpenDM)))

	mux.Handle("GET /api/channels/{id}/messages", a.Require(messages.List))
	mux.Handle("POST /api/channels/{id}/messages", a.Require(writes.wrap(messages.Send)))
	mux.Handle("GET /api/messages/{id}", a.Require(messages.Get))
	mux.Handle("GET /api/messages/{id}/replies", a.Require(messages.Replies))
	mux.Handle("POST /api/channels/{id}/read", a.Require(reads.wrap(messages.ReadChannel)))
	mux.Handle("POST /api/threads/{root_id}/read", a.Require(reads.wrap(messages.ReadThread)))
	mux.Handle("GET /api/sync", a.Require(messages.Sync))
	mux.Handle("GET /api/search", a.Require(messages.Search))

	mux.Handle("POST /api/files", a.Require(writes.wrap(uploads.Upload)))
	mux.Handle("GET /api/files/{id}", a.Require(uploads.Download))
	mux.Handle("PATCH /api/messages/{id}", a.Require(writes.wrap(messages.Edit)))
	mux.Handle("DELETE /api/messages/{id}", a.Require(writes.wrap(messages.Delete)))
	mux.Handle("POST /api/messages/{id}/report", a.Require(reports.wrap(messages.ReportMessage)))
	mux.Handle("GET /api/admin/reports", a.RequireAdmin(messages.Reports))
	mux.Handle("POST /api/admin/reports/{id}/close", a.RequireAdmin(writes.wrap(messages.CloseReport)))
	mux.Handle("DELETE /api/admin/reports/{id}/message", a.RequireAdmin(writes.wrap(messages.DeleteReported)))
	mux.Handle("PUT /api/messages/{id}/reactions/{emoji}", a.Require(writes.wrap(messages.React)))
	mux.Handle("DELETE /api/messages/{id}/reactions/{emoji}", a.Require(writes.wrap(messages.Unreact)))
	mux.Handle("PUT /api/messages/{id}/pin", a.Require(writes.wrap(messages.Pin)))
	mux.Handle("DELETE /api/messages/{id}/pin", a.Require(writes.wrap(messages.Unpin)))
	mux.Handle("GET /api/channels/{id}/pins", a.Require(messages.Pinned))
	mux.Handle("POST /api/reminders", a.Require(writes.wrap(messages.CreateReminder)))
	mux.Handle("GET /api/reminders", a.Require(messages.ListReminders))
	mux.Handle("POST /api/reminders/{id}/done", a.Require(writes.wrap(messages.DoneReminder)))
	mux.Handle("DELETE /api/reminders/{id}", a.Require(writes.wrap(messages.DeleteReminder)))

	// unknown api paths are 404; every other path is the web client
	mux.Handle("GET /api/", apiMiss(mux))
	mux.Handle("GET /", webHeaders(webui.Handler()))

	mux.Handle("GET /api/admin/settings", a.RequireAdmin(st.HandleList))
	mux.Handle("PATCH /api/admin/settings", a.RequireAdmin(st.HandlePatch))
	mux.Handle("GET /api/admin/push", a.RequireAdmin(pushStatus(db, st, d.Push)))
	mux.Handle("PUT /api/admin/license", a.RequireAdmin(lic.HandlePut))
	mux.Handle("POST /api/admin/mail/test", a.RequireAdmin(writes.wrap(users.TestMail)))
	mux.Handle("GET /api/admin/storage", a.RequireAdmin(uploads.Storage))
	mux.Handle("POST /api/admin/storage/test", a.RequireAdmin(writes.wrap(uploads.TestStorage)))

	hooks := &webhooks{db: db, hub: hub, msgs: messages, limit: newHookLimit(st), badSig: newBadSigLimit(), seen: newDeliveries()}
	mux.Handle("GET /api/admin/webhooks", a.RequireAdmin(hooks.list))
	mux.Handle("POST /api/admin/webhooks", a.RequireAdmin(writes.wrap(hooks.create)))
	mux.Handle("POST /api/admin/webhooks/{id}/token", a.RequireAdmin(writes.wrap(hooks.token)))
	mux.Handle("PATCH /api/admin/webhooks/{id}", a.RequireAdmin(writes.wrap(hooks.update)))
	mux.Handle("DELETE /api/admin/webhooks/{id}", a.RequireAdmin(hooks.delete))
	// no session and no Origin: senders are servers, the token in the url is the key
	mux.HandleFunc("POST /hooks/{token}", hooks.receive)
	mux.HandleFunc("POST /hooks/{token}/{kind}", hooks.receive)

	// the Pro module's own endpoints, when the build has it
	if p := lic.Pro(); p != nil {
		host := pro.Host{Store: db, Licensed: lic.On,
			ToUsers: func(users []int64, e map[string]any) { hub.Publish(users, e, nil) }}
		for pattern, h := range p.Routes(host) {
			if !strings.HasPrefix(pattern, "GET ") {
				h = writes.wrap(h)
			}
			mux.Handle(pattern, a.Require(h))
		}
	}

	// the web client logs in with a cookie, so block cross site writes
	csrf := http.NewCrossOriginProtection()
	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, http.StatusForbidden, "cross_origin", "cross site requests are not allowed")
	}))
	return csrf.Handler(apiErrors(mux))
}

// apiErrors sends api requests the mux has no route for to apiMiss; the mux's
// own 404 and 405 are plain text.
func apiErrors(mux *http.ServeMux) http.Handler {
	miss := apiMiss(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if pattern == "" && strings.HasPrefix(r.URL.Path, "/api/") {
			miss.ServeHTTP(w, r)
			return
		}
		// under /hooks/ only the two POST routes exist, the web ui is not there
		if strings.HasPrefix(r.URL.Path, "/hooks/") && !strings.HasPrefix(pattern, "POST /hooks/") {
			httpx.NotFound(w)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// apiMiss answers in json: 405 when the path has other methods, else 404.
func apiMiss(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var allow []string
		for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			try := *r
			try.Method = m
			// the catch-alls match every path, they say nothing about this one
			if _, p := mux.Handler(&try); p != "" && p != "GET /api/" && p != "GET /" {
				allow = append(allow, m)
			}
		}
		if len(allow) == 0 {
			httpx.NotFound(w)
			return
		}
		w.Header().Set("Allow", strings.Join(allow, ", "))
		httpx.Error(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not allowed here")
	})
}

// webCSP lets the client load only its own scripts. Svelte sets style attributes,
// so inline styles stay allowed. wasm-unsafe-eval is for the crypto library's
// webassembly, which runs argon2id at login; plain eval stays off.
const webCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

// webHeaders keeps the client out of other sites' frames and stops type sniffing.
// /api/files sets its own, stricter headers.
func webHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", webCSP)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN") // for browsers without csp level 2
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		// a day to start with; a browser that saw it over https never tries http
		if httpx.HTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=86400")
		}
		next.ServeHTTP(w, r)
	})
}
