// SPDX-License-Identifier: Apache-2.0

// Package redaction removes credentials from diagnostic text.
package redaction

import "strings"

// Mark replaces a credential in an error message.
const Mark = "[REDACTED]"

// ScrubSecret replaces every form of the credential in text: the value as the
// caller gave it, and the value without whitespace at both ends. Go's HTTP
// transport trims leading and trailing whitespace of a header value before it
// sends the request, so a server, a proxy or the transport can echo the
// trimmed credential in a diagnostic. The raw form is replaced first, so a
// message that holds the padded value does not keep its padding.
func ScrubSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	text = strings.ReplaceAll(text, secret, Mark)
	if trimmed := strings.TrimSpace(secret); trimmed != "" && trimmed != secret {
		text = strings.ReplaceAll(text, trimmed, Mark)
	}
	return text
}
