// SPDX-License-Identifier: Apache-2.0

// Package geminijson decodes Gemini's protobuf scalar representations.
package geminijson

import (
	"bytes"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Int32 uses ProtoJSON's exact integer parser for decimal and exponent
// notation, including quoted numbers in integer fields.
type Int32 int32

func (n *Int32) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		*n = 0
		return nil
	}
	var value wrapperspb.Int32Value
	if err := protojson.Unmarshal(raw, &value); err != nil {
		return err
	}
	*n = Int32(value.Value)
	return nil
}
