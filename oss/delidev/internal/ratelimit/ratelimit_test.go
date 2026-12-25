// SPDX-License-Identifier: Apache-2.0

package ratelimit

import (
	"strconv"
	"testing"
	"time"
)

func TestAllow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := New(Rate{Burst: 2, Period: time.Minute}, func() time.Time { return now })
	if !l.Allow("a") || !l.Allow("a") || l.Allow("a") {
		t.Fatal("the burst must allow exactly 2 actions")
	}
	if !l.Allow("b") {
		t.Fatal("another key must have its own burst")
	}
	now = now.Add(30 * time.Second)
	if !l.Allow("a") || l.Allow("a") {
		t.Fatal("half of the period must refill exactly 1 action")
	}
}

func TestZeroRateAllowsNothing(t *testing.T) {
	if New(Rate{}, time.Now).Allow("a") {
		t.Fatal("a zero rate allowed an action")
	}
}

func TestTableIsBounded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	l := New(Rate{Burst: 1, Period: time.Hour}, func() time.Time { return now })
	for i := range maxKeys {
		l.Allow(strconv.Itoa(i))
	}
	now = now.Add(2 * time.Hour)
	l.Allow("limited")
	if len(l.buckets) != 1 {
		t.Fatalf("got %d keys, want only the new one after every other key refilled", len(l.buckets))
	}
	for i := range maxKeys {
		l.Allow(strconv.Itoa(i))
	}
	if len(l.buckets) > maxKeys {
		t.Fatalf("got %d keys, want at most %d", len(l.buckets), maxKeys)
	}
}
