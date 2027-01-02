// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

type failReadProvider struct {
	*ownsandfake.Fake
	err error
}

func (p *failReadProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &failReadClient{Client: client, err: p.err}, nil
}

type failReadClient struct {
	ownsandclient.Client
	err error
}

func (c *failReadClient) ReadFile(ctx context.Context, sandboxID string, p ownsand.FileReadParams, w io.Writer) (int64, error) {
	return c.Client.ReadFile(ctx, sandboxID, p, &failAfterChunkWriter{w: w, err: c.err})
}

// failAfterChunkWriter forwards one chunk to the caller and then reports err
// to the readable client, like a relay that fails after it sent some bytes.
type failAfterChunkWriter struct {
	w   io.Writer
	err error
}

func (w *failAfterChunkWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if err != nil {
		return n, err
	}
	return n, w.err
}

type fileOperationLogRecord struct {
	Msg        string `json:"msg"`
	Code       string `json:"code"`
	Bytes      *int64 `json:"bytes"`
	Size       *int64 `json:"size"`
	DurationMS *int64 `json:"duration_ms"`
}

func findFileOperationLog(t *testing.T, logs, msg string) fileOperationLogRecord {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record fileOperationLogRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log record: %v", err)
		}
		if record.Msg == msg {
			return record
		}
	}
	t.Fatalf("log record %q not found", msg)
	return fileOperationLogRecord{}
}

func TestDevSessionFileReadFailureLogsDuration(t *testing.T) {
	t.Parallel()
	fake := ownsandfake.New()
	readErr := connect.NewWireError(connect.CodeUnavailable, errors.New("read failed"))
	provider := &failReadProvider{Fake: fake, err: readErr}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, fake, provider)
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	const path = "download.txt"
	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/"+path, bytes.Repeat([]byte("x"), 1500))

	stream, err := owner.DevSession.ReadDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), ReadId: api.NewID(), Path: path,
	}))
	if err != nil {
		t.Fatal(err)
	}
	var relayed int64
	for stream.Receive() {
		if chunk := stream.Msg().GetChunk(); chunk != nil {
			relayed += int64(len(chunk.GetData()))
		}
	}
	if relayed == 0 {
		t.Fatalf("read relayed no bytes before the failure: %v", stream.Err())
	}
	if stream.Err() == nil {
		t.Fatal("read succeeded, want an OwnSand failure")
	}

	record := findFileOperationLog(t, w.env.Logs.String(), "dev_session_read_failed")
	if record.Code != "unavailable" || record.Bytes == nil || *record.Bytes != relayed {
		t.Fatalf("read failure log = %+v, want code unavailable and bytes %d", record, relayed)
	}
	if record.DurationMS == nil || *record.DurationMS < 0 {
		t.Fatalf("read failure log duration_ms = %v, want a non-negative duration", record.DurationMS)
	}
}

func TestDevSessionFileWriteFailureLogsDuration(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		final bool
	}{
		{name: "chunk"},
		{name: "final", final: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorkWorld(t, devsession.Timing{})
			session, _ := w.runningSession(t)
			owner := w.env.User(w.org.Member)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.FileError = connect.NewWireError(connect.CodeUnavailable, errors.New("write failed"))
			})
			data := []byte("upload payload")
			_, err := owner.DevSession.WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
				OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: api.NewID(),
				Path: "upload.txt", Data: data, Final: tc.final,
			}))
			if err == nil {
				t.Fatal("write succeeded, want an OwnSand failure")
			}
			var connectErr *connect.Error
			if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
				t.Fatalf("write error = %v, want unavailable", err)
			}

			record := findFileOperationLog(t, w.env.Logs.String(), "dev_session_write_failed")
			if record.Code != "unavailable" || record.Size == nil || *record.Size != int64(len(data)) {
				t.Fatalf("write failure log = %+v, want code unavailable and size %d", record, len(data))
			}
			if record.DurationMS == nil || *record.DurationMS < 0 {
				t.Fatalf("write failure log duration_ms = %v, want a non-negative duration", record.DurationMS)
			}
		})
	}
}
