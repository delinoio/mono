// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"encoding/base64"
	"strconv"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	pageTokenTestTime = "2026-11-28T00:00:00Z"
	pageTokenTestID   = "11111111-1111-4111-8111-111111111111"
)

func pageTokenOf(payload string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

func TestParseRequestPageTokenQueuePriority(t *testing.T) {
	t.Parallel()
	for _, priority := range []sandrunv1.Priority{
		sandrunv1.Priority_PRIORITY_HIGH,
		sandrunv1.Priority_PRIORITY_NORMAL,
		sandrunv1.Priority_PRIORITY_LOW,
	} {
		prio := strconv.Itoa(int(priority))
		for _, tc := range []struct {
			name  string
			token string
			order requestListOrder
		}{
			{name: "q1", token: pageTokenOf("q1:" + prio + "," + pageTokenTestTime + "," + pageTokenTestID), order: requestListOpen},
			{name: "m1 open", token: pageTokenOf("m1:o," + prio + "," + pageTokenTestTime + "," + pageTokenTestID), order: requestListMixed},
		} {
			byOffset, _, boundary, err := parseRequestPageToken(tc.token, tc.order)
			if err != nil || byOffset || boundary == nil || boundary.priority != int16(priority) {
				t.Fatalf("%s token with priority %s: byOffset=%v boundary=%+v err=%v", tc.name, priority, byOffset, boundary, err)
			}
		}
	}

	for _, prio := range []string{"0", "-1", "4", "100", "32767", "-32768"} {
		for _, tc := range []struct {
			name  string
			token string
			order requestListOrder
		}{
			{name: "q1", token: pageTokenOf("q1:" + prio + "," + pageTokenTestTime + "," + pageTokenTestID), order: requestListOpen},
			{name: "m1 open", token: pageTokenOf("m1:o," + prio + "," + pageTokenTestTime + "," + pageTokenTestID), order: requestListMixed},
		} {
			if _, _, boundary, err := parseRequestPageToken(tc.token, tc.order); err == nil || boundary != nil {
				t.Fatalf("%s token with priority %s: boundary=%+v err=%v, want an invalid page_token error", tc.name, prio, boundary, err)
			}
		}
	}
}

func TestParseRequestPageTokenOffsetUnchanged(t *testing.T) {
	t.Parallel()
	for _, order := range []requestListOrder{requestListOpen, requestListMixed, requestListEnded} {
		byOffset, offset, boundary, err := parseRequestPageToken(pageTokenOf("o1:7"), order)
		if err != nil || !byOffset || offset != 7 || boundary != nil {
			t.Fatalf("offset token on order %d: byOffset=%v offset=%d boundary=%+v err=%v", order, byOffset, offset, boundary, err)
		}
	}
}
