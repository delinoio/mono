// SPDX-License-Identifier: Apache-2.0

// Package console serves the management UI without an external asset host.
package console

import (
	"embed"
	"net/http"
)

//go:embed index.html console.css console.js operations.js
var files embed.FS

// Handler owns only the root document and its embedded assets.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, files, "index.html")
	})
	mux.Handle("GET /console/", http.StripPrefix("/console/", http.FileServerFS(files)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/console/" {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
