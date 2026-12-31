// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/proto"
)

const executePath = gatewayv1connect.ManagementServiceExecuteProcedure

const (
	// inputLimit equals the largest management request that a gateway
	// accepts, which is the one of backup.restore.
	inputLimit = 64 << 20
	// responseLimit holds the largest archive that backup.create returns.
	responseLimit = 64 << 20
)

func endpoint(raw string) (string, error) {
	base, err := login.BaseURL(raw)
	if err != nil {
		return "", err
	}
	return base + executePath, nil
}

type rpcFailure struct {
	code, requestID, reason string
	// The gateway explains an input problem with fixed text.
	message, field, hint string
}

func (e *rpcFailure) Error() string { return e.reason }

var requestIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// inputProblem reads the typed Failure detail. The gateway puts only fixed text
// and a field path in it, unlike the untyped message of an intermediary.
func (e *rpcFailure) inputProblem(kind, value string) {
	var detail v1.Failure
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(value, "="))
	if kind != string(detail.ProtoReflect().Descriptor().FullName()) || err != nil || proto.Unmarshal(raw, &detail) != nil {
		return
	}
	for _, text := range []string{detail.Message, detail.Field, detail.Hint} {
		if len(text) > 4096 || strings.IndexFunc(text, unicode.IsControl) >= 0 {
			return
		}
	}
	e.message, e.field, e.hint = detail.Message, detail.Field, detail.Hint
}

func failure(header http.Header, b []byte) error {
	var problem struct {
		Code    string
		Details []struct{ Type, Value string }
	}
	_ = json.Unmarshal(b, &problem)
	e := &rpcFailure{code: problem.Code, requestID: header.Get("X-Request-ID")}
	for _, detail := range problem.Details {
		e.inputProblem(detail.Type, detail.Value)
	}
	if !requestIDPattern.MatchString(e.requestID) {
		e.requestID = "unavailable"
	}
	// An intermediary can return arbitrary text, even a copy of the input.
	// Use only known Connect codes to choose local diagnostics.
	switch e.code {
	case "unauthenticated":
		e.reason = "sign in again or check the service account token"
	case "permission_denied":
		e.reason = "access denied. Check the workspace and role grants"
	case "invalid_argument":
		e.reason = "check the action name and input fields"
	case "already_exists", "failed_precondition", "aborted":
		e.reason = "refresh the current state before submitting changes"
	case "resource_exhausted":
		e.reason = "check limits and available capacity before retrying"
	case "not_found":
		e.reason = "check the workspace and resource identifier"
	case "unavailable", "deadline_exceeded", "internal", "canceled", "unknown", "data_loss", "out_of_range", "unimplemented":
	default:
		e.code = "unknown"
	}
	if e.reason == "" {
		e.reason = "check the action outcome and gateway status before retrying"
	}
	return e
}

// responseTooLarge is the failure of an answer above responseLimit. The gateway
// can have run the action, so the code is not one of a refusal.
func responseTooLarge(header http.Header) error {
	var e *rpcFailure
	errors.As(failure(header, nil), &e)
	e.code = "out_of_range"
	e.reason = "the response is larger than the 64 MiB response limit of this client. Check the action outcome before retrying"
	return e
}

func (o options) execute(ctx context.Context, out io.Writer, action string, input []byte) error {
	token := ""
	switch action {
	case "login", "oidc.login", "accept", "reset":
		// These send a password or a one-time ticket. They never use the
		// server of a saved login without an explicit URL.
	default:
		c, err := login.Resolve(ctx, o.flags)
		if err != nil {
			return err
		}
		o.url, o.workspace, token = c.URL, c.Workspace, c.Token
	}
	return o.executeWithToken(ctx, out, action, input, token)
}

func (o options) executeWithToken(ctx context.Context, out io.Writer, action string, input []byte, token string) error {
	requestID, result, err := o.call(ctx, action, input, token)
	if err != nil {
		return err
	}
	if !o.json && requestID != "" {
		if _, err := io.WriteString(out, "Request ID: "+escaped(requestID)+"\n"); err != nil {
			return err
		}
	}
	return o.display(out, result)
}

// call runs one management action and returns its request ID and result.
func (o options) call(ctx context.Context, action string, input []byte, token string) (string, []byte, error) {
	address, err := endpoint(o.url)
	if err != nil {
		return "", nil, err
	}
	payload, _ := json.Marshal(map[string]string{"action": action, "workspace": o.workspace, "inputJson": string(input)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(payload))
	if err != nil {
		return "", nil, errors.New("invalid gateway address")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	if org := os.Getenv("DELINO_GATEWAY_CLOUD_ORGANIZATION_ID"); o.flags.Kind == login.Cloud && org != "" {
		req.Header.Set("Delino-Organization-Id", org)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{
		Timeout: 2 * time.Minute,
		// Never forward a management token, credentials or a mutation.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return "", nil, errors.New("gateway connection failed. Check the URL and action outcome before retrying")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	if len(body) > responseLimit {
		return "", nil, responseTooLarge(res.Header)
	}
	if err != nil {
		return "", nil, failure(res.Header, nil)
	}
	if res.StatusCode != http.StatusOK {
		return "", nil, failure(res.Header, body)
	}
	var result struct {
		ResultJSON string `json:"resultJson"`
		RequestID  string `json:"requestId"`
	}
	if json.Unmarshal(body, &result) != nil || !json.Valid([]byte(result.ResultJSON)) {
		return "", nil, failure(res.Header, nil)
	}
	if !requestIDPattern.MatchString(result.RequestID) {
		result.RequestID = ""
	}
	return result.RequestID, []byte(result.ResultJSON), nil
}
