// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"errors"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	loopback = "127.0.0.1"
	// FormTimeout leaves time to create a key at the vendor.
	FormTimeout = 10 * time.Minute
	// replyTimeout bounds how long the browser waits for the gateway.
	replyTimeout = 90 * time.Second
)

var (
	// ErrExpired means that the person did not finish in time.
	ErrExpired = errors.New("nobody completed the page in time, so it closed. Run the command again")
	// ErrDenied means that the person refused the request at the provider.
	ErrDenied = errors.New("the request was not approved at the provider")
	// ErrClosed means that this process ended the page.
	ErrClosed = errors.New("the page was closed")
)

// Page describes the account to the person who enters the key. The template
// escapes every value.
type Page struct {
	Service, Account, Pool, Server string
	KeyURL, PolicyURL, GuideURL    string
	// Replace is true for a new key of an existing account.
	Replace bool
	// Confirmed is true when the person already stated that the account is their
	// own. Otherwise the page asks for it.
	Confirmed bool
	// Authorization makes the page continue to OpenRouter instead of asking for
	// a key.
	Authorization *Authorization
}

// Entry is what the person entered.
type Entry struct {
	Key Secret
	// OwnAccount is true when the person confirmed the statement on the page.
	OwnAccount bool
	reply      chan answer
}

type answer struct {
	ok   bool
	text string
}

// Reply shows the outcome in the browser. Only the first call has an effect.
func (e Entry) Reply(ok bool, text string) {
	select {
	case e.reply <- answer{ok, text}:
	default:
	}
}

// Form serves one page on the loopback interface until one submission, the
// timeout or Close. It checks requests before showing or accepting the page:
//
//   - The port is random, and the path has 256 random bits.
//   - Host must be the exact address, so another domain name that resolves to
//     this computer (DNS rebinding) gets no answer.
//   - A submission needs the exact Origin and a token from the page.
//   - On Linux the client socket must belong to the current user or root.
type Form struct {
	page      Page
	listeners []net.Listener
	server    *http.Server
	port      string
	path      string
	csrf      string
	state     string
	entries   chan Entry
	failed    chan error
	stopped   chan struct{}
	allowPeer func(*http.Request) bool

	mu         sync.Mutex
	used       bool
	authorized bool // The person confirmed and went to the provider.
	once       sync.Once
}

// OpenForm starts the server. A zero timeout selects FormTimeout.
func OpenForm(page Page, timeout time.Duration) (*Form, error) {
	if timeout <= 0 {
		timeout = FormTimeout
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(loopback, "0"))
	if err != nil {
		return nil, errors.New("could not open a local page on " + loopback)
	}
	f := &Form{
		page: page, listeners: []net.Listener{listener}, path: "/" + randomText(32), csrf: randomText(32), state: randomText(32),
		entries: make(chan Entry, 1), failed: make(chan error, 1), stopped: make(chan struct{}),
		authorized: page.Confirmed, allowPeer: localFormPeerCheck(),
	}
	f.port = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if page.Authorization != nil {
		// OpenRouter documents only the name localhost, which a browser can
		// resolve to either loopback address.
		if six, err := net.Listen("tcp6", net.JoinHostPort("::1", f.port)); err == nil {
			f.listeners = append(f.listeners, six)
		}
	}
	f.server = &http.Server{
		Handler: f, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 32 << 10,
		// A server log could contain the path of the page.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	for _, l := range f.listeners {
		go func() { _ = f.server.Serve(l) }()
	}
	timer := time.AfterFunc(timeout, func() { f.fail(ErrExpired) })
	go func() { <-f.stopped; timer.Stop() }()
	return f, nil
}

// URL is the address to open to continue the connection.
func (f *Form) URL() string {
	if a := f.page.Authorization; a != nil && f.page.Confirmed {
		return a.URL(f.callback(), f.state)
	}
	return "http://" + net.JoinHostPort(loopback, f.port) + f.path
}

func (f *Form) callback() string { return "http://localhost:" + f.port + f.path + "/callback" }

// Wait returns the submission. Call Reply on the result, and then Close. The
// end of ctx closes the page, but a submission that the page already accepted
// still arrives. OpenRouter can have created its key.
func (f *Form) Wait(ctx context.Context) (Entry, error) {
	select {
	case e := <-f.entries:
		return e, nil
	case err := <-f.failed:
		return Entry{}, err
	case <-ctx.Done():
		f.fail(ctx.Err())
	}
	select {
	case e := <-f.entries:
		return e, nil
	case err := <-f.failed:
		return Entry{}, err
	}
}

// fail ends the page unless a submission already claimed it.
func (f *Form) fail(err error) {
	if f.claim() {
		f.failed <- err
	}
}

// Close stops the server. It lets a running answer reach the browser.
func (f *Form) Close() {
	f.once.Do(func() {
		close(f.stopped)
		f.fail(ErrClosed)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if f.server.Shutdown(ctx) != nil {
			_ = f.server.Close()
		}
	})
}

// claim reserves the only submission.
func (f *Form) claim() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.used {
		return false
	}
	f.used = true
	return true
}

func (f *Form) done() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.used
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

//go:embed form.html
var formSource string

var formTemplate = template.Must(template.New("form").Parse(formSource))

type formView struct {
	Page
	OAuth              bool
	CSRF, Nonce, Error string
	Own                bool // The person confirmed the statement before the error.
	// Title and Text replace the form with the outcome.
	Title, Text string
	OK          bool
}

func (f *Form) render(w http.ResponseWriter, status int, view formView) {
	view.Page, view.OAuth, view.CSRF, view.Nonce = f.page, f.page.Authorization != nil, f.csrf, randomText(16)
	action := "'self'"
	if view.OAuth {
		// The submission redirects to the provider.
		action += " https://openrouter.ai"
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+view.Nonce+"'; form-action "+action+"; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = formTemplate.Execute(w, view)
}

func (f *Form) outcome(w http.ResponseWriter, status int, ok bool, title, text string) {
	f.render(w, status, formView{Title: title, Text: text, OK: ok})
}

func (f *Form) closed(w http.ResponseWriter) {
	f.outcome(w, http.StatusGone, false, "This page is closed", "It accepts one submission. Start again from the command if you need another one.")
}

func (f *Form) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	// no-referrer would make the browser send "Origin: null" with the form.
	h.Set("Referrer-Policy", "same-origin")
	callback := f.page.Authorization != nil && r.URL.Path == f.path+"/callback"
	host := net.JoinHostPort(loopback, f.port)
	if callback {
		host = "localhost:" + f.port
	}
	if r.Host != host || !callback && !same(r.URL.Path, f.path) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !f.allowPeer(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case callback && r.Method == http.MethodGet:
		f.finishAuthorization(w, r)
	case callback || r.Method != http.MethodGet && r.Method != http.MethodPost:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case r.Method == http.MethodGet && f.done():
		f.closed(w)
	case r.Method == http.MethodGet:
		f.render(w, http.StatusOK, formView{})
	default:
		f.submit(w, r, "http://"+host)
	}
}

func (f *Form) submit(w http.ResponseWriter, r *http.Request, origin string) {
	site := r.Header.Get("Sec-Fetch-Site")
	kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != origin || site != "" && site != "same-origin" || strings.TrimSpace(kind) != "application/x-www-form-urlencoded" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// A key can need three bytes for each character in this encoding.
	r.Body = http.MaxBytesReader(w, r.Body, 3*maxKey+4096)
	if r.ParseForm() != nil || len(r.PostForm["token"]) != 1 || !same(r.PostForm.Get("token"), f.csrf) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if f.done() {
		f.closed(w)
		return
	}
	own := r.PostForm.Get("own") == "yes"
	if !own && !f.page.Confirmed {
		f.render(w, http.StatusUnprocessableEntity, formView{Error: "Confirm that this is your own account."})
		return
	}
	if a := f.page.Authorization; a != nil {
		f.mu.Lock()
		f.authorized = true
		f.mu.Unlock()
		http.Redirect(w, r, a.URL(f.callback(), f.state), http.StatusSeeOther)
		return
	}
	key, err := NewSecret(r.PostForm.Get("key"))
	if err != nil {
		f.render(w, http.StatusUnprocessableEntity, formView{Error: sentence(err), Own: own})
		return
	}
	if !f.claim() {
		f.closed(w)
		return
	}
	f.deliver(w, r, Entry{Key: key, OwnAccount: own})
}

func sentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

// deliver hands over the entry of a claimed page and shows the outcome of the
// connection.
func (f *Form) deliver(w http.ResponseWriter, r *http.Request, e Entry) {
	e.reply = make(chan answer, 1)
	f.entries <- e
	select {
	case a := <-e.reply:
		title := "The account is connected"
		if !a.ok {
			title = "The account needs attention"
		}
		f.outcome(w, http.StatusOK, a.ok, title, a.text)
	case <-time.After(replyTimeout):
		f.outcome(w, http.StatusOK, false, "The key was received", "The gateway has not answered yet. Check the result in the command.")
	case <-r.Context().Done():
	}
}

// finishAuthorization handles the return from OpenRouter. OpenRouter does not
// return the state when the person refuses, and the path is not guessable, so
// a call without a code ends the flow.
func (f *Form) finishAuthorization(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	f.mu.Lock()
	ready := f.authorized && !f.used
	f.mu.Unlock()
	switch {
	case !ready:
		f.closed(w)
		return
	case query.Get("code") == "":
		f.outcome(w, http.StatusOK, false, "Not approved", "OpenRouter created no key. You can close this page.")
		f.fail(ErrDenied)
		return
	case !same(query.Get("state"), f.state):
		f.outcome(w, http.StatusForbidden, false, "This request is not valid", "It does not belong to the request that this computer started.")
		return
	case !f.claim():
		f.closed(w)
		return
	}
	// The code is single-use. A browser that leaves must not lose the key.
	key, err := f.page.Authorization.Exchange(context.WithoutCancel(r.Context()), query.Get("code"))
	if err != nil {
		title := "No key was created"
		if errors.Is(err, errKeyLost) {
			title = "The key is lost"
		}
		f.outcome(w, http.StatusBadGateway, false, title, sentence(err))
		f.failed <- err
		return
	}
	f.deliver(w, r, Entry{Key: key, OwnAccount: !f.page.Confirmed})
}
