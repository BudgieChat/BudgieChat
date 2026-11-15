// Package webui serves the web client that is built into the binary.
// dist holds a placeholder page, so the server builds without the client,
// until make web copies the chat-clients/apps/web build over it.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// dist is the web build. No all: prefix, so a stray dotfile in it (an .env, a
// source map folder) is neither embedded nor served.
//
//go:embed dist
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
		// a folder gets index.html too, never a file listing
		if info, err := fs.Stat(files, name); err != nil || info.IsDir() && name != "." {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		} else if strings.HasPrefix(name, "assets/") {
			// vite puts the content hash in these names, so a file never changes
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		server.ServeHTTP(w, r)
	})
}
