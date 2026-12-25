// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// copySnapshotParts copies the bucket objects of the snapshot src to the
// snapshot dst, one part at a time, as another device would upload them. The
// fake bucket keys objects by snapshot ID and part number. It stops at the
// first failure, so a failed download never reaches the upload of its part and
// a failed upload never reaches the later parts. Every error names step, the
// snapshot ID, the part number and the HTTP status or the transport error.
func copySnapshotParts(ctx context.Context, bucketURL, step, src, dst string, parts []*ownsandv1.SnapshotPart) error {
	for _, p := range parts {
		n := p.GetPartNumber()
		data, err := downloadSnapshotPart(ctx, bucketURL, src, n)
		if err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		if err := uploadSnapshotPart(ctx, bucketURL, dst, n, data); err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
	}
	return nil
}

func downloadSnapshotPart(ctx context.Context, bucketURL, snapshotID string, part int32) ([]byte, error) {
	url := fmt.Sprintf("%s/%s/%d", bucketURL, snapshotID, part)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: build request: %w", snapshotID, part, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: %w", snapshotID, part, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("download snapshot %s part %d: status %d", snapshotID, part, resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("download snapshot %s part %d: read body: %w", snapshotID, part, err)
	}
	return data, nil
}

func uploadSnapshotPart(ctx context.Context, bucketURL, snapshotID string, part int32, data []byte) error {
	url := fmt.Sprintf("%s/%s/%d", bucketURL, snapshotID, part)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("upload snapshot %s part %d: build request: %w", snapshotID, part, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("upload snapshot %s part %d: %w", snapshotID, part, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("upload snapshot %s part %d: status %d", snapshotID, part, resp.StatusCode)
	}
	return nil
}

// copyParts is the test-facing form of copySnapshotParts: a failure ends the
// setup of the calling test with the diagnostic of the failed part.
func copyParts(t *testing.T, bucketURL, step, src, dst string, parts []*ownsandv1.SnapshotPart) {
	t.Helper()
	if err := copySnapshotParts(t.Context(), bucketURL, step, src, dst, parts); err != nil {
		t.Fatal(err)
	}
}
