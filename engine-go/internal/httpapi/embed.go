package httpapi

import (
	"embed"
	"io/fs"
	"net/http"
)

// webdist holds the compiled SvelteKit web panel so synus-hub ships as a single
// binary (ARCHITECTURE.md §2). The directory contains only a placeholder until
// the web build copies its output here; `all:` includes dotfiles so this always
// compiles even when the real assets are absent.
//
//go:embed all:webdist
var webdist embed.FS

// webHandler returns a file server for the embedded web panel and true when a
// real build (an index.html) is present. When only the placeholder exists it
// returns nil, false so the caller can skip mounting the SPA.
func webHandler() (http.Handler, bool) {
	sub, err := fs.Sub(webdist, "webdist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return spaFileServer{fs: sub, srv: http.FileServer(http.FS(sub))}, true
}

// spaFileServer serves static assets and falls back to index.html for unknown
// paths so client-side routing (SvelteKit) works on deep links.
type spaFileServer struct {
	fs  fs.FS
	srv http.Handler
}

func (s spaFileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p != "/" {
		if _, err := fs.Stat(s.fs, trimLeadingSlash(p)); err != nil {
			// Unknown path: hand the SPA its entrypoint.
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
	}
	s.srv.ServeHTTP(w, r)
}

func trimLeadingSlash(p string) string {
	if len(p) > 0 && p[0] == '/' {
		return p[1:]
	}
	return p
}
