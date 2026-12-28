// SPDX-License-Identifier: Apache-2.0

// Package console serves the management UI without an external asset host.
package console

import (
	"io/fs"
	"net/http"
)

func serveConsoleFile(w http.ResponseWriter, r *http.Request, name string) {
	// Replace the standalone server's sandbox only for an embedded console file.
	if info, err := fs.Stat(files, name); err == nil && info.Mode().IsRegular() {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
	}
	http.ServeFileFS(w, r, files, name)
}

// Handler owns only the root document and its embedded assets.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if files == nil {
			http.Error(w, "This Gateway build includes the API and CLI only. Install the release with the web console to sign in here.", http.StatusServiceUnavailable)
			return
		}
		serveConsoleFile(w, r, "dist/index.html")
	})
	if files != nil {
		for _, name := range []string{"console.css", "console.js", "icon.svg", "notices.txt"} {
			mux.HandleFunc("GET /console/"+name, func(w http.ResponseWriter, r *http.Request) {
				serveConsoleFile(w, r, "dist/console/"+name)
			})
		}
		// One text catalog for each language besides English.
		mux.HandleFunc("GET /console/messages/{name}", func(w http.ResponseWriter, r *http.Request) {
			serveConsoleFile(w, r, "dist/console/messages/"+r.PathValue("name"))
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}
