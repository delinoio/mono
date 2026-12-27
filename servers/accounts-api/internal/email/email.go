// SPDX-License-Identifier: FSL-1.1-ALv2

// Package email sends the billing emails of accounts-api through Resend
// (docs/servers-accounts-api-foundation.md, Emails). Sender is the
// abstraction; Resend sends through the Resend API and Fake records messages
// for tests.
package email

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/resend/resend-go/v3"
)

// Kind is the kind of a billing email. Logs and metrics carry the kind, never
// the address or the body.
type Kind string

const (
	// KindInvitation is the invitation to a billing account.
	KindInvitation Kind = "invitation"
)

// Message is one email.
type Message struct {
	Kind Kind
	// To is the recipient address. Never log it at the info level.
	To      string
	Subject string
	// Text and HTML are the plain text and HTML bodies. Never log them.
	Text string
	HTML string
	// IdempotencyKey makes the provider send the message once even when the
	// call is repeated, for example `invitation/<invitation_id>`.
	IdempotencyKey string
	// BillingAccountID is the billing account of the message, for the logs.
	BillingAccountID string
}

// Sender sends one email. Send returns nil after provider acceptance and
// wraps ErrAcceptanceUnknown when the provider may have accepted the message.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// ResendConfig configures the Resend sender.
type ResendConfig struct {
	APIKey string
	// From is the sender address, such as `Delino <billing@delino.io>`.
	From string
	// BaseURL overrides the Resend API URL (tests); empty selects the
	// default.
	BaseURL string
	Client  *http.Client
	Logger  *slog.Logger
}

// Resend sends emails through the Resend API.
type Resend struct {
	client *resend.Client
	from   string
	logger *slog.Logger
}

// NewResend returns a Resend sender.
func NewResend(cfg ResendConfig) (*Resend, error) {
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	httpClient := *cfg.Client
	transport := httpClient.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	httpClient.Transport = resendTransport{transport}
	client := resend.NewCustomClient(&httpClient, cfg.APIKey)
	if cfg.BaseURL != "" {
		if err := setBaseURL(client, cfg.BaseURL); err != nil {
			return nil, err
		}
	}
	return &Resend{client: client, from: cfg.From, logger: cfg.Logger}, nil
}

// Send implements Sender.
func (r *Resend) Send(ctx context.Context, msg Message) error {
	start := time.Now()
	req := &resend.SendEmailRequest{
		From:    r.from,
		To:      []string{msg.To},
		Subject: msg.Subject,
		Text:    msg.Text,
		Html:    msg.HTML,
		Tags:    []resend.Tag{{Name: "kind", Value: string(msg.Kind)}},
	}
	var outcome resendResponse
	sendCtx := context.WithValue(ctx, resendResponseKey{}, &outcome)
	resp, err := r.client.Emails.SendWithOptions(sendCtx, req, &resend.SendEmailOptions{IdempotencyKey: msg.IdempotencyKey})
	if err != nil && outcome.payloadConflict {
		r.logger.InfoContext(ctx, "billing_email_idempotency_conflict",
			slog.String("kind", string(msg.Kind)),
			slog.String("billing_account_id", msg.BillingAccountID),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("outcome", resendPayloadConflictCode))
		return ErrIdempotencyPayloadConflict
	}
	if outcome.acknowledgementErr != nil {
		// The transport could not confirm the 2xx acknowledgement and gave
		// the SDK an empty body, so the SDK error says nothing more. A read
		// error keeps its network or canceled kind; an invalid body is a
		// provider failure.
		err = outcome.acknowledgementErr
	} else if err != nil && outcome.responseBodyErr != nil {
		// The SDK swallows a read error of a non-2xx body and reports only
		// the status text. Keep the read failure visible to errorKind; the
		// status alone still decides whether Resend rejected the request.
		err = errors.Join(err, outcome.responseBodyErr)
	}
	if err != nil || resp == nil || strings.TrimSpace(resp.Id) == "" {
		kind := "provider"
		if err != nil {
			kind = errorKind(ctx, err)
		}
		r.logger.WarnContext(ctx, "billing_email_failed",
			slog.String("kind", string(msg.Kind)),
			slog.String("billing_account_id", msg.BillingAccountID),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("error_kind", kind))
		cause := errSendFailed
		if !outcome.rejected() {
			cause = ErrAcceptanceUnknown
		}
		return fmt.Errorf("send %s email: %w", msg.Kind, cause)
	}
	r.logger.InfoContext(ctx, "billing_email_sent",
		slog.String("kind", string(msg.Kind)),
		slog.String("billing_account_id", msg.BillingAccountID),
		slog.String("resend_email_id", resp.Id),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()))
	return nil
}

// ErrIdempotencyPayloadConflict means Resend already used the key with a
// different payload. The current request did not send another email.
var ErrIdempotencyPayloadConflict = errors.New("email idempotency key used with a different payload")

// ErrAcceptanceUnknown means Resend may have accepted the message. The error
// contains no provider response data.
var ErrAcceptanceUnknown = errors.New("email acceptance could not be confirmed")

// errSendFailed is the sanitized error for explicit provider rejections.
var errSendFailed = errors.New("email delivery failed")

// errorKind classifies a Resend error for the log. The log never carries the
// provider message, because a validation message can quote the address.
//
// The canceled kind follows the caller's context, not the error type:
// http.Client.Do wraps every failure, including a context cancellation, in
// *url.Error, and an http.Client.Timeout expiry also satisfies
// errors.Is(err, context.DeadlineExceeded). Only a done send context means
// that the caller canceled the send; a client timeout with a live context is a
// network failure, including a timeout while reading the response body. A
// context that ends just after a genuine network failure is reported as
// canceled.
func errorKind(ctx context.Context, err error) string {
	var rateLimit *resend.RateLimitError
	var urlErr *url.Error
	var netErr net.Error
	switch {
	case errors.Is(err, errResponseBodyRead):
		// The SDK reports a 429 whose body could not be read as a
		// *resend.RateLimitError too, so this case comes before the rate
		// limit case: an interrupted body is a transport failure, not a
		// provider answer. The status still decides rejection elsewhere.
		if ctx.Err() != nil {
			return "canceled"
		}
		return "network"
	case errors.As(err, &rateLimit):
		// A received 429 with a complete body is a provider answer, even
		// when the context ended afterwards.
		return "rate_limited"
	case ctx.Err() != nil:
		return "canceled"
	case errors.As(err, &urlErr), errors.Is(err, errAcknowledgementRead):
		return "network"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		// The resend client returns a body read or decode error without
		// wrapping it in *url.Error. An http.Client.Timeout that expires while
		// the client reads the response body is such an error. The send
		// context is live here, so this is a network failure, not a
		// cancellation.
		return "network"
	default:
		// A rejected request or a provider failure; Resend returns its
		// message as plain error text.
		return "provider"
	}
}

// setBaseURL points the Resend client at another API URL (tests). The client
// resolves request paths against BaseURL, so the URL ends with a slash.
func setBaseURL(client *resend.Client, base string) error {
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	u, err := url.Parse(base)
	if err != nil {
		return fmt.Errorf("resend base url: %w", err)
	}
	client.BaseURL = u
	return nil
}

// Fake records messages instead of sending them.
type Fake struct {
	mu       sync.Mutex
	messages []Message
	err      error
	// errFor holds the per-recipient errors, keyed by the To address.
	errFor   map[string]error
	onSend   func(Message)
	sendHook func(context.Context, Message) error
}

// NewFake returns an empty fake sender.
func NewFake() *Fake { return &Fake{} }

// SetSendHook registers fn to run before Send records a message, outside the
// fake's lock. Returning a non-nil error fails Send without recording the
// message. Tests use it to pause or fail individual concurrent sends. nil
// removes it.
func (f *Fake) SetSendHook(fn func(context.Context, Message) error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendHook = fn
}

// Send implements Sender.
func (f *Fake) Send(ctx context.Context, msg Message) error {
	f.mu.Lock()
	hook := f.sendHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, msg); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if err := f.errFor[msg.To]; err != nil {
		return err
	}
	if f.onSend != nil {
		f.onSend(msg)
	}
	f.messages = append(f.messages, msg)
	return nil
}

// SetErr makes every Send fail with err without recording the message; nil
// restores normal delivery.
func (f *Fake) SetErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// SetErrFor makes every Send to the address to fail with err without
// recording the message, while other recipients still succeed; nil restores
// normal delivery for that address. SetErr takes precedence.
func (f *Fake) SetErrFor(to string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.errFor, to)
		return
	}
	if f.errFor == nil {
		f.errFor = map[string]error{}
	}
	f.errFor[to] = err
}

// SetOnSend registers fn to run for every message that is about to be
// delivered, before it is recorded, so a test can observe what the sender sees
// at the time of the call. fn runs while the fake holds its lock and must not
// call the fake. nil removes it.
func (f *Fake) SetOnSend(fn func(Message)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onSend = fn
}

// Messages returns a copy of the recorded messages in send order.
func (f *Fake) Messages() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Message(nil), f.messages...)
}
