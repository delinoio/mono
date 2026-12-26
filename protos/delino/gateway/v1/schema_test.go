// SPDX-License-Identifier: Apache-2.0

package gatewayv1_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	gatewayv1 "github.com/delinoio/mono/protos/delino/gateway/v1"
)

// Both selectors of ExecuteRequest must identify the same command.
func TestManagementActionSpecs(t *testing.T) {
	t.Parallel()

	actions := gatewayv1.ManagementAction(0).Descriptor().Values()
	grants := gatewayv1.Grant(0).Descriptor().Values()
	for i := 0; i < actions.Len(); i++ {
		action := actions.Get(i)
		spec, _ := proto.GetExtension(action.Options(), gatewayv1.E_ActionSpec).(*gatewayv1.ActionSpec)
		if action.Number() == 0 {
			if spec != nil {
				t.Errorf("%s must not select a command", action.Name())
			}
			continue
		}
		if spec == nil {
			t.Errorf("%s has no action_spec", action.Name())
			continue
		}
		suffix := strings.TrimPrefix(string(action.Name()), "MANAGEMENT_ACTION_")
		want := strings.ReplaceAll(strings.ToLower(suffix), "_", ".")
		if spec.Name != want {
			t.Errorf("%s has command name %q, want %q", action.Name(), spec.Name, want)
		}
		if spec.Grant == gatewayv1.Grant_GRANT_UNSPECIFIED || grants.ByNumber(spec.Grant.Number()) == nil {
			t.Errorf("%s has invalid grant %v", action.Name(), spec.Grant)
		}
	}
}
