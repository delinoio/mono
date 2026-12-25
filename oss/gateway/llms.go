// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	_ "embed"
	"io"
	"net/http"
)

//go:embed llms.txt
var llmsText string

// LLMsText tells an AI agent how to use and operate this server. The text is the
// same for every installation and for Gateway Cloud, so it needs no sign-in and
// shows nothing about the installation.
func LLMsText(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, llmsText)
}
