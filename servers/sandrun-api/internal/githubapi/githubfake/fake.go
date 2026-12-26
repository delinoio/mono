// SPDX-License-Identifier: FSL-1.1-ALv2

// Package githubfake is an in-memory fake of the GitHub REST API and of the
// app webhook sender for sandrun-api tests. It serves, on an httptest server,
// the endpoints that package githubapi calls: installation state and tokens
// (it verifies the RS256 app JWT), the organization runner endpoints, the OAuth
// code exchange, GET /user/installations, the runner listing with a user
// access token and the app webhook deliveries with redelivery. Send and SendLost deliver signed webhooks to a target URL
// and record the deliveries like GitHub, so tests can lose a delivery and
// let the redelivery job repeat it.
package githubfake

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// Fake is the fake GitHub.
type Fake struct {
	Server *httptest.Server

	ClientID      string
	ClientSecret  string
	AppID         int64
	WebhookSecret string
	PrivateKey    *rsa.PrivateKey

	mu            sync.Mutex
	now           func() time.Time
	installations map[int64]*Installation
	tokens        map[string]installationToken
	codes         map[string]string
	userTokens    map[string]string // user token -> user
	runners       map[int64]*Runner
	nextRunner    int64
	deliveries    []*Delivery
	nextDelivery  int64
	calls         map[string]int
	// Target receives the webhook deliveries; TargetClient sends them.
	Target       string
	TargetClient *http.Client
	// FailDelete makes DeleteRunner answer this status (0: normal).
	FailDelete int
	// DeleteErrorHeaders supplies headers when FailDelete is set.
	DeleteErrorHeaders http.Header
	// DeleteErrorMessage supplies the JSON message when FailDelete is set.
	DeleteErrorMessage string
	// DeleteTruncateBody makes the FailDelete answer announce a longer body than
	// it sends, so the client cannot read the body to the end.
	DeleteTruncateBody bool
	// UnreturnedRunners adds to the total_count of every runner listing, so
	// the listing reports more runners than its pages hold.
	UnreturnedRunners int
	// FailJIT makes generate-jitconfig answer this status once.
	FailJIT int
	// FailInstallationToken makes token issuance answer this status (0: normal).
	FailInstallationToken int
	// FailInstallationLookup makes the installation lookup answer this status once.
	FailInstallationLookup int
	// JITGate, when set, runs before a generate-jitconfig call is served,
	// without the fake lock, so a test can hold a runner start there.
	JITGate func()
	// DeleteGate runs before the fake serves a runner deletion, without the fake lock.
	DeleteGate func(runnerID int64)
	// DeleteRequestGate runs after DeleteGate and before the fake serves a
	// runner deletion, without the fake lock. It receives the request context,
	// so a test can observe that the client abandoned the request. When the
	// context has ended after the gate returns, the fake drops the request like
	// a server whose client disconnected and does not delete the runner.
	DeleteRequestGate func(ctx context.Context, runnerID int64)
	// RunnerGroupsGate runs before the fake serves a runner group listing, without the fake lock.
	RunnerGroupsGate func()
	// InstallationLookupGate runs before the fake serves an installation lookup, without the fake lock.
	InstallationLookupGate func()
	// FailAdminCheck makes the runner listing with a user access token answer
	// this status (0: normal), with AdminCheckErrorHeaders and
	// AdminCheckErrorMessage.
	FailAdminCheck         int
	AdminCheckErrorHeaders http.Header
	AdminCheckErrorMessage string
}

// Installation is a fake installation.
type Installation struct {
	githubapi.Installation
	Suspended bool
	// SuspendedAt is when the installation moved from active to suspended. It
	// is set only while Suspended is true; SetSuspended maintains it.
	SuspendedAt time.Time
	// Users can see the installation in GET /user/installations. They also
	// have admin access to the organization, unless NonAdmins lists them.
	Users     []string
	NonAdmins []string
	Groups    []githubapi.RunnerGroup
	// UserInstallationsAppID overrides app_id in GET /user/installations.
	// An empty override omits the field.
	UserInstallationsAppID *json.RawMessage
}

type userInstallation struct {
	githubapi.Installation
	AppID json.RawMessage `json:"app_id,omitempty"`
}

type installationToken struct {
	installationID int64
	expiresAt      time.Time
}

// Runner is a registered fake runner.
type Runner struct {
	githubapi.Runner
	Org       string // Current organization login for fixture snapshots.
	Labels    []string
	JIT       string
	accountID int64
}

// Delivery is a recorded webhook delivery.
type Delivery struct {
	githubapi.Delivery
	body []byte
}

// New starts a fake. Close it with Server.Close (New registers nothing
// with a test).
func New(now func() time.Time) *Fake {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	if now == nil {
		now = time.Now
	}
	f := &Fake{
		ClientID: "Iv23fakeclient", ClientSecret: "fake-client-secret", AppID: 4242, WebhookSecret: "fake-webhook-secret-0123456789",
		PrivateKey: key, now: now, installations: map[int64]*Installation{}, tokens: map[string]installationToken{}, codes: map[string]string{},
		userTokens: map[string]string{}, runners: map[int64]*Runner{}, nextRunner: 100, nextDelivery: 9000, calls: map[string]int{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	return f
}

// Config returns the githubapi configuration of the fake.
func (f *Fake) Config() githubapi.Config {
	return githubapi.Config{AppID: f.AppID, ClientID: f.ClientID, ClientSecret: f.ClientSecret, PrivateKey: f.PrivateKey, Slug: "sandrun-test",
		APIOrigin: f.Server.URL, WebOrigin: f.Server.URL}
}

// AddInstallation adds an installation on an account.
func (f *Fake) AddInstallation(id int64, login, accountType string, users ...string) *Installation {
	f.mu.Lock()
	defer f.mu.Unlock()
	inst := &Installation{
		Installation: githubapi.Installation{ID: id, AppID: f.AppID, Account: githubapi.Account{ID: id * 10, Login: login, Type: accountType}, TargetType: accountType},
		Users:        users,
		Groups:       []githubapi.RunnerGroup{{ID: 1, Name: "Default", Visibility: "all", Default: true}, {ID: 7, Name: "sandrun", Visibility: "selected"}},
	}
	f.installations[id] = inst
	return inst
}

// RemoveInstallation removes an installation from GitHub.
func (f *Fake) RemoveInstallation(id int64) {
	f.Update(func() { delete(f.installations, id) })
}

// Update runs fn with the fake lock held.
func (f *Fake) Update(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// SetSuspended suspends or unsuspends an installation. A move from active to
// suspended stores the fake clock time as the suspension time. A repeated
// suspension keeps the stored time, as the installation stays suspended, and an
// unsuspension clears it, so a later suspension gets a fresh time. Both
// installation endpoints report the stored time as suspended_at.
func (f *Fake) SetSuspended(id int64, v bool) {
	f.Update(func() {
		inst := f.installations[id]
		switch {
		case v && !inst.Suspended:
			inst.SuspendedAt = f.now().UTC()
		case !v:
			inst.SuspendedAt = time.Time{}
		}
		inst.Suspended = v
	})
}

// SetAccountLogin changes the login of an installation's account.
func (f *Fake) SetAccountLogin(id int64, login string) {
	f.Update(func() {
		account := &f.installations[id].Account
		account.Login = login
		for _, runner := range f.runners {
			if runner.accountID == account.ID {
				runner.Org = login
			}
		}
	})
}

// AddCode registers an OAuth code of user.
func (f *Fake) AddCode(code, user string) { f.Update(func() { f.codes[code] = user }) }

// Calls returns the number of calls of an operation (for example
// "generate_jitconfig").
func (f *Fake) Calls(op string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[op]
}

// Runners returns copies of the registered runners, by ID.
func (f *Fake) Runners() []Runner {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Runner
	for _, r := range f.runners {
		snapshot := *r
		snapshot.Labels = slices.Clone(r.Labels)
		out = append(out, snapshot)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RunnerByName returns a copy of a registered runner.
func (f *Fake) RunnerByName(name string) (Runner, bool) {
	for _, r := range f.Runners() {
		if r.Name == name {
			return r, true
		}
	}
	return Runner{}, false
}

// ForgetRunner removes a registration outside the REST API.
func (f *Fake) ForgetRunner(id int64) {
	f.Update(func() { delete(f.runners, id) })
}

// AddRunner registers a runner of an installation outside the REST API, as
// a generate-jitconfig call whose response the client lost would have.
func (f *Fake) AddRunner(installationID int64, name string, labels ...string) {
	f.Update(func() {
		inst := f.installations[installationID]
		f.nextRunner++
		f.runners[f.nextRunner] = &Runner{
			Runner:    githubapi.Runner{ID: f.nextRunner, Name: name, RunnerGroupID: 7, Status: "offline", Ephemeral: true},
			Org:       inst.Account.Login,
			Labels:    append([]string{"self-hosted"}, labels...),
			JIT:       "jit-" + randomHex(16),
			accountID: inst.Account.ID,
		}
	})
}

// SetBusy marks the runner with this name busy (it took a job), so a removal
// gets 422. Runner names are unique only within an organization, so SetBusy
// is for a name that one registration holds: it panics when several
// registrations share the name, because the target would be ambiguous. Use
// SetBusyByID for same-name runners of different organizations. A name that no
// registration holds changes nothing.
func (f *Fake) SetBusy(name string, busy bool) {
	f.Update(func() {
		var match []*Runner
		for _, r := range f.runners {
			if r.Name == name {
				match = append(match, r)
			}
		}
		if len(match) > 1 {
			panic(fmt.Sprintf("githubfake: SetBusy(%q) is ambiguous: %d registrations share the name; use SetBusyByID", name, len(match)))
		}
		for _, r := range match {
			r.Busy = busy
		}
	})
}

// SetBusyByID marks the runner with this registration ID busy, so a removal
// gets 422. It panics when no registration has the ID, so a test cannot pass
// by marking nothing.
func (f *Fake) SetBusyByID(id int64, busy bool) {
	f.Update(func() {
		r := f.runners[id]
		if r == nil {
			panic(fmt.Sprintf("githubfake: SetBusyByID(%d): no such runner", id))
		}
		r.Busy = busy
	})
}

// MarkFailed records the deliveries of a GUID as failed, as GitHub does
// when the receiver answered too late.
func (f *Fake) MarkFailed(guid string) {
	f.Update(func() {
		for _, d := range f.deliveries {
			if d.GUID == guid {
				d.StatusCode, d.Status = http.StatusGatewayTimeout, "timed out"
			}
		}
	})
}

// Deliveries returns copies of the recorded deliveries, newest first.
func (f *Fake) Deliveries() []githubapi.Delivery {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]githubapi.Delivery, 0, len(f.deliveries))
	for i := len(f.deliveries) - 1; i >= 0; i-- {
		out = append(out, f.deliveries[i].Delivery)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *Fake) verifyJWT(r *http.Request) bool {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		return false
	}
	var claims jwt.Claims
	if err := token.Claims(&f.PrivateKey.PublicKey, &claims); err != nil {
		return false
	}
	if claims.Issuer != f.ClientID || claims.Expiry == nil || claims.IssuedAt == nil {
		return false
	}
	now := f.now().Unix()
	expiry, issuedAt := int64(*claims.Expiry), int64(*claims.IssuedAt)
	// The time checks order the dates, so unsigned subtraction keeps their span exact.
	return expiry > now && issuedAt <= now && uint64(expiry)-uint64(issuedAt) <= 600
}

// suspendedAt projects installation state into the API response with f.mu held.
func (f *Fake) suspendedAt(inst *Installation) *string {
	if !inst.Suspended {
		return nil
	}
	stamp := inst.SuspendedAt.Format(time.RFC3339)
	return &stamp
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "orgs" && parts[2] == "actions" && parts[3] == "runners" && parts[4] == "generate-jitconfig" {
		f.mu.Lock()
		gate := f.JITGate
		f.mu.Unlock()
		if gate != nil {
			gate()
		}
	}
	if r.Method == http.MethodDelete && len(parts) == 5 && parts[0] == "orgs" && parts[2] == "actions" && parts[3] == "runners" {
		f.mu.Lock()
		gate := f.DeleteGate
		f.mu.Unlock()
		if gate != nil {
			id, _ := strconv.ParseInt(parts[4], 10, 64)
			gate(id)
		}
		f.mu.Lock()
		requestGate := f.DeleteRequestGate
		f.mu.Unlock()
		if requestGate != nil {
			id, _ := strconv.ParseInt(parts[4], 10, 64)
			requestGate(r.Context(), id)
			if r.Context().Err() != nil {
				return
			}
		}
	}
	if r.Method == http.MethodGet && len(parts) == 4 && parts[0] == "orgs" && parts[2] == "actions" && parts[3] == "runner-groups" {
		f.mu.Lock()
		gate := f.RunnerGroupsGate
		f.mu.Unlock()
		if gate != nil {
			gate()
		}
	}
	if r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "app" && parts[1] == "installations" {
		f.mu.Lock()
		gate := f.InstallationLookupGate
		f.mu.Unlock()
		if gate != nil {
			gate()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	count := func(op string) { f.calls[op]++ }
	switch {
	case r.Method == http.MethodGet && len(parts) == 3 && parts[0] == "app" && parts[1] == "installations":
		count("get_installation")
		if !f.verifyJWT(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "bad jwt"})
			return
		}
		if status := f.FailInstallationLookup; status != 0 {
			f.FailInstallationLookup = 0
			writeJSON(w, status, map[string]string{"message": "installation lookup failed"})
			return
		}
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		inst := f.installations[id]
		if inst == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "account": inst.Account, "suspended_at": f.suspendedAt(inst)})
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "app" && parts[1] == "installations" && parts[3] == "access_tokens":
		count("create_installation_token")
		if !f.verifyJWT(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "bad jwt"})
			return
		}
		if status := f.FailInstallationToken; status != 0 {
			writeJSON(w, status, map[string]string{"message": "token issuance failed"})
			return
		}
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		inst := f.installations[id]
		if inst == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		if inst.Suspended {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "This installation has been suspended"})
			return
		}
		token := "ghs_fake_" + randomHex(8)
		expiresAt := f.now().Add(time.Hour).UTC().Truncate(time.Second)
		f.tokens[token] = installationToken{installationID: id, expiresAt: expiresAt}
		writeJSON(w, http.StatusCreated, map[string]any{"token": token, "expires_at": expiresAt.Format(time.RFC3339)})
	case len(parts) >= 4 && parts[0] == "orgs" && parts[2] == "actions":
		f.serveOrg(w, r, parts[1], parts[3:])
	case r.Method == http.MethodPost && p == "/login/oauth/access_token":
		count("exchange_oauth_code")
		_ = r.ParseForm()
		user, ok := f.codes[r.PostForm.Get("code")]
		if !ok || r.PostForm.Get("client_id") != f.ClientID || r.PostForm.Get("client_secret") != f.ClientSecret || r.Header.Get("Accept") != "application/json" {
			writeJSON(w, http.StatusOK, map[string]string{"error": "bad_verification_code"})
			return
		}
		delete(f.codes, r.PostForm.Get("code"))
		token := "ghu_fake_" + randomHex(8)
		f.userTokens[token] = user
		writeJSON(w, http.StatusOK, map[string]any{"access_token": token, "token_type": "bearer", "scope": ""})
	case r.Method == http.MethodGet && p == "/user/installations":
		count("list_user_installations")
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		user, ok := f.userTokens[token]
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
			return
		}
		var list []userInstallation
		for _, inst := range f.installations {
			if slices.Contains(inst.Users, user) {
				entry := userInstallation{Installation: inst.Installation, AppID: strconv.AppendInt(nil, inst.AppID, 10)}
				if inst.UserInstallationsAppID != nil {
					entry.AppID = *inst.UserInstallationsAppID
				}
				entry.SuspendedAt = f.suspendedAt(inst)
				list = append(list, entry)
			}
		}
		slices.SortFunc(list, func(a, b userInstallation) int { return cmp.Compare(a.ID, b.ID) })
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(list), "installations": pageOf(r, list)})
	case r.Method == http.MethodGet && p == "/app/hook/deliveries":
		count("list_hook_deliveries")
		if !f.verifyJWT(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "bad jwt"})
			return
		}
		f.listDeliveries(w, r)
	case r.Method == http.MethodPost && len(parts) == 5 && parts[0] == "app" && parts[1] == "hook" && parts[2] == "deliveries" && parts[4] == "attempts":
		count("redeliver_hook_delivery")
		if !f.verifyJWT(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "bad jwt"})
			return
		}
		id, _ := strconv.ParseInt(parts[3], 10, 64)
		for _, d := range f.deliveries {
			if d.ID == id {
				writeJSON(w, http.StatusAccepted, map[string]any{})
				// Deliver after the answer, without the lock.
				go f.deliver(context.Background(), d.Event, d.GUID, d.body, true)
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func (f *Fake) installationOf(r *http.Request, org string) (*Installation, int) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	issued, ok := f.tokens[token]
	if !ok || !f.now().Before(issued.expiresAt) {
		return nil, http.StatusUnauthorized
	}
	inst := f.installations[issued.installationID]
	if inst == nil || inst.Suspended {
		return nil, http.StatusForbidden
	}
	if !strings.EqualFold(inst.Account.Login, org) {
		return nil, http.StatusNotFound
	}
	return inst, 0
}

func (f *Fake) serveOrg(w http.ResponseWriter, r *http.Request, org string, rest []string) {
	// Only the documented routes match, by method and exact segment count.
	// Anything else, such as another collection name or extra segments,
	// gets the standard unknown-route answer before the call is counted or
	// authenticated, and never touches the runner inventory.
	var op string
	switch {
	case r.Method == http.MethodGet && len(rest) == 1 && rest[0] == "runner-groups":
		op = "list_runner_groups"
	case r.Method == http.MethodPost && len(rest) == 2 && rest[0] == "runners" && rest[1] == "generate-jitconfig":
		op = "generate_jitconfig"
	case r.Method == http.MethodGet && len(rest) == 1 && rest[0] == "runners":
		op = "list_runners"
	case r.Method == http.MethodGet && len(rest) == 2 && rest[0] == "runners":
		op = "get_runner"
	case r.Method == http.MethodDelete && len(rest) == 2 && rest[0] == "runners":
		op = "delete_runner"
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if user, ok := f.userTokens[token]; ok && op == "list_runners" {
		f.calls["check_organization_admin"]++
		f.listRunnersAsUser(w, r, org, user)
		return
	}
	inst, status := f.installationOf(r, org)
	f.calls[op]++
	if inst == nil {
		writeJSON(w, status, map[string]string{"message": "denied"})
		return
	}
	switch op {
	case "list_runner_groups":
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(inst.Groups), "runner_groups": pageOf(r, inst.Groups)})
	case "generate_jitconfig":
		if f.FailJIT != 0 {
			s := f.FailJIT
			f.FailJIT = 0
			writeJSON(w, s, map[string]string{"message": "failed"})
			return
		}
		var body struct {
			Name          string   `json:"name"`
			RunnerGroupID int64    `json:"runner_group_id"`
			Labels        []string `json:"labels"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == "" || body.RunnerGroupID == 0 || len(body.Labels) == 0 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		// GitHub rejects a runner group that the organization does not have,
		// before it checks the runner name or creates any registration.
		if !slices.ContainsFunc(inst.Groups, func(g githubapi.RunnerGroup) bool { return g.ID == body.RunnerGroupID }) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"})
			return
		}
		for _, x := range f.runners {
			if x.accountID == inst.Account.ID && x.Name == body.Name {
				writeJSON(w, http.StatusConflict, map[string]string{"message": "Already exists"})
				return
			}
		}
		f.nextRunner++
		run := &Runner{
			Runner:    githubapi.Runner{ID: f.nextRunner, Name: body.Name, RunnerGroupID: body.RunnerGroupID, Status: "offline", Ephemeral: true},
			Org:       inst.Account.Login,
			Labels:    append([]string{"self-hosted"}, body.Labels...),
			JIT:       "jit-" + randomHex(16),
			accountID: inst.Account.ID,
		}
		f.runners[run.ID] = run
		writeJSON(w, http.StatusCreated, map[string]any{"runner": run.Runner, "encoded_jit_config": run.JIT})
	case "list_runners":
		name := r.URL.Query().Get("name")
		// Filter by organization and exact name first, then order by ID so the
		// pages are stable, and only then page. total_count is the filtered
		// count, not the size of the requested page.
		list := []githubapi.Runner{}
		for _, x := range f.runners {
			if x.accountID == inst.Account.ID && (name == "" || x.Name == name) {
				list = append(list, x.Runner)
			}
		}
		slices.SortFunc(list, func(a, b githubapi.Runner) int { return cmp.Compare(a.ID, b.ID) })
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(list) + f.UnreturnedRunners, "runners": pageOf(r, list)})
	case "get_runner":
		id, _ := strconv.ParseInt(rest[1], 10, 64)
		x := f.runners[id]
		if x == nil || x.accountID != inst.Account.ID {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, x.Runner)
	case "delete_runner":
		id, _ := strconv.ParseInt(rest[1], 10, 64)
		x := f.runners[id]
		switch {
		case f.FailDelete != 0:
			for name, values := range f.DeleteErrorHeaders {
				w.Header()[name] = values
			}
			if f.DeleteTruncateBody {
				w.Header().Set("Content-Length", "1024")
				w.WriteHeader(f.FailDelete)
				_, _ = w.Write([]byte(`{"message":"`))
				return
			}
			writeJSON(w, f.FailDelete, map[string]string{"message": cmp.Or(f.DeleteErrorMessage, "failed")})
		case x == nil || x.accountID != inst.Account.ID:
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		case x.Busy:
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed", "documentation_url": "x"})
		default:
			delete(f.runners, id)
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

// listRunnersAsUser answers the runner listing of a user access token with
// f.mu held. GitHub allows it only to a user with admin access to the
// organization.
func (f *Fake) listRunnersAsUser(w http.ResponseWriter, r *http.Request, org, user string) {
	if f.FailAdminCheck != 0 {
		for name, values := range f.AdminCheckErrorHeaders {
			w.Header()[name] = values
		}
		writeJSON(w, f.FailAdminCheck, map[string]string{"message": cmp.Or(f.AdminCheckErrorMessage, "failed")})
		return
	}
	for _, inst := range f.installations {
		if !strings.EqualFold(inst.Account.Login, org) {
			continue
		}
		if inst.Suspended || !slices.Contains(inst.Users, user) || slices.Contains(inst.NonAdmins, user) {
			writeJSON(w, http.StatusForbidden, map[string]string{"message": "Must have admin rights to the organization."})
			return
		}
		list := []githubapi.Runner{}
		for _, x := range f.runners {
			if x.accountID == inst.Account.ID {
				list = append(list, x.Runner)
			}
		}
		slices.SortFunc(list, func(a, b githubapi.Runner) int { return cmp.Compare(a.ID, b.ID) })
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(list), "runners": pageOf(r, list)})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}

func pageOf[T any](r *http.Request, items []T) []T {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	perPage, _ := strconv.Atoi(q.Get("per_page"))
	if perPage < 1 {
		perPage = 30
	}
	perPage = min(perPage, 100)

	// Bound the page before multiplying so a large page cannot overflow the offset.
	if len(items) == 0 || page-1 > (len(items)-1)/perPage {
		return []T{}
	}
	start := (page - 1) * perPage
	return items[start : start+min(perPage, len(items)-start)]
}

func (f *Fake) listDeliveries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per <= 0 {
		per = 30
	}
	cursor, _ := strconv.ParseInt(q.Get("cursor"), 10, 64)
	var list []githubapi.Delivery
	for i := len(f.deliveries) - 1; i >= 0; i-- {
		d := f.deliveries[i].Delivery
		if cursor != 0 && d.ID > cursor {
			continue
		}
		if q.Get("status") == "failure" && d.Succeeded() {
			continue
		}
		list = append(list, d)
	}
	if len(list) > per {
		next := list[per].ID
		list = list[:per]
		u := *r.URL
		q.Set("cursor", strconv.FormatInt(next, 10))
		u.RawQuery = q.Encode()
		w.Header().Set("Link", fmt.Sprintf(`<%s%s>; rel="next"`, f.Server.URL, u.RequestURI()))
	}
	writeJSON(w, http.StatusOK, list)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Send delivers a signed webhook event to Target and records it. It returns
// the HTTP status of the receiver (0 when it could not be reached).
func (f *Fake) Send(event string, payload any) (string, int) {
	return f.SendContext(context.Background(), event, payload)
}

// SendContext is Send with a context that controls the delivery request. When
// ctx ends before the receiver answers, the request is canceled, the call
// returns status 0 and the delivery is recorded as a 502 failure like any
// unreachable receiver. Use it where a test has a deadline, so that a receiver
// that never answers cannot outlive the test.
func (f *Fake) SendContext(ctx context.Context, event string, payload any) (string, int) {
	body, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	guid := randomHex(16)
	return guid, f.deliver(ctx, event, guid, body, false)
}

// SendRaw delivers a body with explicit headers (for signature tests)
// without recording it. Like GitHub's webhook delivery, it does not follow
// redirects: the first response of the target is the delivery result, so a
// 302 is reported as 302 and the redirect destination receives no request.
func (f *Fake) SendRaw(headers map[string]string, body []byte) int {
	return f.SendRawContext(context.Background(), headers, body)
}

// SendRawContext is SendRaw with a context that controls the request. It
// returns 0 when the request fails, including when ctx ends first.
func (f *Fake) SendRawContext(ctx context.Context, headers map[string]string, body []byte) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.Target, bytes.NewReader(body))
	if err != nil {
		return 0
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	// Copy the supplied client so its Transport and Timeout stay in use
	// without changing the redirect policy of the caller's client.
	client := *f.TargetClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// Headers returns the delivery headers of a signed body.
func (f *Fake) Headers(event, guid string, body []byte) map[string]string {
	return map[string]string{
		"Content-Type": "application/json", "User-Agent": "GitHub-Hookshot/fake", "X-GitHub-Event": event, "X-GitHub-Delivery": guid,
		"X-Hub-Signature-256": githubapi.Sign([]byte(f.WebhookSecret), body), "X-GitHub-Hook-Installation-Target-Type": "integration",
		"X-GitHub-Hook-Installation-Target-ID": strconv.FormatInt(f.AppID, 10),
	}
}

// SendLost records a delivery that failed (the receiver was not reached)
// without sending it, like a delivery during an outage.
func (f *Fake) SendLost(event string, payload any) string {
	body, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	guid := randomHex(16)
	f.record(event, guid, body, 502, false)
	return guid
}

func (f *Fake) deliver(ctx context.Context, event, guid string, body []byte, redelivery bool) int {
	status := f.SendRawContext(ctx, f.Headers(event, guid, body), body)
	code := status
	if code == 0 {
		code = 502
	}
	f.record(event, guid, body, code, redelivery)
	return status
}

func (f *Fake) record(event, guid string, body []byte, code int, redelivery bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextDelivery++
	delivery := githubapi.Delivery{
		ID:          f.nextDelivery,
		GUID:        guid,
		DeliveredAt: f.now().UTC(),
		Redelivery:  redelivery,
		StatusCode:  code,
		Event:       event,
	}
	if delivery.Succeeded() {
		delivery.Status = "OK"
	} else {
		delivery.Status = http.StatusText(code)
	}
	f.deliveries = append(f.deliveries, &Delivery{Delivery: delivery, body: body})
}
