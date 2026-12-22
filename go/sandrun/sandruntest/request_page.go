// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"cmp"
	"encoding/base64"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

type requestSortGroup uint8

const (
	requestSortOpen requestSortGroup = iota
	requestSortUnknown
	requestSortTerminal
)

func listRequestGroup(state sandrunv1.RequestState) requestSortGroup {
	if slices.Contains(openRequestStates, state) {
		return requestSortOpen
	}
	if terminalRequest(state) {
		return requestSortTerminal
	}
	return requestSortUnknown
}

// compareRequestTimes orders timestamps ascending with missing values last.
func compareRequestTimes(a, b *timestamppb.Timestamp) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return a.AsTime().Compare(b.AsTime())
	}
}

// compareListRequests follows the production WorkService query order.
func compareListRequests(a, b *sandrunv1.Request) int {
	group := listRequestGroup(a.GetState())
	if order := cmp.Compare(group, listRequestGroup(b.GetState())); order != 0 {
		return order
	}
	switch group {
	case requestSortOpen:
		if order := cmp.Compare(a.GetPriority(), b.GetPriority()); order != 0 {
			return order
		}
		if order := compareRequestTimes(a.GetQueuedAt(), b.GetQueuedAt()); order != 0 {
			return order
		}
	case requestSortTerminal:
		// Descending end time puts missing values first.
		if order := compareRequestTimes(b.GetEndedAt(), a.GetEndedAt()); order != 0 {
			return order
		}
	}
	return cmp.Compare(a.GetRequestId(), b.GetRequestId())
}

// activeRequestTokenPrefix marks a sort-key continuation token for active-only
// ListRequests pages. The payload is "<priority>,<seconds>:<nanos>,<id>"; the
// queued_at field is empty when the request has no queue time. The timestamp
// travels as Unix seconds plus nanoseconds because a single Unix nanosecond
// count overflows int64 outside the years 1678 to 2262, which would wrap the
// boundary and misplace the next page. The prefix names this payload shape.
const activeRequestTokenPrefix = "q2:"

// legacyActiveRequestTokenPrefix marks the earlier token shape
// "<priority>,<unix nanoseconds>,<id>", which the fake no longer emits. It stays
// accepted so that a caller that holds a token from an earlier version can
// resume. Its nanosecond count is only exact inside the int64 range, so a
// legacy token resumes after the same boundary as it did before.
const legacyActiveRequestTokenPrefix = "q1:"

func activeRequestToken(r *sandrunv1.Request) string {
	queued := ""
	if t := r.GetQueuedAt(); t != nil {
		queued = strconv.FormatInt(t.GetSeconds(), 10) + ":" + strconv.FormatInt(int64(t.GetNanos()), 10)
	}
	raw := activeRequestTokenPrefix + strconv.Itoa(int(r.GetPriority())) + "," + queued + "," + r.GetRequestId()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// parseActiveRequestToken returns a synthetic open request that carries the
// sort key of the last row of the previous page. ok is false for a token that
// is not a sort-key token.
func parseActiveRequestToken(token string) (boundary *sandrunv1.Request, ok bool, err error) {
	raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
	if decodeErr != nil {
		return nil, false, nil
	}
	value, found := strings.CutPrefix(string(raw), activeRequestTokenPrefix)
	legacy := false
	if !found {
		value, found = strings.CutPrefix(string(raw), legacyActiveRequestTokenPrefix)
		legacy = true
	}
	if !found {
		return nil, false, nil
	}
	invalid := connect.NewError(connect.CodeInvalidArgument, errors.New("invalid page token"))
	// Split off only the priority and queued_at fields: the request ID is
	// caller-seeded and may itself contain commas, so the remainder is the ID.
	parts := strings.SplitN(value, ",", 3)
	if len(parts) != 3 {
		return nil, true, invalid
	}
	priority, queued, id := parts[0], parts[1], parts[2]
	p, perr := strconv.ParseInt(priority, 10, 32)
	if perr != nil || id == "" {
		return nil, true, invalid
	}
	boundary = &sandrunv1.Request{
		RequestId: id,
		State:     sandrunv1.RequestState_REQUEST_STATE_QUEUED,
		Priority:  sandrunv1.Priority(p),
	}
	if queued != "" && legacy {
		n, nerr := strconv.ParseInt(queued, 10, 64)
		if nerr != nil {
			return nil, true, invalid
		}
		boundary.QueuedAt = timestamppb.New(time.Unix(0, n).UTC())
	} else if queued != "" {
		seconds, nanos, split := strings.Cut(queued, ":")
		if !split {
			return nil, true, invalid
		}
		sec, serr := strconv.ParseInt(seconds, 10, 64)
		nsec, nerr := strconv.ParseInt(nanos, 10, 32)
		if serr != nil || nerr != nil {
			return nil, true, invalid
		}
		queuedAt := &timestamppb.Timestamp{Seconds: sec, Nanos: int32(nsec)}
		if queuedAt.CheckValid() != nil {
			return nil, true, invalid
		}
		boundary.QueuedAt = queuedAt
	}
	return boundary, true, nil
}

// pageActiveRequests pages a sorted active-only request list. A sort-key
// token resumes after the last returned row even when that row has since left
// the list, so a request that ends between pages neither shifts nor skips the
// rows after it. A numeric offset token stays accepted, like the production
// legacy offset token.
func pageActiveRequests(items []*sandrunv1.Request, size int32, token string) ([]*sandrunv1.Request, string, error) {
	if token == "" {
		return pageActiveRequestsFrom(items, size)
	}
	boundary, ok, err := parseActiveRequestToken(token)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		// Not a sort-key token: page rejects anything but a numeric offset.
		return page(items, size, token)
	}
	start := sort.Search(len(items), func(i int) bool {
		return compareListRequests(items[i], boundary) > 0
	})
	return pageActiveRequestsFrom(items[start:], size)
}

func pageActiveRequestsFrom(items []*sandrunv1.Request, size int32) ([]*sandrunv1.Request, string, error) {
	limit, err := listPageSize(size)
	if err != nil {
		return nil, "", err
	}
	if len(items) <= limit {
		return items, "", nil
	}
	items = items[:limit]
	return items, activeRequestToken(items[limit-1]), nil
}
