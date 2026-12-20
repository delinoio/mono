// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"math"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestFakeRelayWriteFile(t *testing.T) {
	t.Parallel()

	const path = "/tmp/write"
	start := func(t *testing.T) (func(*ownsandv1.WriteFileRequest, connect.Code) *ownsandv1.WriteFileResponse, func(string), string) {
		t.Helper()
		r := newRunner(t)
		client := ownsandv1connect.NewRelayServiceClient(r.f.srv.Client(), r.f.srv.URL)
		write := func(req *ownsandv1.WriteFileRequest, wantCode connect.Code) *ownsandv1.WriteFileResponse {
			t.Helper()
			req.OrganizationId, req.SandboxId = r.f.org, r.f.sb
			resp, err := client.WriteFile(t.Context(), connect.NewRequest(req))
			if wantCode != 0 {
				if connect.CodeOf(err) != wantCode {
					t.Fatalf("write at offset %d: error %v, want %v", req.GetOffset(), err, wantCode)
				}
				return nil
			}
			if err != nil {
				t.Fatalf("write at offset %d: %v", req.GetOffset(), err)
			}
			return resp.Msg
		}
		read := func(want string) {
			t.Helper()
			res := r.run("file", "read", r.f.sb, path)
			if res.code != ExitOK || res.stdout != want {
				t.Fatalf("read: %+v, want contents %q", res, want)
			}
		}
		return write, read, newID(t)
	}

	t.Run("out of order and repeated finish", func(t *testing.T) {
		write, read, id := start(t)
		tail := &ownsandv1.WriteFileRequest{WriteId: id, Path: path, Offset: 3, Data: []byte("def")}
		wantTail := &ownsandv1.WriteFileResponse{WriteId: id, Offset: 3, Length: 3}
		for range 2 {
			if got := write(tail, 0); !proto.Equal(got, wantTail) {
				t.Fatalf("tail response = %v, want %v", got, wantTail)
			}
		}
		finish := &ownsandv1.WriteFileRequest{
			WriteId: id,
			Data:    []byte("abcd"),
			Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 6, Mode: 0o600},
		}
		wantFinish := &ownsandv1.WriteFileResponse{WriteId: id, Length: 4, Finished: true, SizeBytes: 6}
		if got := write(finish, 0); !proto.Equal(got, wantFinish) {
			t.Fatalf("finish response = %v, want %v", got, wantFinish)
		}
		read("abcdef")

		write(&ownsandv1.WriteFileRequest{
			WriteId: newID(t),
			Path:    path,
			Data:    []byte("new"),
			Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o644},
		}, 0)
		if got := write(finish, 0); !proto.Equal(got, wantFinish) {
			t.Fatalf("repeated finish response = %v, want %v", got, wantFinish)
		}
		read("new")
		changedChunk := proto.CloneOf(finish)
		changedChunk.Data = []byte("abc!")
		write(changedChunk, connect.CodeFailedPrecondition)
		read("new")
		finish.Finish.Mode = 0o644
		write(finish, connect.CodeFailedPrecondition)
		read("new")
	})

	t.Run("conflict leaves staging and destination intact", func(t *testing.T) {
		write, read, id := start(t)
		write(&ownsandv1.WriteFileRequest{
			WriteId: newID(t),
			Path:    path,
			Data:    []byte("old"),
			Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o644},
		}, 0)
		write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Offset: 2, Data: []byte("cd")}, 0)
		finish := &ownsandv1.WriteFileRequest{WriteId: id, Finish: &ownsandv1.WriteFileFinish{SizeBytes: 4, Mode: 0o644}}
		write(&ownsandv1.WriteFileRequest{WriteId: id, Data: []byte("xx!"), Finish: finish.Finish}, connect.CodeFailedPrecondition)
		read("old")
		write(finish, connect.CodeFailedPrecondition)
		read("old")
		write(&ownsandv1.WriteFileRequest{WriteId: id, Data: []byte("ab")}, 0)
		write(finish, 0)
		read("abcd")
	})

	for _, tc := range []struct {
		name   string
		offset int64
		size   int64
	}{
		{name: "gap within declared size", offset: 1, size: 2},
		{name: "bytes beyond declared size", offset: 0, size: 0},
		{name: "matching byte count with wrong offset", offset: 1, size: 1},
		{name: "sparse offset", offset: math.MaxInt64 - 1, size: math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write, read, id := start(t)
			write(&ownsandv1.WriteFileRequest{
				WriteId: newID(t),
				Path:    path,
				Data:    []byte("old"),
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o644},
			}, 0)
			write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Offset: tc.offset, Data: []byte("x")}, 0)
			write(&ownsandv1.WriteFileRequest{
				WriteId: id,
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: tc.size, Mode: 0o644},
			}, connect.CodeFailedPrecondition)
			read("old")
		})
	}

	t.Run("chunk size limit", func(t *testing.T) {
		t.Run("exactly the maximum is accepted", func(t *testing.T) {
			write, read, id := start(t)
			data := bytes.Repeat([]byte("a"), datapath.MaxFileChunkSize)
			got := write(&ownsandv1.WriteFileRequest{
				WriteId: id,
				Path:    path,
				Data:    data,
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: datapath.MaxFileChunkSize, Mode: 0o644},
			}, 0)
			if want := (&ownsandv1.WriteFileResponse{WriteId: id, Length: datapath.MaxFileChunkSize, Finished: true, SizeBytes: datapath.MaxFileChunkSize}); !proto.Equal(got, want) {
				t.Fatalf("maximum chunk response = %v, want %v", got, want)
			}
			read(string(data))
		})

		for _, tc := range []struct {
			name  string
			final bool
		}{
			{name: "one byte over the maximum is rejected"},
			{name: "one byte over the maximum is rejected on the finishing request", final: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				write, read, id := start(t)
				write(&ownsandv1.WriteFileRequest{
					WriteId: newID(t),
					Path:    path,
					Data:    []byte("old"),
					Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o644},
				}, 0)
				over := &ownsandv1.WriteFileRequest{
					WriteId: id,
					Path:    path,
					Data:    bytes.Repeat([]byte("a"), datapath.MaxFileChunkSize+1),
				}
				if tc.final {
					over.Finish = &ownsandv1.WriteFileFinish{SizeBytes: datapath.MaxFileChunkSize + 1, Mode: 0o644}
				}
				write(over, connect.CodeInvalidArgument)
				read("old")
				// Nothing was staged, so a finish that declares the oversized
				// size cannot publish the rejected bytes.
				write(&ownsandv1.WriteFileRequest{
					WriteId: id,
					Path:    path,
					Finish:  &ownsandv1.WriteFileFinish{SizeBytes: datapath.MaxFileChunkSize + 1, Mode: 0o644},
				}, connect.CodeFailedPrecondition)
				read("old")
			})
		}
	})

	t.Run("empty file", func(t *testing.T) {
		write, read, id := start(t)
		got := write(&ownsandv1.WriteFileRequest{
			WriteId: id,
			Path:    path,
			Finish:  &ownsandv1.WriteFileFinish{Mode: 0o644},
		}, 0)
		if want := (&ownsandv1.WriteFileResponse{WriteId: id, Finished: true}); !proto.Equal(got, want) {
			t.Fatalf("empty finish response = %v, want %v", got, want)
		}
		read("")
	})
}

// readEvents is the outcome of one relay ReadFile call: the chunks and the end
// event, or the error code when the stream failed.
type readEvents struct {
	chunks []*ownsandv1.FileChunk
	end    *ownsandv1.FileReadEnd
}

func TestFakeRelayReadFile(t *testing.T) {
	t.Parallel()

	const path = "/tmp/read"
	setup := func(t *testing.T, contents string) (*runner, func(id string, offset int64) (*readEvents, error)) {
		t.Helper()
		r := newRunner(t)
		r.f.files[path] = []byte(contents)
		client := ownsandv1connect.NewRelayServiceClient(r.f.srv.Client(), r.f.srv.URL)
		read := func(id string, offset int64) (*readEvents, error) {
			t.Helper()
			stream, err := client.ReadFile(t.Context(), connect.NewRequest(&ownsandv1.ReadFileRequest{
				OrganizationId: r.f.org, SandboxId: r.f.sb, ReadId: id, Path: path, Offset: offset,
			}))
			if err != nil {
				return nil, err
			}
			defer stream.Close()
			got := &readEvents{}
			for stream.Receive() {
				switch e := stream.Msg().GetEvent().GetEvent().(type) {
				case *ownsandv1.FileReadEvent_Chunk:
					got.chunks = append(got.chunks, e.Chunk)
				case *ownsandv1.FileReadEvent_End:
					got.end = e.End
				}
			}
			return got, stream.Err()
		}
		return r, read
	}

	t.Run("start offsets", func(t *testing.T) {
		t.Parallel()
		_, read := setup(t, "abcdef")
		for _, tc := range []struct {
			name     string
			offset   int64
			wantData string
			wantCode connect.Code
		}{
			{name: "zero", offset: 0, wantData: "abcdef"},
			{name: "interior", offset: 2, wantData: "cdef"},
			{name: "end of file", offset: 6},
			{name: "past end of file", offset: 7, wantCode: connect.CodeOutOfRange},
			{name: "negative", offset: -1, wantCode: connect.CodeOutOfRange},
		} {
			got, err := read(newID(t), tc.offset)
			if tc.wantCode != 0 {
				if connect.CodeOf(err) != tc.wantCode {
					t.Fatalf("%s: error %v, want %v", tc.name, err, tc.wantCode)
				}
				if got != nil && (len(got.chunks) != 0 || got.end != nil) {
					t.Fatalf("%s: events %+v after the range error", tc.name, got)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if tc.wantData == "" {
				if len(got.chunks) != 0 {
					t.Fatalf("%s: %d chunks, want none", tc.name, len(got.chunks))
				}
			} else {
				if len(got.chunks) != 1 || got.chunks[0].GetOffset() != tc.offset || string(got.chunks[0].GetData()) != tc.wantData {
					t.Fatalf("%s: chunks %v, want one chunk %q at offset %d", tc.name, got.chunks, tc.wantData, tc.offset)
				}
			}
			if got.end == nil || got.end.GetSizeBytes() != 6 {
				t.Fatalf("%s: end %v, want the full size 6", tc.name, got.end)
			}
		}
	})

	t.Run("same read ID keeps the first snapshot", func(t *testing.T) {
		t.Parallel()
		r, read := setup(t, "original")
		id := newID(t)
		first, err := read(id, 0)
		if err != nil {
			t.Fatalf("first read: %v", err)
		}
		if string(first.chunks[0].GetData()) != "original" || first.end.GetSizeBytes() != 8 {
			t.Fatalf("first read = %v, want the original bytes", first)
		}

		r.f.mu.Lock()
		r.f.files[path] = []byte("replacement!")
		r.f.mu.Unlock()

		retry, err := read(id, 0)
		if err != nil {
			t.Fatalf("retry: %v", err)
		}
		if len(retry.chunks) != 1 || string(retry.chunks[0].GetData()) != "original" || retry.end.GetSizeBytes() != 8 {
			t.Fatalf("retry = %v, want the original bytes and size 8", retry)
		}
		resumed, err := read(id, 3)
		if err != nil {
			t.Fatalf("resumed retry: %v", err)
		}
		if len(resumed.chunks) != 1 || string(resumed.chunks[0].GetData()) != "ginal" || resumed.chunks[0].GetOffset() != 3 || resumed.end.GetSizeBytes() != 8 {
			t.Fatalf("resumed retry = %v, want the original suffix from offset 3 and size 8", resumed)
		}
		if _, err := read(id, 9); connect.CodeOf(err) != connect.CodeOutOfRange {
			t.Fatalf("retry past the original size: error %v, want %v", err, connect.CodeOutOfRange)
		}

		fresh, err := read(newID(t), 0)
		if err != nil {
			t.Fatalf("fresh read: %v", err)
		}
		if len(fresh.chunks) != 1 || string(fresh.chunks[0].GetData()) != "replacement!" || fresh.end.GetSizeBytes() != 12 {
			t.Fatalf("fresh read = %v, want the replacement bytes and size 12", fresh)
		}
	})
}
