// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"google.golang.org/protobuf/proto"
)

func TestActions(t *testing.T) {
	t.Parallel()
	const one = `{"Name":"alias.delete","Grant":"manage","Description":"Delete a model alias.","InputSchema":{"type":"object"},"Example":{"Name":"coding"},"Available":true}`
	const hidden = `{"Name":"oidc.link","Grant":"personal","Description":"Link an identity.\u001b[31m","Available":false}`
	for _, tc := range []struct {
		args                 []string
		input, result, print string
	}{
		{[]string{"actions"}, `{}`, "[" + one + "," + hidden + "]", "ACTION        PERMISSION  DESCRIPTION\nalias.delete  manage      Delete a model alias.\noidc.link     personal    [not available here] Link an identity.\\x1b[31m\n"},
		{[]string{"actions", "alias.delete"}, `{"Action":"alias.delete"}`, one, "Available: true\nDescription: Delete a model alias.\nGrant: manage\nName: alias.delete\nExample input:\n{\n  \"Name\": \"coding\"\n}\nInput schema:\n{\n  \"type\": \"object\"\n}\n"},
		{[]string{"actions", "alias.delete", "--json"}, `{"Action":"alias.delete"}`, one, one + "\n"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var msg map[string]string
			if json.NewDecoder(r.Body).Decode(&msg) != nil || msg["action"] != "action.describe" || msg["inputJson"] != tc.input {
				t.Errorf("unexpected request %v", msg)
			}
			json.NewEncoder(w).Encode(map[string]string{"resultJson": tc.result, "requestId": "req"})
		}))
		output, err := command(t, "", nil, append(tc.args, "--url", server.URL)...)
		server.Close()
		if err != nil || output != tc.print {
			t.Errorf("%v: %q %v", tc.args, output, err)
		}
	}
	for _, args := range [][]string{{"actions", "a", "b"}, {"actions", "--input", "-"}} {
		if _, err := command(t, "", nil, args...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestFailurePrintsInputProblem(t *testing.T) {
	t.Parallel()
	body := func(kind string, detail *v1.Failure, message string) []byte {
		raw, err := proto.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(map[string]any{"code": "invalid_argument", "message": message, "details": []map[string]string{{"type": kind, "value": base64.RawStdEncoding.EncodeToString(raw)}}})
		return b
	}
	const kind = "delino.gateway.v1.Failure"
	print := func(b []byte) string {
		var e *rpcFailure
		if !errors.As(failure(http.Header{"X-Request-Id": {"req"}}, b), &e) {
			t.Fatal("unexpected error")
		}
		var out bytes.Buffer
		slog.New(slog.NewTextHandler(&out, nil)).Error("command failed", e.attrs()...)
		return out.String()
	}
	detail := &v1.Failure{Code: "invalid_input", Message: "This field is unknown.", Field: "/Routes/0/Modle", Hint: "Did you mean Model?"}
	if got := print(body(kind, detail, "private")); !strings.HasSuffix(got, `code=invalid_argument request_id=req message="This field is unknown." field=/Routes/0/Modle hint="Did you mean Model?"`+"\n") {
		t.Error(got)
	}
	for _, b := range [][]byte{
		body("other.Type", detail, "private"),
		body(kind, &v1.Failure{Message: "a\x1b[31m"}, "private"),
		body(kind, &v1.Failure{Message: strings.Repeat("x", 5000)}, "private"),
		[]byte(`{"code":"invalid_argument","message":"private","details":[{"type":"delino.gateway.v1.Failure","value":"!"}]}`),
	} {
		if got := print(b); strings.Contains(got, "message=") || strings.Contains(got, "private") {
			t.Error(got)
		}
	}
}
