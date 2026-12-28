// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/privacy"
)

func TestHostedInferenceCharge(t *testing.T) {
	t.Parallel()
	for i, request := range []trace{{Status: "completed"}, {Status: "failed"}, {Status: "uncertain"}, {Status: "completed", Shadow: true}, {Status: "completed", Mock: true}} {
		if chargeInference(&request, privacy.Request{Method: "POST", Path: chatEndpoint}) != (i == 0) {
			t.Fatalf("charge for case %d", i)
		}
	}
}

func TestHostedInferenceOperations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method, path string
		charge       bool
	}{
		{"POST", "/api/v1/videos", true},
		{"POST", "/v1/batches", true},
		{"POST", "/v1/responses", true},
		{"POST", "/v1beta/models/test:generateContent", true},
		{"POST", "/v1/models/test:batchEmbedContents", true},
		{"GET", "/v1/realtime", true},
		{"GET", "/api/v1/videos/id", false},
		{"GET", "/api/v1/videos/id/content", false},
		{"GET", "/v1/responses/id", false},
		{"GET", "/v1/models", false},
		{"GET", "/v1/files/id/content", false},
		{"GET", "/v1/batches/id", false},
		{"POST", "/v1/batches/id/cancel", false},
		{"POST", "/v1/responses/id/cancel", false},
		{"DELETE", "/v1/responses/id", false},
		{"POST", "/v1/files", false},
		{"POST", "/v1/responses/input_tokens", false},
		{"POST", "/v1/messages/count_tokens", false},
		{"POST", "/v1beta/models/test:countTokens", false},
	} {
		if chargeInference(&trace{Status: "completed"}, privacy.Request{Method: tc.method, Path: tc.path}) != tc.charge {
			t.Errorf("%s %s: want charge=%v", tc.method, tc.path, tc.charge)
		}
	}
}
