// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"testing"

	"github.com/delinoio/mono/go/byoa/acp/wire"
)

func TestApproval(t *testing.T) {
	t.Parallel()
	always := wire.PermissionOption{OptionID: "always", Kind: wire.PermissionAllowAlways}
	once := wire.PermissionOption{OptionID: "once", Kind: wire.PermissionAllowOnce}
	deny := wire.PermissionOption{OptionID: "no", Kind: wire.PermissionRejectOnce}
	for _, tc := range []struct {
		options []wire.PermissionOption
		want    string
		ok      bool
	}{
		{[]wire.PermissionOption{deny, always, once}, "once", true},
		{[]wire.PermissionOption{always, deny}, "always", true},
		{[]wire.PermissionOption{deny, {Kind: "future"}}, "", false},
		{[]wire.PermissionOption{{Kind: wire.PermissionAllowOnce}, always}, "", true},
	} {
		if got, ok := Approval(tc.options); got != tc.want || ok != tc.ok {
			t.Errorf("Approval(%v) = %q, %v, want %q, %v", tc.options, got, ok, tc.want, tc.ok)
		}
	}
}
