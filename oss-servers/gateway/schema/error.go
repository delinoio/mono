// SPDX-License-Identifier: Apache-2.0

// Package schema describes management inputs. One walk over the Go type that a
// handler decodes supplies both the published JSON Schema and the location of
// an input problem, so neither can drift from the decoder.
package schema

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Error locates one input problem. Message and Hint are fixed text. Never put
// an input value in them, because any value can be a misplaced credential.
// Never state whether an object exists unless the caller may see it.
type Error struct {
	// Field is an RFC 6901 JSON Pointer into the action input. It is empty
	// when the problem concerns the whole input.
	Field, Message, Hint string
	cause                error
}

// Error keeps the text of the wrapped error, because callers already record it.
func (e *Error) Error() string { return e.cause.Error() }
func (e *Error) Unwrap() error { return e.cause }

// New wraps cause, so errors.Is and the status mapping keep working.
func New(cause error, field, message, hint string) error {
	return &Error{Field: field, Message: message, Hint: hint, cause: cause}
}

// At moves a problem of a nested value below path and replaces its cause.
func At(cause error, path string, err error) error {
	if err == nil {
		return nil
	}
	var e *Error
	if !errors.As(err, &e) {
		return New(cause, path, "This value is not valid.", "")
	}
	return New(cause, path+e.Field, e.Message, e.Hint)
}

// Path builds a JSON Pointer from field names, map keys and list indexes.
func Path(parts ...any) string {
	var b strings.Builder
	for _, part := range parts {
		name := fmt.Sprint(part)
		// A pointer is for diagnostics. Do not repeat text that cannot be a name.
		if len(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			name = "*"
		}
		b.WriteString("/" + strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// Closest returns the candidate that a misspelled name most likely means, or
// an empty string.
func Closest(name string, candidates []string) string {
	best, limit := "", max(2, len(name)/3)+1
	if name == "" || len(name) > 128 {
		return ""
	}
	name = strings.ToLower(name)
	for _, candidate := range candidates {
		lower := strings.ToLower(candidate)
		d := distance(name, lower)
		// Names such as ProviderName and provider_id extend the valid name.
		if len(lower) > 2 && (strings.HasPrefix(name, lower) || len(name) > 2 && strings.HasPrefix(lower, name)) {
			d = min(d, 2)
		}
		if d < limit {
			best, limit = candidate, d
		}
	}
	return best
}

func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			diagonal, row[j+1] = row[j+1], min(row[j+1]+1, row[j]+1, diagonal+cost)
		}
	}
	return row[len(b)]
}
