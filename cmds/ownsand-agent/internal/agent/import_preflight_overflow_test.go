// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"crypto/sha256"
	"errors"
	"math"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// preflightFixture is an import fixture whose free disk the test controls and
// whose part downloads it counts.
type preflightFixture struct {
	*importFixture
	free      atomic.Int64
	unknown   atomic.Bool
	downloads atomic.Int32
}

func newPreflightFixture(t *testing.T) *preflightFixture {
	t.Helper()
	f := &preflightFixture{}
	f.free.Store(1 << 50)
	f.importFixture = newImportFixtureWith(t, func(r *http.Request) int {
		if r.Method == http.MethodGet {
			f.downloads.Add(1)
		}
		return 0
	}, func(o *Options) {
		o.FreeDisk = func() (int64, error) {
			if f.unknown.Load() {
				return 0, errors.New("free disk is unknown")
			}
			return f.free.Load(), nil
		}
	})
	return f
}

// requireRefused sends the import and requires a RESOURCE_EXHAUSTED result
// that downloaded no part and left no snapshot directory.
func (f *preflightFixture) requireRefused(t *testing.T, id string, cmd *ownsandv1.AgentCommand) {
	t.Helper()
	before := f.downloads.Load()
	res := f.h.command(cmd)
	if got := res.GetError().GetCode(); got != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED {
		t.Fatalf("import = %v, want RESOURCE_EXHAUSTED", res)
	}
	if got := f.downloads.Load() - before; got != 0 {
		t.Fatalf("the refused import downloaded %d parts", got)
	}
	dir, err := f.h.st.SnapshotDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory after the refused import: %v", err)
	}
}

// TestImportRefusesOutOfRangePartSizes checks that part sizes whose total or
// doubled total leaves int64 never pass the free-disk check.
func TestImportRefusesOutOfRangePartSizes(t *testing.T) {
	t.Parallel()
	f := newPreflightFixture(t)
	for _, tc := range []struct {
		name    string
		sizes   []int64
		unknown bool
	}{
		{name: "sum wraps negative", sizes: []int64{math.MaxInt64, math.MaxInt64}},
		{name: "sum wraps to a small value", sizes: []int64{math.MaxInt64, math.MaxInt64, 3}},
		{name: "double wraps negative", sizes: []int64{math.MaxInt64/2 + 1}},
		{name: "unknown free disk", sizes: []int64{math.MaxInt64, math.MaxInt64}, unknown: true},
		{name: "negative part", sizes: []int64{math.MinInt64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.unknown.Store(tc.unknown)
			f.free.Store(math.MaxInt64)
			defer f.free.Store(1 << 50)
			defer f.unknown.Store(false)
			id, _ := uuidv7.NewString()
			cmd := f.command(id, false)
			parts := make([]*ownsandv1.SnapshotPart, len(tc.sizes))
			for i, size := range tc.sizes {
				parts[i] = &ownsandv1.SnapshotPart{PartNumber: int32(i + 1), SizeBytes: size, Sha256: make([]byte, sha256.Size)}
			}
			cmd.GetImportSnapshot().Parts = parts
			f.requireRefused(t, id, cmd)
		})
	}
}

// TestImportNeedsTwiceTheSnapshotSize checks the threshold of the free-disk
// check for a representable total.
func TestImportNeedsTwiceTheSnapshotSize(t *testing.T) {
	t.Parallel()
	f := newPreflightFixture(t)
	var total int64
	for _, p := range f.parts {
		total += p.GetSizeBytes()
	}

	short, _ := uuidv7.NewString()
	cmd := f.stage(t, short, false)
	f.free.Store(2*total - 1)
	f.requireRefused(t, short, cmd)

	exact, _ := uuidv7.NewString()
	f.free.Store(1 << 50)
	cmd = f.stage(t, exact, false)
	f.free.Store(2 * total)
	if res := f.h.command(cmd); res.GetError() != nil || res.GetImportSnapshot().GetSnapshot().GetState() != ownsandv1.SnapshotState_SNAPSHOT_STATE_READY {
		t.Fatalf("import with exactly twice the size free = %v", res)
	}
}
