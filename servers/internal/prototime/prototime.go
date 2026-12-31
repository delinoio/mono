// SPDX-License-Identifier: FSL-1.1-ALv2

// Package prototime converts Go times to protobuf timestamps. The zero time
// and a nil time pointer give a nil timestamp.
package prototime

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// Timestamp converts a time; the zero time gives nil.
func Timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// TimestampPtr converts a nullable time.
func TimestampPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}
