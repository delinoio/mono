// SPDX-License-Identifier: Apache-2.0

// Package push sends messages through Apple Push Notification service and
// Firebase Cloud Messaging.
package push

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// sendTimeout limits one attempt. Firebase asks for at least 10 seconds.
	sendTimeout = 15 * time.Second
	// maxResponse bounds how much of a response the senders read.
	maxResponse = 16 << 10
)

// Message is a notification or a background message.
type Message struct {
	// Collapse replaces an older message with the same value, so that a repeated
	// attempt shows one notification. It has at most 64 bytes.
	Collapse string
	// Title makes the message a visible notification. A message without a title
	// starts the app in the background.
	Title string
	// Thread groups the notifications of one connection.
	Thread string
	// Data has the values that the app reads.
	Data map[string]string
	// Expires is when the platform stops trying to deliver the message.
	Expires time.Time
}

// Sender sends messages to the devices of one platform.
type Sender interface {
	// Send makes one attempt. A failure is an *Error.
	Send(ctx context.Context, token string, m Message) error
}

// Class says what to do after a failed attempt.
type Class string

const (
	// ClassInvalidToken reports that the push token is no longer valid.
	ClassInvalidToken Class = "invalid_token"
	// ClassTemporary allows another attempt after a delay.
	ClassTemporary Class = "temporary"
	// ClassRejected means that another attempt would fail too.
	ClassRejected Class = "rejected"
)

// Error is a failed attempt. It contains no push token and no message text.
type Error struct {
	Class Class
	// Status is the HTTP status, or 0 without a response.
	Status int
	// Reason is the error code of the platform or a fixed text.
	Reason string
	// After is the shortest delay before another attempt.
	After time.Duration
}

func (e *Error) Error() string {
	return fmt.Sprintf("push failed: %s (status %d, %s)", e.Class, e.Status, e.Reason)
}

// transportError describes an attempt without a response. The error of the HTTP
// client contains the URL, and an APNs URL contains the push token.
func transportError(err error, after time.Duration) *Error {
	reason := "transport"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "timeout"
	}
	return &Error{Class: ClassTemporary, Reason: reason, After: after}
}

// code returns the error code of a platform, or a fixed text when it does not
// look like a code. The log contains the result.
func code(text string) string {
	if text == "" || len(text) > 64 || strings.ContainsFunc(text, func(r rune) bool {
		return r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		return "unknown"
	}
	return text
}

func readBody(res *http.Response) []byte {
	// An incomplete body only loses the error code.
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	return body
}
