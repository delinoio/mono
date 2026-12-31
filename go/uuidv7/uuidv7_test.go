// SPDX-License-Identifier: Apache-2.0

package uuidv7

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// monotonicRunAhead is how far the shared v7 sequence may run ahead of the
// wall clock. google/uuid derives the sequence from the sub-millisecond part
// of the clock (3906 steps per millisecond) and, when the clock repeats a
// value, adds one step to the previous value. A burst of IDs, such as the
// strictly-increasing tests that run before this one under -shuffle, then
// moves the timestamp ahead of the clock by about burst/3906 milliseconds.
// The Windows clock repeats values more often than other platforms, which made
// a one-millisecond upper bound fail there. One second is far above any burst
// and still catches a wrong unit (seconds, microseconds or nanoseconds).
const monotonicRunAhead = time.Second

func TestNewHasVersionVariantAndTime(t *testing.T) {
	t.Parallel()
	before := time.Now().Add(-time.Millisecond)
	id, err := New()
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().Add(monotonicRunAhead)
	if id.Version() != 7 {
		t.Fatalf("version = %d", id.Version())
	}
	if id[8]&0xc0 != 0x80 {
		t.Fatalf("variant bits = %08b", id[8])
	}
	if id.Time().Before(before) || id.Time().After(after) {
		t.Fatalf("time %v not in [%v, %v]", id.Time(), before, after)
	}
	parsed, err := Parse(id.String())
	if err != nil || parsed != id {
		t.Fatalf("round trip: %v %v", parsed, err)
	}
}

func TestNewStringIsStrictlyIncreasing(t *testing.T) {
	t.Parallel()
	previous := ""
	for i := 0; i < 10_000; i++ {
		id, err := NewString()
		if err != nil {
			t.Fatal(err)
		}
		if id <= previous {
			t.Fatalf("value %d did not increase: %s <= %s", i, id, previous)
		}
		previous = id
	}
}

func TestNewIsStrictlyIncreasingAcrossConcurrentCallers(t *testing.T) {
	t.Parallel()
	const workers, perWorker = 8, 2_000
	ids := make(chan UUID, workers*perWorker)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			previous := ""
			for range perWorker {
				id, err := New()
				if err != nil {
					t.Error(err)
					return
				}
				current := id.String()
				if current <= previous {
					t.Errorf("value did not increase: %s <= %s", current, previous)
					return
				}
				previous = current
				ids <- id
			}
		})
	}
	wg.Wait()
	close(ids)

	seen := make(map[UUID]struct{}, workers*perWorker)
	for id := range ids {
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("duplicate UUID %s", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != workers*perWorker {
		t.Fatalf("got %d UUIDs, want %d", len(seen), workers*perWorker)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestNewEntropyFailure(t *testing.T) {
	t.Parallel()
	before, err := NewString()
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	id, err := newV7(failingReader{boom})
	if id != (UUID{}) || !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "uuidv7: read random bytes:") {
		t.Fatalf("newV7 = %s, %v, want zero UUID and wrapped entropy error", id, err)
	}
	after, err := NewString()
	if err != nil {
		t.Fatal(err)
	}
	if after <= before {
		t.Fatalf("value after entropy failure did not increase: %s <= %s", after, before)
	}
}

func TestFromTime(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 20, 12, 0, 0, 123_000_000, time.UTC)
	entropy := []byte{0xab, 0xcd, 0xff, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}
	id, err := FromTime(at, bytes.NewReader(entropy))
	if err != nil {
		t.Fatal(err)
	}
	if !id.Time().Equal(at) {
		t.Fatalf("time = %v, want %v", id.Time(), at)
	}
	if id.Version() != 7 || id[8]&0xc0 != 0x80 {
		t.Fatalf("incorrect version or variant: %s", id)
	}
	if got, want := id[6:], []byte{0x7b, 0xcd, 0xbf, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}; !bytes.Equal(got, want) {
		t.Fatalf("FromTime() suffix = %x, want %x", got, want)
	}
	if _, err := FromTime(time.UnixMilli(-1), nil); err == nil {
		t.Fatal("negative time accepted")
	}
}

func TestFromTimePreservesEntropyReadErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		bytes int
		err   error
	}{{0, io.EOF}, {9, io.ErrUnexpectedEOF}} {
		id, err := FromTime(time.UnixMilli(0), bytes.NewReader(make([]byte, tc.bytes)))
		if id != (UUID{}) || !errors.Is(err, tc.err) {
			t.Errorf("FromTime with %d entropy bytes = %s, %v, want zero UUID and %v", tc.bytes, id, err, tc.err)
		}
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	valid := "0192f4b6-7c3a-7def-8abc-0123456789ab"
	id, err := Parse(valid)
	if err != nil {
		t.Fatal(err)
	}
	if id.String() != valid {
		t.Fatalf("String() = %s", id)
	}
	upper, err := Parse(strings.ToUpper(valid))
	if err != nil || upper != id || upper.String() != valid {
		t.Fatalf("uppercase: %v %v", upper, err)
	}
	if got, want := id.Time(), time.UnixMilli(0x0192f4b67c3a); !got.Equal(want) {
		t.Fatalf("Time() = %v, want %v", got, want)
	}
	for _, bad := range []string{
		"",
		"0192f4b6-7c3a-4def-8abc-0123456789ab", // version 4
		"0192f4b6-7c3a-7def-cabc-0123456789ab", // variant 110
		"0192f4b6-7c3a-7def-eabc-0123456789ab", // variant 111
		"0192f4b6-7c3a-7def-0abc-0123456789ab", // variant 0
		"0192f4b6-7c3a-7def-8abc-0123456789a",  // short
		"0192f4b67c3a-7def-8abc-0123456789abc", // misplaced hyphen
		"0192f4b6-7c3a-7def-8abc-0123456789ag", // not hex
		"{0192f4b6-7c3a-7def-8abc-0123456789ab}",
		"x0192f4b6-7c3a-7def-8abc-0123456789aby",
		"urn:uuid:0192f4b6-7c3a-7def-8abc-0123456789ab",
		"0192f4b67c3a7def8abc0123456789ab",
	} {
		if _, err := Parse(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%q) error = %v", bad, err)
		}
	}
	if _, err := TimeOf("nope"); err == nil {
		t.Fatal("TimeOf accepted an invalid value")
	}
}

func TestTimeUsesTheFirst48Bits(t *testing.T) {
	t.Parallel()
	id, err := Parse("ffffffff-ffff-7fff-bfff-ffffffffffff")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.UnixMilli(1<<48 - 1); !id.Time().Equal(want) {
		t.Fatalf("Time() = %v, want %v", id.Time(), want)
	}
	v4 := UUID{0x01, 0x92, 0xf4, 0xb6, 0x7c, 0x3a, 0x40}
	if want := time.UnixMilli(0x0192f4b67c3a); !v4.Time().Equal(want) {
		t.Fatalf("version 4 Time() = %v, want %v", v4.Time(), want)
	}
}

func TestStringMatchesGoogleUUID(t *testing.T) {
	t.Parallel()
	canonical := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for range 1_000 {
		id, err := New()
		if err != nil {
			t.Fatal(err)
		}
		got := id.String()
		if got != uuid.UUID(id).String() || !canonical.MatchString(got) {
			t.Fatalf("String() = %q for %x", got, [16]byte(id))
		}
	}
}

// wrapsToOneMs is a far-future time whose UnixMilli conversion wraps around
// the int64 range to 1, so a check that runs after the conversion accepts it.
func wrapsToOneMs() time.Time {
	return time.Unix(18_446_744_073_709_551, 617_000_000)
}

func TestFromTimeTimestampBounds(t *testing.T) {
	t.Parallel()
	const wantErr = "uuidv7: timestamp out of range"
	const maxUnixMillis = 1<<48 - 1
	limit := time.UnixMilli(maxUnixMillis + 1)

	rejected := map[string]time.Time{
		"far future that wraps to a small millisecond value": wrapsToOneMs(),
		"exclusive upper bound":                              limit,
		"one nanosecond before the epoch":                    time.UnixMilli(0).Add(-time.Nanosecond),
		"negative millisecond":                               time.UnixMilli(-1),
	}
	for name, at := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			id, err := FromTime(at, bytes.NewReader(make([]byte, 10)))
			if err == nil || err.Error() != wantErr {
				t.Fatalf("error = %v, want %q", err, wantErr)
			}
			if id != (UUID{}) {
				t.Fatalf("id = %s, want the zero value", id)
			}
		})
	}

	accepted := map[string]time.Time{
		"epoch":                                 time.UnixMilli(0),
		"last instant before bound":             limit.Add(-time.Nanosecond),
		"first instant of the last millisecond": time.UnixMilli(maxUnixMillis),
	}
	for name, at := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			id, err := FromTime(at, bytes.NewReader(make([]byte, 10)))
			if err != nil {
				t.Fatal(err)
			}
			if !Valid(id.String()) {
				t.Fatalf("%s is not valid", id)
			}
			if want := at.UnixMilli(); id.Time().UnixMilli() != want {
				t.Fatalf("time = %d ms, want %d ms", id.Time().UnixMilli(), want)
			}
		})
	}
}
