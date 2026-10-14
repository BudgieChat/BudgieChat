// Package webui serves the web client that is built into the binary.
// make web copies the chat-web build into dist; a placeholder page stays there
// so the server builds without it.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the client's files. Any other path gets index.html, so the
// client's own routes work after a reload.
func Handler() http.Handler {
	files, _ := fs.Sub(dist, "dist")
	server := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "."
		}
		if _, err := fs.Stat(files, name); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		server.ServeHTTP(w, r)
	})
}
