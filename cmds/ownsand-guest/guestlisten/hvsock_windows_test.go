// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import (
	"strings"
	"testing"
)

func TestHvsockInvalidServiceID(t *testing.T) {
	t.Parallel()
	if _, err := Listen("hvsock://not-a-guid"); err == nil || !strings.Contains(err.Error(), "invalid Hyper-V socket service ID") {
		t.Fatalf("hvsock with an invalid service ID: %v", err)
	} else if strings.Contains(err.Error(), "not-a-guid") {
		t.Fatalf("error contains the rejected service ID: %v", err)
	}
}
