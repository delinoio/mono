// SPDX-License-Identifier: Apache-2.0

package hybrid

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/proto"
)

const requestTimeout = 10 * time.Second
const signatureHeader = "X-Delino-Gateway-Signature"

// Config is supplied by the local installation, never by a remote revision.
type Config struct {
	Endpoint, InstallationID, WebhookURL string
	Token                                string `json:"-"`
	SigningKey                           []byte `json:"-"`
	Validity                             time.Duration
	MaxAttempts                          int
}

type Client struct {
	cfg  Config
	http *http.Client
	peer gatewayv1connect.HybridServiceClient
	now  func() time.Time
}

func validEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || (u.Scheme == "http" && err == nil && ip.IsLoopback())
}

func New(cfg Config) (*Client, error) {
	if !validEndpoint(cfg.Endpoint) || (cfg.WebhookURL != "" && !validEndpoint(cfg.WebhookURL)) ||
		strings.TrimSpace(cfg.InstallationID) == "" || strings.TrimSpace(cfg.Token) == "" ||
		strings.ContainsAny(cfg.Token, "\r\n") || len(cfg.SigningKey) < 32 ||
		cfg.MaxAttempts < 1 || cfg.MaxAttempts > 32 || cfg.Validity < time.Second {
		return nil, ErrConfig
	}
	// Never forward installation credentials or signed events to redirect targets.
	hc := &http.Client{Timeout: requestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cfg.SigningKey = bytes.Clone(cfg.SigningKey)
	return &Client{
		cfg:  cfg,
		http: hc,
		peer: gatewayv1connect.NewHybridServiceClient(hc, cfg.Endpoint, connect.WithReadMaxBytes(4<<20)),
		now:  time.Now,
	}, nil
}

// Allowed checks the local installation binding as well as the current lease.
// It protects against a database restored under a different installation ID.
func (c *Client) Allowed(s *State, now time.Time) bool {
	return s.InstallationID == c.cfg.InstallationID && s.Allowed(now) && now.Before(s.LastSync.Add(c.cfg.Validity))
}

func (c *Client) Fetch(ctx context.Context) (Revision, error) {
	req := connect.NewRequest(&v1.HybridFetchRequest{InstallationId: c.cfg.InstallationID})
	req.Header().Set("Authorization", "Bearer "+c.cfg.Token)
	res, err := c.peer.Fetch(ctx, req)
	if err != nil {
		slog.WarnContext(ctx, "hybrid policy rejected", "installation_id", c.cfg.InstallationID, "reason", connect.CodeOf(err).String())
		return Revision{}, ErrSync
	}
	msg := res.Msg
	now := c.now().UTC()
	rev := Revision{
		InstallationID: msg.InstallationId, Version: msg.Version, Configuration: msg.Configuration,
		Expires: time.Unix(msg.ExpiresUnix, 0).UTC(),
	}
	if reason := rev.rejection(c.cfg.InstallationID, now); reason != "" {
		slog.WarnContext(ctx, "hybrid policy rejected", "installation_id", c.cfg.InstallationID, "reason", reason)
		return Revision{}, ErrRevision
	}
	if limit := now.Add(c.cfg.Validity); rev.Expires.After(limit) {
		rev.Expires = limit
	}
	return rev, nil
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func (d Delivery) event(installation string) *v1.HybridEvent {
	event := &v1.HybridEvent{InstallationId: installation, EventId: d.ID}
	if r := d.Status; r != nil {
		event.Data = &v1.HybridEvent_Status{Status: &v1.HybridStatus{
			Version: r.Version, LastSyncUnix: unix(r.LastSync), ExpiresUnix: unix(r.Expires),
			Serving: r.Serving, SyncFailed: r.SyncFailed, Held: r.Held,
		}}
	} else {
		event.Data = &v1.HybridEvent_Usage{Usage: &v1.HybridUsage{
			HourUnix: d.Hour, Requests: d.Totals.Requests, InputTokens: d.Totals.Input,
			OutputTokens: d.Totals.Output, MicroUsd: d.Totals.MicroUSD,
		}}
	}
	return event
}

func (c *Client) deliver(ctx context.Context, d Delivery) bool {
	fail := func(reason string, attrs ...slog.Attr) bool {
		fields := []slog.Attr{
			slog.String("installation_id", c.cfg.InstallationID), slog.String("event_id", d.ID),
			slog.Bool("webhook", d.Webhook), slog.String("reason", reason),
		}
		slog.LogAttrs(ctx, slog.LevelWarn, "hybrid delivery failed", append(fields, attrs...)...)
		return false
	}
	event := d.event(c.cfg.InstallationID)
	body, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
	if err != nil {
		return fail("event_encoding")
	}
	mac := hmac.New(sha256.New, c.cfg.SigningKey)
	mac.Write(body)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if d.Webhook {
		if d.Status == nil || c.cfg.WebhookURL == "" {
			return fail("webhook_configuration")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.WebhookURL, bytes.NewReader(body))
		if err != nil {
			return fail("webhook_request")
		}
		req.Header.Set("Content-Type", "application/proto")
		req.Header.Set(signatureHeader, signature)
		res, err := c.http.Do(req)
		if err != nil {
			return fail("webhook_transport")
		}
		res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return fail("http_status", slog.String("status_class", strconv.Itoa(res.StatusCode/100)+"xx"))
		}
		return true
	}
	req := connect.NewRequest(event)
	req.Header().Set("Authorization", "Bearer "+c.cfg.Token)
	req.Header().Set(signatureHeader, signature)
	ack, err := c.peer.Deliver(ctx, req)
	if err != nil {
		return fail(connect.CodeOf(err).String())
	}
	if ack.Msg.EventId != d.ID || ack.Msg.InstallationId != c.cfg.InstallationID {
		return fail("receipt_mismatch")
	}
	return true
}

// Flush sends at most 32 due events. The update callback must acquire a
// database lock, run its argument once, and commit before returning. Delivery
// happens between transactions. A lost acknowledgement or a failed commit
// leaves a recoverable lease. The peer deduplicates on installation and ID.
func (c *Client) Flush(ctx context.Context, update func(func(*State) error) error) error {
	var result error
	for i := 0; i < 32; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var d Delivery
		var due bool
		if err := update(func(s *State) error {
			if s.InstallationID != "" && s.InstallationID != c.cfg.InstallationID {
				return ErrConfig
			}
			s.InstallationID = c.cfg.InstallationID
			now := c.now().UTC()
			if i == 0 {
				s.seal(now, c.cfg.WebhookURL != "")
			}
			d, due = s.claim(now, c.cfg.MaxAttempts)
			return nil
		}); err != nil {
			return err
		}
		if !due {
			break
		}
		ok := c.deliver(ctx, d)
		if !ok {
			result = ErrDelivery
		}
		if err := update(func(s *State) error {
			if s.InstallationID != c.cfg.InstallationID {
				return ErrConfig
			}
			s.finish(d, ok, c.now().UTC(), c.cfg.MaxAttempts)
			return nil
		}); err != nil {
			return err
		}
	}
	return result
}
