package server

import (
	"context"
	"net/http"
	"strings"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/channel"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/user"
	"github.com/budgiechat/budgiechat/internal/webui"
	"github.com/budgiechat/budgiechat/pro"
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
}

// New returns the handler with every route of the server.
func New(d Deps) http.Handler {
	// write transactions of handlers check the session again
	db, st, a, hub, disk := auth.Guard(d.Store), d.Settings, d.Auth, d.Hub, d.Disk
	hub.Access = func(ctx context.Context, ws, channelID, userID int64, write bool) bool {
		check := db.Channels().CanRead
		if write {
			check = db.Channels().CanWrite
		}
		ok, err := check(ctx, ws, channelID, userID)
		return err == nil && ok
	}
	hub.Recheck = a.Check
	lic := d.License
	if lic == nil {
		lic = license.New(db, nil, hub)
	}
	users := user.NewHandler(db, st, hub, disk, lic, d.SetupCode)
	channels := channel.NewHandler(db, st, hub)
	messages := message.NewHandler(db, st, hub, disk, notify.Deliverer{Store: db, Sender: d.Push,
		Content: func(ws int64) string { return settings.Get[string](st, ws, "push.content") }}, lic)
	files := file.NewHandler(db, st, disk)
	writes := newWriteLimit(st)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("GET /api/setup", users.SetupNeeded)
	mux.HandleFunc("POST /api/setup", users.Setup)
	mux.HandleFunc("POST /api/prelogin", users.Prelogin)
	mux.HandleFunc("POST /api/login", users.Login)
	mux.HandleFunc("POST /api/reset/{token}", users.Reset)
	mux.Handle("POST /api/logout", a.Require(users.Logout))
	mux.Handle("GET /api/ws", a.Require(hub.Serve))
	mux.Handle("POST /api/invites", a.RequireAdmin(writes.wrap(users.CreateInvite)))
	mux.Handle("GET /api/invites", a.RequireAdmin(users.ListInvites))
	mux.Handle("DELETE /api/invites/{id}", a.RequireAdmin(users.DeleteInvite))
	mux.HandleFunc("POST /api/invites/{token}/accept", users.AcceptInvite)

	mux.Handle("GET /api/me", a.Require(users.Me))
	mux.Handle("PATCH /api/me", a.Require(users.PatchMe))
	mux.Handle("PUT /api/me/push-token", a.Require(users.PutPushToken))
	mux.Handle("POST /api/me/keys", a.Require(users.MyKeys))
	mux.Handle("PUT /api/me/keys/{kid}", a.Require(users.LockKey))
	mux.Handle("GET /api/me/pins", a.Require(users.Pins))
	mux.Handle("PUT /api/me/pins", a.Require(users.PutPins))
	mux.Handle("GET /api/users/{id}/keys", a.Require(users.UserKeys))
	mux.Handle("POST /api/me/password", a.Require(users.ChangePassword))
	mux.Handle("PUT /api/me/avatar", a.Require(users.PutAvatar))
	mux.Handle("DELETE /api/me/avatar", a.Require(users.DeleteAvatar))
	mux.Handle("GET /api/users", a.Require(users.List))
	mux.Handle("POST /api/users/{id}/reset-link", a.RequireAdmin(users.CreateResetLink))
	mux.Handle("POST /api/users/{id}/deactivate", a.RequireAdmin(users.Deactivate))

	mux.Handle("GET /api/channels", a.Require(channels.List))
	mux.Handle("GET /api/channels/browse", a.Require(channels.Browse))
	mux.Handle("POST /api/channels", a.Require(channels.Create))
	mux.Handle("POST /api/channels/{id}/join", a.Require(channels.Join))
	mux.Handle("POST /api/channels/{id}/leave", a.Require(channels.Leave))
	mux.Handle("GET /api/channels/{id}/members", a.Require(channels.Members))
	mux.Handle("POST /api/channels/{id}/members", a.Require(channels.AddMember))
	mux.Handle("DELETE /api/channels/{id}/members/{user_id}", a.Require(channels.RemoveMember))
	mux.Handle("PATCH /api/channels/{id}/prefs", a.Require(channels.Prefs))
	mux.Handle("POST /api/dms", a.Require(channels.OpenDM))

	mux.Handle("GET /api/channels/{id}/messages", a.Require(messages.List))
	mux.Handle("POST /api/channels/{id}/messages", a.Require(writes.wrap(messages.Send)))
	mux.Handle("GET /api/messages/{id}/replies", a.Require(messages.Replies))
	mux.Handle("POST /api/channels/{id}/read", a.Require(messages.ReadChannel))
	mux.Handle("POST /api/threads/{root_id}/read", a.Require(messages.ReadThread))
	mux.Handle("GET /api/sync", a.Require(messages.Sync))
	mux.Handle("GET /api/search", a.Require(messages.Search))

	mux.Handle("POST /api/files", a.Require(writes.wrap(files.Upload)))
	mux.Handle("GET /api/files/{id}", a.Require(files.Download))
	mux.Handle("PATCH /api/messages/{id}", a.Require(writes.wrap(messages.Edit)))
	mux.Handle("DELETE /api/messages/{id}", a.Require(writes.wrap(messages.Delete)))
	mux.Handle("PUT /api/messages/{id}/reactions/{emoji}", a.Require(writes.wrap(messages.React)))
	mux.Handle("DELETE /api/messages/{id}/reactions/{emoji}", a.Require(writes.wrap(messages.Unreact)))

	// unknown api paths are 404; every other path is the web client
	mux.Handle("GET /api/", http.NotFoundHandler())
	mux.Handle("GET /", webHeaders(webui.Handler()))

	mux.Handle("GET /api/admin/settings", a.RequireAdmin(st.HandleList))
	mux.Handle("PATCH /api/admin/settings", a.RequireAdmin(st.HandlePatch))
	mux.Handle("PUT /api/admin/license", a.RequireAdmin(lic.HandlePut))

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
	return http.NewCrossOriginProtection().Handler(mux)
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
		next.ServeHTTP(w, r)
	})
}
