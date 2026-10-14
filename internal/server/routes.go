package server

import (
	"context"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/channel"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/message"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/push"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/user"
	"github.com/budgiechat/budgiechat/internal/webui"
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
}

// New returns the handler with every route of the server.
func New(d Deps) http.Handler {
	db, st, a, hub, disk := d.Store, d.Settings, d.Auth, d.Hub, d.Disk
	hub.Access = func(ctx context.Context, ws, channelID, userID int64, write bool) bool {
		check := db.Channels().CanRead
		if write {
			check = db.Channels().CanWrite
		}
		ok, err := check(ctx, ws, channelID, userID)
		return err == nil && ok
	}
	users := user.NewHandler(db, st, hub, disk)
	channels := channel.NewHandler(db, st, hub)
	messages := message.NewHandler(db, st, hub, disk, notify.Deliverer{Store: db, Sender: d.Push,
		Content: func(ws int64) string { return settings.Get[string](st, ws, "push.content") }})
	files := file.NewHandler(db, st, disk)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	mux.HandleFunc("POST /api/setup", users.Setup)
	mux.HandleFunc("POST /api/login", users.Login)
	mux.Handle("POST /api/logout", a.Require(users.Logout))
	mux.Handle("GET /api/ws", a.Require(hub.Serve))
	mux.Handle("POST /api/invites", a.RequireAdmin(users.CreateInvite))
	mux.HandleFunc("POST /api/invites/{token}/accept", users.AcceptInvite)

	mux.Handle("GET /api/me", a.Require(users.Me))
	mux.Handle("PATCH /api/me", a.Require(users.PatchMe))
	mux.Handle("PUT /api/me/push-token", a.Require(users.PutPushToken))
	mux.Handle("PUT /api/me/avatar", a.Require(users.PutAvatar))
	mux.Handle("DELETE /api/me/avatar", a.Require(users.DeleteAvatar))
	mux.Handle("GET /api/users", a.Require(users.List))
	mux.Handle("POST /api/users/{id}/reset-password", a.RequireAdmin(users.ResetPassword))
	mux.Handle("POST /api/users/{id}/deactivate", a.RequireAdmin(users.Deactivate))

	mux.Handle("GET /api/channels", a.Require(channels.List))
	mux.Handle("GET /api/channels/browse", a.Require(channels.Browse))
	mux.Handle("POST /api/channels", a.Require(channels.Create))
	mux.Handle("POST /api/channels/{id}/join", a.Require(channels.Join))
	mux.Handle("POST /api/channels/{id}/leave", a.Require(channels.Leave))
	mux.Handle("POST /api/channels/{id}/members", a.Require(channels.AddMember))
	mux.Handle("DELETE /api/channels/{id}/members/{user_id}", a.Require(channels.RemoveMember))
	mux.Handle("PATCH /api/channels/{id}/prefs", a.Require(channels.Prefs))
	mux.Handle("POST /api/dms", a.Require(channels.OpenDM))

	mux.Handle("GET /api/channels/{id}/messages", a.Require(messages.List))
	mux.Handle("POST /api/channels/{id}/messages", a.Require(messages.Send))
	mux.Handle("GET /api/messages/{id}/replies", a.Require(messages.Replies))
	mux.Handle("POST /api/channels/{id}/read", a.Require(messages.ReadChannel))
	mux.Handle("POST /api/threads/{root_id}/read", a.Require(messages.ReadThread))
	mux.Handle("GET /api/sync", a.Require(messages.Sync))
	mux.Handle("GET /api/search", a.Require(messages.Search))

	mux.Handle("POST /api/files", a.Require(files.Upload))
	mux.Handle("GET /api/files/{id}", a.Require(files.Download))
	mux.Handle("PATCH /api/messages/{id}", a.Require(messages.Edit))
	mux.Handle("DELETE /api/messages/{id}", a.Require(messages.Delete))
	mux.Handle("PUT /api/messages/{id}/reactions/{emoji}", a.Require(messages.React))
	mux.Handle("DELETE /api/messages/{id}/reactions/{emoji}", a.Require(messages.Unreact))

	// unknown api paths are 404; every other path is the web client
	mux.Handle("GET /api/", http.NotFoundHandler())
	mux.Handle("GET /", webui.Handler())

	mux.Handle("GET /api/admin/settings", a.RequireAdmin(st.HandleList))
	mux.Handle("PATCH /api/admin/settings", a.RequireAdmin(st.HandlePatch))

	// the web client logs in with a cookie, so block cross site writes
	return http.NewCrossOriginProtection().Handler(mux)
}
