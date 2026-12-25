// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Cause is the documented meaning that a provider gives to a refusal in its
// structured error body. The body itself never leaves this package.
type Cause string

const (
	// CauseUnknown means that the body has no recognized evidence.
	CauseUnknown Cause = ""
	// CauseExhausted means that the balance, quota or subscription of the
	// credential does not cover any request.
	CauseExhausted Cause = "exhausted"
	// CauseModelDenied means that the plan of the credential does not cover the
	// requested model. The credential can still serve other models.
	CauseModelDenied Cause = "model_denied"
)

const (
	refusalBytes = 64 << 10
	// A provider that holds the error body open must not delay the fallback.
	refusalWait = 2 * time.Second
)

// Identifiers that providers document for a credential without balance, quota,
// subscription or entitlement. Match only the documented fields, never the
// message, which can repeat request content.
var (
	// OpenAI: https://developers.openai.com/api/docs/guides/error-codes
	// Anthropic: https://platform.claude.com/docs/en/api/errors
	// Moonshot AI: https://platform.kimi.ai/docs/api/errors
	// OpenCode Go: https://opencode.ai/docs/console/go/
	exhaustedTypes = []string{"insufficient_quota", "billing_error", "exceeded_current_quota_error", "EntitlementError"}
	exhaustedCodes = []string{
		"insufficient_quota", "credit_balance_exhausted", "organization_usage_limit_exceeded",
		"organization_spend_limit_exceeded", "project_spend_limit_exceeded", "api_key_spend_limit_exceeded",
		"enforced_spend_limit_reached",
	}
	// OpenRouter: https://openrouter.ai/docs/api/reference/errors-and-debugging
	exhaustedLimits = []string{"openrouter_guardrail_budget", "openrouter_workspace_budget", "openrouter_key_limit"}
	// Z.AI: https://docs.z.ai/api-reference/api-code. The provider documents
	// these business codes with HTTP 429 only.
	exhaustedNumbers = []string{"1113", "1308", "1309", "1310", "1313", "1314", "1315", "1316", "1317", "1318", "1319", "1320", "1321"}
)

const deniedModelNumber = "1311"

func refusalCause(status int, body []byte) Cause {
	var envelope struct {
		Error struct {
			Type, Code json.RawMessage
			Details    json.RawMessage
			Metadata   json.RawMessage
		}
	}
	if json.Unmarshal(body, &envelope) != nil {
		return CauseUnknown
	}
	e := envelope.Error
	// Providers send unrelated shapes in these fields. Read each one alone so
	// that one unexpected shape does not hide the evidence in another.
	var details struct {
		Code string `json:"error_code"`
	}
	_ = json.Unmarshal(e.Details, &details)
	var metadata struct {
		Type  string `json:"error_type"`
		Limit string `json:"limit_source"`
	}
	_ = json.Unmarshal(e.Metadata, &metadata)
	kind, code := scalar(e.Type), scalar(e.Code)
	switch {
	case slices.Contains(exhaustedTypes, kind), slices.Contains(exhaustedCodes, code), slices.Contains(exhaustedCodes, details.Code),
		slices.Contains(exhaustedLimits, metadata.Limit), metadata.Type == "payment_required",
		status == http.StatusTooManyRequests && slices.Contains(exhaustedNumbers, code):
		return CauseExhausted
	case status == http.StatusTooManyRequests && code == deniedModelNumber:
		return CauseModelDenied
	}
	return CauseUnknown
}

func scalar(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(bytes.TrimSpace(raw))
}

func readRefusal(body io.ReadCloser) []byte {
	if body == nil {
		return nil
	}
	timer := time.AfterFunc(refusalWait, func() { _ = body.Close() })
	defer timer.Stop()
	raw, err := io.ReadAll(io.LimitReader(body, refusalBytes+1))
	if err != nil || len(raw) > refusalBytes {
		return nil
	}
	return raw
}

// relayedHeaders keeps the response metadata that the gateway uses. Other
// provider headers can carry cookies or diagnostics.
func relayedHeaders(src http.Header) http.Header {
	out := make(http.Header)
	for k, v := range src {
		lower := strings.ToLower(k)
		if lower == "content-type" || lower == "content-range" || lower == "retry-after" || strings.HasPrefix(lower, "x-ratelimit-") || strings.HasPrefix(lower, "anthropic-ratelimit-") {
			out[http.CanonicalHeaderKey(k)] = v
		}
	}
	return out
}

// refuse classifies a complete provider answer outside the 2xx range. The
// provider did not run the request, so another attempt cannot repeat work.
// Read the body only for statuses that can carry credential evidence.
func refuse(resp *http.Response) Result {
	res := Result{Status: resp.StatusCode, Code: "upstream_failure", Header: relayedHeaders(resp.Header)}
	switch {
	case res.Status == http.StatusUnauthorized:
		res.OtherCredential = true
	case res.Status == http.StatusPaymentRequired:
		res.OtherCredential = true
		res.Cause = CauseExhausted
	case res.Status == http.StatusForbidden:
		res.OtherCredential = true
		res.Cause = refusalCause(res.Status, readRefusal(resp.Body))
	case res.Status == http.StatusTooManyRequests:
		res.Code = "rate_limit"
		res.Retryable = true
		res.Cause = refusalCause(res.Status, readRefusal(resp.Body))
		res.OtherCredential = res.Cause != CauseUnknown
	case res.Status >= 500 && res.Status < 600:
		res.Retryable = true
	case res.Status < 400 || res.Status >= 600:
		res.Status = http.StatusBadGateway
	}
	if res.Cause == CauseExhausted {
		res.Code = "credential_exhausted"
	}
	return res
}
