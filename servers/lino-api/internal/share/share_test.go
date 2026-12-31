// SPDX-License-Identifier: FSL-1.1-ALv2

package share

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const tenant = "https://login.example.test"

func TestStaticAssets(t *testing.T) {
	t.Parallel()
	h := Handler(http.NotFoundHandler(), tenant, "mobile")
	for name, mime := range types {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/share/"+name, nil))
			if w.Code != 200 || w.Header().Get("Content-Type") != mime || w.Body.Len() == 0 {
				t.Fatalf("missing asset %s: %d", name, w.Code)
			}
			if name == "sw.js" && w.Header().Get("Service-Worker-Allowed") != "/share/" {
				t.Error("incorrect service worker scope")
			}
			if name == "icon192.png" || name == "icon512.png" {
				cfg, err := png.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
				if err != nil {
					t.Fatalf("invalid png %s: %v", name, err)
				}
				want := 192
				if name == "icon512.png" {
					want = 512
				}
				if cfg.Width != want || cfg.Height != want {
					t.Errorf("%s dimensions = %dx%d, want %dx%d", name, cfg.Width, cfg.Height, want, want)
				}
			}
		})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/share/?code=private_code&state=private_state", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "private_code") || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unexpected share callback handling")
	}
	policy := w.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'none'", "frame-ancestors 'none'", "connect-src 'self' " + tenant, "script-src 'self'", "worker-src 'self'"} {
		if !strings.Contains(policy, directive) {
			t.Errorf("missing %s", directive)
		}
	}
}

type forbiddenUpload struct{}

func (forbiddenUpload) Read([]byte) (int, error) { panic("unexpected share body read") }

func TestCaptureBoundary(t *testing.T) {
	t.Parallel()
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	h := Handler(api, tenant, "mobile")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/share/config.json", nil))
	var config map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &config) != nil || len(config) != 2 || config["appId"] != "mobile" || config["logtoEndpoint"] != tenant {
		t.Fatal("invalid public configuration")
	}
	for _, test := range []struct {
		path string
		code int
	}{
		{"/share/config.go", 404}, {"/share/receive", 404}, {"/share/subdir/share.js", 404},
		{"/delino.lino.v1.LinoService/SaveMemory", 401},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", test.path, nil))
		if w.Code != test.code {
			t.Errorf("%s: %d", test.path, w.Code)
		}
	}
	disabled := Handler(api, "", "")
	w = httptest.NewRecorder()
	disabled.ServeHTTP(w, httptest.NewRequest("GET", "/share/", nil))
	if w.Code != 404 {
		t.Error("share was enabled without a Logto registration")
	}
	for _, handler := range []http.Handler{h, disabled} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/share/receive", forbiddenUpload{}))
		if w.Code != 405 || w.Body.Len() != 0 {
			t.Error("unexpected fallback response")
		}
	}
}
