// SPDX-License-Identifier: FSL-1.1-ALv2

// Package share serves the mobile capture page alongside the Lino API.
package share

import (
	"embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

//go:embed assets
var files embed.FS

// Allow only release assets. A test fixture or a source map in the embedded
// directory must never become a public file by accident.
var types = map[string]string{
	"index.html":           "text/html; charset=utf-8",
	"manifest.webmanifest": "application/manifest+json",
	"sw.js":                "text/javascript; charset=utf-8",
	"auth.js":              "text/javascript; charset=utf-8",
	"drafts.js":            "text/javascript; charset=utf-8",
	"share.js":             "text/javascript; charset=utf-8",
	"share.css":            "text/css; charset=utf-8",
	"messages.json":        "application/json",
	"icon192.png":          "image/png",
	"icon512.png":          "image/png",
}

// Handler expects the validated tenant origin and the public SPA registration.
// The capture page sends confirmed saves to the existing authenticated API.
func Handler(api http.Handler, endpoint, appID string) http.Handler {
	config, _ := json.Marshal(struct {
		Endpoint string `json:"logtoEndpoint"`
		AppID    string `json:"appId"`
	}{endpoint, appID})
	policy := "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; connect-src 'self' " + endpoint + "; style-src 'self'; img-src 'self'; script-src 'self'; worker-src 'self'; manifest-src 'self'"
	mux := http.NewServeMux()
	mux.Handle("/", api)
	mux.HandleFunc("/share/", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", policy)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// Only the installed service worker accepts a share. Never decode an
			// unconfirmed submission if the browser falls back to the network.
			h.Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if appID == "" || endpoint == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/share/")
		if name == "" {
			name = "index.html"
		}
		content := config
		mime := "application/json"
		if name != "config.json" {
			mime = types[name]
			if mime == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var err error
			content, err = files.ReadFile("assets/" + name)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		if name == "sw.js" {
			h.Set("Service-Worker-Allowed", "/share/")
		}
		h.Set("Content-Type", mime)
		h.Set("Content-Length", strconv.Itoa(len(content)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(content)
		}
	})
	return mux
}
