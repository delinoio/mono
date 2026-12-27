// SPDX-License-Identifier: FSL-1.1-ALv2

// Package stableid reads the stable identifiers of enum values
// (docs/protos-accounts-api-contract.md, Enums). The configuration and the
// billing code share it, so it depends only on the protocol types.
package stableid

import (
	"strings"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

// Valid reports whether key is non-empty and holds only the bytes a-z, 0-9
// and "_" that stable identifiers use. Check it before strings.ToUpper, which
// is Unicode-aware and folds characters such as U+017F (long s) to ASCII
// letters, so an enum lookup alone would accept "ownſand".
func Valid(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// ProductFromKey returns the product of a stable identifier.
func ProductFromKey(key string) (accountsv1.Product, bool) {
	if !Valid(key) {
		return accountsv1.Product_PRODUCT_UNSPECIFIED, false
	}
	v, ok := accountsv1.Product_value["PRODUCT_"+strings.ToUpper(key)]
	if !ok || v == 0 {
		return accountsv1.Product_PRODUCT_UNSPECIFIED, false
	}
	return accountsv1.Product(v), true
}

// ServiceFromKey returns the service of a stable identifier.
func ServiceFromKey(key string) (accountsv1.ServiceId, bool) {
	if !Valid(key) {
		return accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED, false
	}
	v, ok := accountsv1.ServiceId_value["SERVICE_ID_"+strings.ToUpper(key)]
	if !ok || v == 0 {
		return accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED, false
	}
	return accountsv1.ServiceId(v), true
}
