// SPDX-License-Identifier: FSL-1.1-ALv2

package stableid

import (
	"testing"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

func TestServiceFromKey(t *testing.T) {
	t.Parallel()
	if s, ok := ServiceFromKey("ownsand"); !ok || s != accountsv1.ServiceId_SERVICE_ID_OWNSAND {
		t.Fatalf(`ServiceFromKey("ownsand") = %s, %v`, s, ok)
	}
	for _, bad := range []string{"", "OWNSAND", "unspecified", "sandrun", "ownſand", "ownſAND", "ownsand\u00a0", "ownsand "} {
		if s, ok := ServiceFromKey(bad); ok || s != accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED {
			t.Errorf("ServiceFromKey(%q) = %s, %v", bad, s, ok)
		}
	}
}
