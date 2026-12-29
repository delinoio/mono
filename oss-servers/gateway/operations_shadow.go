// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/native"
)

// Only an internal context value can mark a request as a mirror. Do not
// recognize client headers that claim to select a sample or a candidate.
type shadowKey struct{}
type shadowSample struct {
	workspace, key, child, source, target string
	bucket                                int
	mock, localOnly                       bool
}

func isShadow(ctx context.Context) bool {
	_, ok := ctx.Value(shadowKey{}).(shadowSample)
	return ok
}

// Recheck the original sample under current settings before each attempt.
// A queued mirror cannot switch to another alias or escape Mock isolation.
func shadowAllowed(ctx context.Context, cfg settings, a keys.Access, targetAlias string) bool {
	sample, ok := ctx.Value(shadowKey{}).(shadowSample)
	if !ok {
		return true
	}
	if sample.workspace != a.Workspace || sample.key != a.KeyID || sample.child != a.EphemeralID ||
		sample.target != cfg.ShadowAlias || targetAlias != sample.target || targetAlias == sample.source ||
		cfg.ShadowPercent <= sample.bucket || cfg.ShadowPercent > 100 {
		return false
	}
	original, target := cfg.Aliases[sample.source], cfg.Aliases[targetAlias]
	if (sample.localOnly || original.LocalOnly) && !target.LocalOnly {
		return false
	}
	for _, model := range []alias{original, target} {
		if len(model.Routes) == 0 {
			return false
		}
		for _, r := range model.Routes {
			p, found := cfg.Providers[r.Provider]
			// A pool contains only real accounts. The plan of the mirror checks
			// that they belong to the owner of the key.
			if _, pooled := cfg.Pools[r.Pool]; pooled {
				p, found = provider{}, true
			}
			if !found || p.Mock != sample.mock {
				return false
			}
		}
	}
	return true
}

// Keep eligibility narrow. Only stateless text conversations can cross to a
// second provider. Do not mirror file references, web search, tools or storage.
func shadowText(body []byte) bool {
	var in struct {
		Messages  []json.RawMessage
		Store     bool
		WebSearch json.RawMessage `json:"web_search_options"`
		Function  json.RawMessage `json:"function_call"`
	}
	if json.Unmarshal(body, &in) != nil || len(in.Messages) == 0 || in.Store || in.WebSearch != nil || in.Function != nil {
		return false
	}
	for _, raw := range in.Messages {
		var msg struct{ Role, Content, Name string }
		if decode(raw, &msg) != nil {
			return false
		}
		switch msg.Role {
		case "user", "system", "assistant", "developer":
		default:
			return false
		}
		if msg.Content == "" {
			return false
		}
	}
	return true
}

// A mirror has no downstream reader. Discard candidate bytes immediately,
// including streamed events, after the regular gateway policy checks.
type shadowSink struct {
	io.Writer
	header http.Header
}

func (w shadowSink) Header() http.Header { return w.header }
func (shadowSink) WriteHeader(int)       {}
func (shadowSink) Flush()                {}

func (g *gateway) shadow(r *http.Request, q native.Request, a keys.Access, cfg settings) {
	launchShadow(r, q, a, cfg, g.infer)
}

func launchShadow(r *http.Request, q native.Request, a keys.Access, cfg settings, infer http.HandlerFunc) {
	if cfg.ShadowPercent <= 0 || isShadow(r.Context()) || r.Context().Value(operationPeer{}) != nil ||
		r.Context().Err() != nil || q.Path != chatEndpoint || q.Method != http.MethodPost || q.Tools || q.Images {
		return
	}
	source := cmp.Or(q.Model, cfg.DefaultAlias)
	src := cfg.Aliases[source]
	if len(src.Routes) == 0 {
		return
	}
	draw, err := rand.Int(rand.Reader, big.NewInt(100))
	if err != nil {
		return
	}
	sample := shadowSample{workspace: a.Workspace, key: a.KeyID, child: a.EphemeralID, source: source, target: cfg.ShadowAlias, bucket: int(draw.Int64()),
		mock: cfg.Providers[src.Routes[0].Provider].Mock, localOnly: src.LocalOnly}
	parent := context.Background()
	drain, _ := r.Context().Value(requestDrainKey{}).(*requestDrain)
	if drain != nil {
		parent = drain.requests
	}
	ctx := context.WithValue(parent, shadowKey{}, sample)
	if !shadowAllowed(ctx, cfg, a, cfg.ShadowAlias) {
		return
	}
	token := native.Token(r)
	if token == "" {
		return
	}
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("Authorization", "Bearer "+token)
	for _, name := range []string{"Session", "Run", "Customer", "Priority", "Task", "Tags"} {
		field := "X-Delino-Gateway-" + name
		for _, v := range r.Header.Values(field) {
			header.Add(field, v)
		}
	}
	// The mirror carries no client headers, so keep the conversation of a client
	// identifier with the gateway header.
	if session := native.Session(r.Header, q); session != "" {
		header.Set("X-Delino-Gateway-Session", session)
	}
	addr := r.RemoteAddr
	q.Body = bytes.Clone(q.Body)
	// Detach only after authorization. The original response can now complete
	// independently, while the copy must obtain its own admission and deadline.
	run := func() {
		if !shadowText(q.Body) {
			return
		}
		mirror, err := q.Resolve(sample.target)
		if err != nil {
			return
		}
		timeout := time.Duration(cfg.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, chatEndpoint, bytes.NewReader(mirror.Body))
		req.Header = header
		req.RemoteAddr = addr
		infer(shadowSink{io.Discard, make(http.Header)}, req)
	}
	if drain != nil {
		// Register while the primary handler still holds its place in the drain.
		drain.active.Go(run)
		return
	}
	go run()
}

type experimentStats struct {
	Requests, Successes, Tokens, MicroUSD, Unsettled int64
	SuccessRate, MeanDurationMS                      float64
}

type periodInput struct{ From, To time.Time }

// Compare completed upstream calls in the retained trace window. Cache hits
// have no provider latency. Pending work and Mock requests never enter totals.
func (s *state) compareShadow(ws string, raw json.RawMessage) (any, error) {
	var in periodInput
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if !in.To.IsZero() && !in.From.Before(in.To) {
		return nil, invalid("/To", "The end must be after the start.", "")
	}
	var out struct{ Primary, Shadow experimentStats }
	for _, t := range s.Requests {
		if t.Workspace != ws || t.Hit || t.Mock || len(t.Attempts) == 0 || t.Status == "running" || t.Status == "queued" || t.At.Before(in.From) || !in.To.IsZero() && !t.At.Before(in.To) {
			continue
		}
		v := &out.Primary
		if t.Shadow {
			v = &out.Shadow
		}
		if t.MicroUSD > math.MaxInt64-v.MicroUSD || t.Tokens > math.MaxInt64-v.Tokens {
			return nil, errInvalid
		}
		v.Requests++
		v.Tokens += t.Tokens
		if t.Unsettled {
			v.Unsettled++
		} else {
			v.MicroUSD += t.MicroUSD
		}
		if t.Status == "completed" {
			v.Successes++
		}
		v.MeanDurationMS += (float64(t.DurationMS) - v.MeanDurationMS) / float64(v.Requests)
		v.SuccessRate = float64(v.Successes) / float64(v.Requests)
	}
	return out, nil
}
