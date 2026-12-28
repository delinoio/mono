// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/resources"
)

func TestHostedInferenceCharge(t *testing.T) {
	t.Parallel()
	for i, request := range []trace{{Status: "completed"}, {Status: "failed"}, {Status: "uncertain"}, {Status: "completed", Shadow: true}, {Status: "completed", Mock: true}} {
		if chargeInference(&request, resources.Request{}) != (i == 0) {
			t.Fatalf("charge for case %d", i)
		}
	}
}
