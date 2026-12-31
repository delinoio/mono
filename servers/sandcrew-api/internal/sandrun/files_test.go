// SPDX-License-Identifier: FSL-1.1-ALv2

package sandrun_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

// fileScript is one scripted ReadDevSessionFile stream. end is the error that
// follows the events, and io.EOF is a clean end of stream.
type fileScript struct {
	events []*sandrunv1.ReadDevSessionFileResponse
	end    error
}

func (s *fileScript) Next() (*sandrunv1.ReadDevSessionFileResponse, error) {
	if len(s.events) == 0 {
		return nil, s.end
	}
	event := s.events[0]
	s.events = s.events[1:]
	return event, nil
}

func (*fileScript) Close() {}

// scriptedFiles serves one scripted stream for each read call and records the
// requests.
type scriptedFiles struct {
	sandrun.API
	scripts []fileScript
	ids     []string
	offsets []int64
}

func (f *scriptedFiles) ReadDevSessionFile(_ context.Context, _ string, req *sandrunv1.ReadDevSessionFileRequest) (sandrun.FileStream, error) {
	f.ids = append(f.ids, req.ReadId)
	f.offsets = append(f.offsets, req.Offset)
	if len(f.ids) > len(f.scripts) {
		return nil, errors.New("unexpected read call")
	}
	script := f.scripts[len(f.ids)-1]
	return &script, nil
}

func fileChunk(offset int64, data string) *sandrunv1.ReadDevSessionFileResponse {
	return &sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_Chunk{
		Chunk: &sandrunv1.DevSessionFileChunk{Offset: offset, Data: []byte(data)},
	}}
}

func TestReadFileRetries(t *testing.T) {
	t.Parallel()
	end := &sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_End{End: &sandrunv1.DevSessionFileEnd{}}}
	eof := func(events ...*sandrunv1.ReadDevSessionFileResponse) fileScript {
		return fileScript{events: events, end: io.EOF}
	}
	broken := connect.NewError(connect.CodeInternal, errors.New("broken stream"))

	for _, test := range []struct {
		name    string
		scripts []fileScript
		// wantCode is zero when the read succeeds.
		wantCode    connect.Code
		wantOffsets []int64
		wantData    string
	}{
		{
			name:        "progress restores the whole budget",
			scripts:     []fileScript{eof(fileChunk(0, "abc")), eof(), eof(), eof(fileChunk(3, "def"), end)},
			wantOffsets: []int64{0, 3, 3, 3},
			wantData:    "abcdef",
		},
		{
			name:        "start budget",
			scripts:     []fileScript{eof(), eof(), eof(), eof(fileChunk(0, "abc"), end)},
			wantCode:    connect.CodeUnavailable,
			wantOffsets: []int64{0, 0, 0},
		},
		{
			name:        "success at the last attempt of the start budget",
			scripts:     []fileScript{eof(), eof(), eof(fileChunk(0, "abc"), end)},
			wantOffsets: []int64{0, 0, 0},
			wantData:    "abc",
		},
		{
			name:        "progress then one empty attempt",
			scripts:     []fileScript{eof(fileChunk(0, "abc")), eof(), eof(fileChunk(3, "def"), end)},
			wantOffsets: []int64{0, 3, 3},
			wantData:    "abcdef",
		},
		{
			name:        "progress in the middle of the read",
			scripts:     []fileScript{eof(), eof(), eof(fileChunk(0, "abc")), eof(), eof(), eof(fileChunk(3, "def"), end)},
			wantOffsets: []int64{0, 0, 0, 3, 3, 3},
			wantData:    "abcdef",
		},
		{
			name:        "zero-length chunk is not progress",
			scripts:     []fileScript{eof(fileChunk(0, "")), eof(), eof(), eof(fileChunk(0, "abc"), end)},
			wantCode:    connect.CodeUnavailable,
			wantOffsets: []int64{0, 0, 0},
		},
		{
			name: "three empty attempts after progress",
			scripts: []fileScript{eof(fileChunk(0, "abc")), eof(), eof(), eof(),
				eof(fileChunk(3, "def"), end)},
			wantCode:    connect.CodeUnavailable,
			wantOffsets: []int64{0, 3, 3, 3},
			wantData:    "abc",
		},
		{
			name:        "stream error after progress",
			scripts:     []fileScript{{events: []*sandrunv1.ReadDevSessionFileResponse{fileChunk(0, "abc")}, end: broken}, eof(end)},
			wantCode:    connect.CodeInternal,
			wantOffsets: []int64{0},
			wantData:    "abc",
		},
		{
			name:        "offset mismatch",
			scripts:     []fileScript{eof(fileChunk(1, "abc")), eof(end)},
			wantCode:    connect.CodeUnavailable,
			wantOffsets: []int64{0},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := &scriptedFiles{scripts: test.scripts}
			var data []byte
			err := sandrun.ReadFile(t.Context(), api, sandrun.Dev{User: "user", OrganizationID: "org", ID: "dev"}, "file", 0, func(chunk []byte) error {
				data = append(data, chunk...)
				return nil
			})
			var code connect.Code
			if err != nil {
				code = sandrun.Code(err)
			}
			if code != test.wantCode {
				t.Errorf("error = %v, want code %v", err, test.wantCode)
			}
			if !slices.Equal(api.offsets, test.wantOffsets) {
				t.Errorf("request offsets = %v, want %v", api.offsets, test.wantOffsets)
			}
			for _, id := range api.ids {
				if id != api.ids[0] {
					t.Errorf("read IDs = %v, want one ID", api.ids)
					break
				}
			}
			if string(data) != test.wantData {
				t.Errorf("data = %q, want %q", data, test.wantData)
			}
		})
	}
}
