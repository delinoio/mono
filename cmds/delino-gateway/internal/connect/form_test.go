// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

const testKey = "sk-very-secret-provider-key"

func openForm(t *testing.T, page Page, timeout time.Duration) *Form {
	t.Helper()
	page.Service, page.Account, page.Pool, page.Server = "OpenCode Go", "go-1", "plans", "https://gateway.example.org"
	f, err := OpenForm(page, timeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

type attempt struct {
	method, url, host, body string
	header                  map[string]string
}

func send(t *testing.T, a attempt) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(a.method, a.url, strings.NewReader(a.body))
	if err != nil {
		t.Fatal(err)
	}
	if a.host != "" {
		req.Host = a.host
	}
	for k, v := range a.header {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(body)
}

var tokenPattern = regexp.MustCompile(`name="token" value="([^"]+)"`)

func TestFormChecksPeerBeforeDispatch(t *testing.T) {
	t.Parallel()
	const currentUID = 65534
	for _, peer := range []struct {
		name, overflow string
		uid            uint32
		found, warn    bool
	}{
		{"other user", "65534\n", 1002, true, false},
		{"unknown owner", "65534\n", 0, false, true},
		{"owner matches default overflow UID", "65534\n", currentUID, true, true},
		{"owner matches configured root overflow UID", "0\n", 0, true, true},
	} {
		t.Run(peer.name, func(t *testing.T) {
			owner, found := peer.uid, peer.found
			proc := fstest.MapFS{
				"self/uid_map":           {Data: []byte("         0     100000      65536\n")},
				"sys/kernel/overflowuid": {Data: []byte(peer.overflow)},
			}
			client := netip.MustParseAddrPort("127.0.0.1:50000")
			server := netip.MustParseAddrPort("127.0.0.1:8000")
			var notice bytes.Buffer
			f := &Form{
				page: Page{Authorization: &Authorization{}}, port: "8000", path: "/test-page", csrf: "test-token",
				authorized: true, entries: make(chan Entry, 1), failed: make(chan error, 1),
				allowPeer: requireFormPeer(currentUID, func(gotClient, gotServer netip.AddrPort) (uint32, bool) {
					if gotClient != client || gotServer != server {
						t.Fatalf("lookup got %v -> %v, want %v -> %v", gotClient, gotServer, client, server)
					}
					return owner, found
				}, proc, &notice),
			}
			request := func(method, address string, body io.Reader) *httptest.ResponseRecorder {
				ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(server))
				r := httptest.NewRequestWithContext(ctx, method, address, body)
				r.RemoteAddr = client.String()
				if method == http.MethodPost {
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					r.Header.Set("Origin", "http://"+r.Host)
				}
				w := httptest.NewRecorder()
				f.ServeHTTP(w, r)
				return w
			}

			for _, req := range []struct {
				method, address string
				body            io.Reader
			}{
				{http.MethodGet, f.URL(), nil},
				{http.MethodPost, f.URL(), strings.NewReader("token=test-token&own=yes")},
				{http.MethodGet, f.callback(), nil},
			} {
				w := request(req.method, req.address, req.body)
				if w.Code != http.StatusForbidden || w.Body.String() != "forbidden\n" || f.done() {
					t.Errorf("%s %s: status = %d, claimed = %t", req.method, req.address, w.Code, f.done())
				}
			}
			if t.Failed() {
				return
			}
			if msg := notice.String(); peer.warn {
				if strings.Count(msg, "terminal prompt") != 1 || !strings.Contains(msg, "standard input") || !strings.Contains(msg, "DELINO_GATEWAY_PROVIDER_KEY") {
					t.Fatalf("wrong diagnostic: %s", msg)
				}
			} else if msg != "" {
				t.Fatalf("unexpected diagnostic: %s", msg)
			}

			proc["sys/kernel/overflowuid"].Data = []byte("60000\n")
			for _, allowed := range []uint32{currentUID, 0} {
				owner, found = allowed, true
				if w := request(http.MethodGet, f.URL(), nil); w.Code != http.StatusOK || !tokenPattern.MatchString(w.Body.String()) {
					t.Fatalf("UID %d could not load page: %d", owner, w.Code)
				}
			}
			if w := request(http.MethodGet, f.callback(), nil); w.Code != http.StatusOK {
				t.Fatalf("root could not complete callback: %d", w.Code)
			}
			if _, err := f.Wait(t.Context()); !errors.Is(err, ErrDenied) {
				t.Fatalf("Wait after allowed callback = %v", err)
			}
		})
	}
}

func submission(t *testing.T, f *Form, fields url.Values) attempt {
	t.Helper()
	status, _, body := send(t, attempt{method: "GET", url: f.URL()})
	match := tokenPattern.FindStringSubmatch(body)
	if status != 200 || match == nil {
		t.Fatal(status, body)
	}
	fields.Set("token", match[1])
	u, _ := url.Parse(f.URL())
	return attempt{method: "POST", url: f.URL(), body: fields.Encode(), header: map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Origin": "http://" + u.Host, "Sec-Fetch-Site": "same-origin",
	}}
}

func TestFormRequiresItsOwnPage(t *testing.T) {
	t.Parallel()
	f := openForm(t, Page{KeyURL: "https://vendor.example/keys", PolicyURL: "https://vendor.example/policy"}, 0)
	u, _ := url.Parse(f.URL())
	if u.Hostname() != "127.0.0.1" || len(u.Path) < 40 {
		t.Fatal(u)
	}
	status, header, body := send(t, attempt{method: "GET", url: f.URL()})
	if status != 200 || !strings.Contains(body, "https://vendor.example/keys") || strings.Contains(body, "<script") {
		t.Fatal(status, body)
	}
	policy := header.Get("Content-Security-Policy")
	if header.Get("Cache-Control") != "no-store" || header.Get("Referrer-Policy") != "same-origin" || header.Get("X-Frame-Options") != "DENY" ||
		!strings.HasPrefix(policy, "default-src 'none'; style-src 'nonce-") || !strings.Contains(policy, "form-action 'self';") || !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Fatal(header)
	}
	good := submission(t, f, url.Values{"key": {testKey}, "own": {"yes"}})
	for name, change := range map[string]func(*attempt){
		"another host name":   func(a *attempt) { a.host = "attacker.example:" + u.Port() },
		"localhost":           func(a *attempt) { a.host = "localhost:" + u.Port() },
		"host without port":   func(a *attempt) { a.host = "127.0.0.1" },
		"another path":        func(a *attempt) { a.url = "http://" + u.Host + "/" },
		"no origin":           func(a *attempt) { a.header["Origin"] = "" },
		"null origin":         func(a *attempt) { a.header["Origin"] = "null" },
		"another origin":      func(a *attempt) { a.header["Origin"] = "https://attacker.example" },
		"another site":        func(a *attempt) { a.header["Sec-Fetch-Site"] = "cross-site" },
		"another media type":  func(a *attempt) { a.header["Content-Type"] = "text/plain" },
		"no token":            func(a *attempt) { a.body = "key=x&own=yes" },
		"wrong token":         func(a *attempt) { a.body = "key=x&own=yes&token=x" },
		"token of the URL":    func(a *attempt) { a.body = "key=x&own=yes&token=" + strings.TrimPrefix(u.Path, "/") },
		"another method":      func(a *attempt) { a.method = "PUT" },
		"a body that is long": func(a *attempt) { a.body = "key=" + strings.Repeat("x", 300_000) + "&" + a.body },
	} {
		bad := good
		bad.header = map[string]string{}
		for k, v := range good.header {
			bad.header[k] = v
		}
		change(&bad)
		if status, _, body := send(t, bad); status < 403 || status > 405 || strings.Contains(body, testKey) {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	// A bad request must neither use nor close the page.
	for _, fields := range []url.Values{{"key": {testKey}}, {"key": {"two words"}, "own": {"yes"}}, {"key": {"dgv_key"}, "own": {"yes"}}} {
		if status, _, body := send(t, submission(t, f, fields)); status != 422 || !strings.Contains(body, `role="alert"`) {
			t.Error(status, body)
		}
	}
	done := make(chan Entry, 1)
	go func() {
		e, err := f.Wait(t.Context())
		if err != nil {
			t.Error(err)
		}
		e.Reply(true, "Saved <here>.")
		done <- e
	}()
	if status, _, body = send(t, good); status != 200 || !strings.Contains(body, "Saved &lt;here&gt;.") || strings.Contains(body, testKey) {
		t.Fatal(status, body)
	}
	if e := <-done; e.Key.value != testKey || !e.OwnAccount {
		t.Fatal("wrong entry")
	}
	// The page accepts exactly one submission.
	for _, again := range []attempt{good, {method: "GET", url: f.URL()}} {
		if status, _, body := send(t, again); status != http.StatusGone || strings.Contains(body, "<form") {
			t.Fatal(status, body)
		}
	}
	f.Close()
	if _, err := http.Get(f.URL()); err == nil {
		t.Fatal("the server is still open")
	}
}

func TestFormAcceptsOneOfManySubmissions(t *testing.T) {
	t.Parallel()
	f := openForm(t, Page{Confirmed: true}, 0)
	a := submission(t, f, url.Values{"key": {testKey}})
	go func() {
		e, err := f.Wait(t.Context())
		if err == nil {
			time.Sleep(20 * time.Millisecond)
			e.Reply(true, "ok")
		}
	}()
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 8 {
		wg.Go(func() {
			status, _, _ := send(t, a)
			mu.Lock()
			defer mu.Unlock()
			codes[status]++
		})
	}
	wg.Wait()
	if codes[200] != 1 || codes[410] != 7 {
		t.Fatal(codes)
	}
}

func TestFormEnds(t *testing.T) {
	t.Parallel()
	f := openForm(t, Page{Confirmed: true}, 30*time.Millisecond)
	if _, err := f.Wait(t.Context()); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	if status, _, _ := send(t, attempt{method: "GET", url: f.URL()}); status != http.StatusGone {
		t.Fatal("served an expired form", status)
	}

	// Expire a second form after the GET so the request does not have to
	// finish within the short timer interval under parallel load.
	f = openForm(t, Page{Confirmed: true}, 0)
	a := submission(t, f, url.Values{"key": {testKey}})
	f.fail(ErrExpired)
	if _, err := f.Wait(t.Context()); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	if status, _, _ := send(t, a); status != http.StatusGone {
		t.Fatal("accepted a late submission", status)
	}
	f = openForm(t, Page{Confirmed: true}, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f = openForm(t, Page{Confirmed: true}, 0)
	f.Close()
	if _, err := f.Wait(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

// A cancellation during the exchange must not lose the key that OpenRouter
// creates.
func TestFormKeepsAnAcceptedSubmission(t *testing.T) {
	t.Parallel()
	a, _ := NewAuthorization(KeyOptions{})
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"key":"`+testKey+`"}`)
	}))
	t.Cleanup(srv.Close)
	a.keys, a.client = srv.URL, srv.Client()
	f := openForm(t, Page{Authorization: a, Confirmed: true}, 0)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		send(t, attempt{method: "GET", url: f.callback() + "?code=good&state=" + f.state})
	}()
	<-started
	cancel()
	time.AfterFunc(20*time.Millisecond, func() { close(release) })
	e, err := f.Wait(ctx)
	if err != nil || e.Key.value != testKey {
		t.Fatal("lost the key", err)
	}
	e.Reply(true, "Saved.")
	<-done
}

func TestSecretNeverPrints(t *testing.T) {
	t.Parallel()
	key, err := NewSecret(" " + testKey + "\n")
	if err != nil || key.value != testKey {
		t.Fatal(err)
	}
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "key", key, "account", Account{Key: key})
	raw, _ := json.Marshal(map[string]any{"a": key, "b": Account{Key: key}, "c": Entry{Key: key}.Key})
	for _, text := range []string{fmt.Sprint(key), fmt.Sprintf("%v %+v %#v %s %q", key, key, key, key, key), fmt.Sprintf("%+v", Account{Key: key}), fmt.Sprintf("%#v", &Account{Key: key}), log.String(), string(raw)} {
		if strings.Contains(text, "secret") {
			t.Error(text)
		}
	}
	for _, bad := range []string{"", " ", "a b", "a\nb", "a\x00b", "\xff", strings.Repeat("x", maxKey+1)} {
		if _, err := NewSecret(bad); err == nil {
			t.Errorf("accepted %q: %v", bad, err)
		}
	}
}

func TestNewSecretRejectsGatewayCredentials(t *testing.T) {
	t.Parallel()
	const want = "this is a Delino Gateway credential, not a provider key"
	for _, prefix := range []string{"dgv_", "dge_", "dgs_", "dgsa_", "dgh_", "dgi_", "dgr_"} {
		t.Run(prefix, func(t *testing.T) {
			key, err := NewSecret(" " + prefix + "dummy\n")
			if err == nil || err.Error() != want || !key.Empty() {
				t.Fatal("expected an empty key and the fixed credential error")
			}
		})
	}
	if key, err := NewSecret("sk-example"); err != nil || key.value != "sk-example" {
		t.Fatal("expected the provider key to be accepted")
	}
}

// openRouter imitates the documented endpoints.
func openRouter(t *testing.T, a *Authorization, code string) *int {
	t.Helper()
	calls := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in map[string]string
		if json.NewDecoder(r.Body).Decode(&in) != nil || r.Method != "POST" || in["code_challenge_method"] != "S256" || in["code"] != code {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"`+in["code_verifier"]+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"key":"`+testKey+`"}`)
	}))
	t.Cleanup(srv.Close)
	a.keys, a.client = srv.URL, srv.Client()
	return &calls
}

func TestOpenRouterSignIn(t *testing.T) {
	t.Parallel()
	a, err := NewAuthorization(KeyOptions{Label: "delino-gateway or", LimitUSD: "12.50", Expiration: Expires30Days})
	if err != nil {
		t.Fatal(err)
	}
	calls := openRouter(t, a, "good-code")
	f := openForm(t, Page{Authorization: a}, 0)
	page, _ := url.Parse(f.URL())
	callback := "http://localhost:" + page.Port() + page.Path + "/callback"
	// The person has to confirm the statement before the provider can answer.
	if status, _, _ := send(t, attempt{method: "GET", url: callback + "?code=good-code&state=" + f.state}); status != http.StatusGone || *calls != 0 {
		t.Fatal("accepted a callback without a confirmation", status)
	}
	if status, _, _ := send(t, submission(t, f, url.Values{})); status != 422 {
		t.Fatal(status)
	}
	status, header, _ := send(t, submission(t, f, url.Values{"own": {"yes"}}))
	target, _ := url.Parse(header.Get("Location"))
	q := target.Query()
	challenge := sha256.Sum256([]byte(a.verifier))
	if status != http.StatusSeeOther || target.Host != "openrouter.ai" || target.Path != "/auth" || q.Get("callback_url") != callback ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(challenge[:]) ||
		q.Get("key_label") != "delino-gateway or" || q.Get("limit") != "12.50" || q.Get("expiration") != "30-days" || strings.Contains(target.String(), a.verifier) {
		t.Fatal(status, target)
	}
	for _, query := range []string{"?code=good-code", "?code=good-code&state=wrong"} {
		if status, _, _ := send(t, attempt{method: "GET", url: callback + query}); status != http.StatusForbidden || *calls != 0 {
			t.Fatal("accepted a wrong state", status)
		}
	}
	if status, _, _ := send(t, attempt{method: "GET", url: strings.Replace(callback, "localhost", "127.0.0.1", 1) + "?code=good-code&state=" + q.Get("state")}); status != 404 {
		t.Fatal(status)
	}
	go func() {
		if e, err := f.Wait(t.Context()); err != nil || e.Key.value != testKey || !e.OwnAccount {
			t.Error(err)
		} else {
			e.Reply(true, "Saved.")
		}
	}()
	good := attempt{method: "GET", url: callback + "?code=good-code&state=" + q.Get("state")}
	if status, _, body := send(t, good); status != 200 || !strings.Contains(body, "Saved.") || strings.Contains(body, testKey) || *calls != 1 {
		t.Fatal(status, body)
	}
	if status, _, _ := send(t, good); status != http.StatusGone || *calls != 1 {
		t.Fatal("replayed the code", status)
	}
}

// OpenRouter can create a key although this process does not receive it.
func TestOpenRouterLosesTheKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter)
		lost   bool
	}{
		{"no answer", func(http.ResponseWriter) { panic(http.ErrAbortHandler) }, true},
		{"server error", func(w http.ResponseWriter) { w.WriteHeader(502) }, true},
		{"truncated", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"key":"sk`) }, true},
		{"no key", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{}`) }, true},
		{"refused", func(w http.ResponseWriter) { w.WriteHeader(400) }, false},
	} {
		a, _ := NewAuthorization(KeyOptions{})
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { tc.answer(w) }))
		a.keys, a.client = srv.URL, srv.Client()
		f := openForm(t, Page{Authorization: a, Confirmed: true}, 0)
		_, _, body := send(t, attempt{method: "GET", url: f.callback() + "?code=good&state=" + f.state})
		_, err := f.Wait(t.Context())
		if err == nil || strings.Contains(err.Error(), openRouterSettings) != tc.lost || strings.Contains(body, "No key was created") == tc.lost || strings.Contains(body, openRouterSettings) != tc.lost {
			t.Errorf("%s: %v %s", tc.name, err, body)
		}
		srv.Close()
		if _, err := a.Exchange(t.Context(), "good"); err == nil || !strings.Contains(err.Error(), "created no key") {
			t.Errorf("%s: no connection: %v", tc.name, err)
		}
	}
}

func TestOpenRouterRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ query, want string }{{"", ErrDenied.Error()}, {"code=bad", "refused the code"}, {"code=a%20b", "not an OpenRouter"}} {
		a, _ := NewAuthorization(KeyOptions{})
		openRouter(t, a, "good")
		f := openForm(t, Page{Authorization: a, Confirmed: true}, 0)
		auth, _ := url.Parse(f.URL())
		if auth.Host != "openrouter.ai" {
			t.Fatal(auth)
		}
		status, _, body := send(t, attempt{method: "GET", url: f.callback() + "?" + tc.query + "&state=" + f.state})
		_, err := f.Wait(t.Context())
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error()+body, a.verifier) || status == http.StatusForbidden {
			t.Error(status, err, body)
		}
	}
	// Without a callback the page of OpenRouter shows the code.
	a, _ := NewAuthorization(KeyOptions{})
	openRouter(t, a, "good")
	if u := a.URL("", ""); strings.Contains(u, "callback_url") || strings.Contains(u, "state") {
		t.Fatal(u)
	}
	if key, err := a.Exchange(t.Context(), "good"); err != nil || key.value != testKey {
		t.Fatal(err)
	}
	for _, o := range []KeyOptions{{LimitUSD: "0"}, {LimitUSD: "-1"}, {LimitUSD: "1.234"}, {LimitUSD: "1000000"}, {LimitUSD: "NaN"}, {Expiration: "2-days"}} {
		if _, err := NewAuthorization(o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
}
