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
			offset, boundary, err := parseRequestPageToken(tc.token, tc.order)
			if err != nil || offset != 0 || boundary == nil || boundary.priority != int16(priority) {
				t.Fatalf("%s token with priority %s: offset=%d boundary=%+v err=%v", tc.name, priority, offset, boundary, err)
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
			if _, boundary, err := parseRequestPageToken(tc.token, tc.order); err == nil || boundary != nil {
				t.Fatalf("%s token with priority %s: boundary=%+v err=%v, want an invalid page_token error", tc.name, prio, boundary, err)
			}
		}
	}
}

func TestRequestOffsetRequiresEndedFilter(t *testing.T) {
	t.Parallel()
	token := pageTokenOf("o1:7")
	offset, boundary, err := parseRequestPageToken(token, requestListEnded)
	if err != nil || offset != 7 || boundary != nil {
		t.Fatalf("ended requests: offset=%d boundary=%+v err=%v", offset, boundary, err)
	}
	for _, order := range []requestListOrder{requestListOpen, requestListMixed} {
		if _, _, err := parseRequestPageToken(token, order); err == nil {
			t.Fatalf("order %d accepted an offset", order)
		}
	}
}
