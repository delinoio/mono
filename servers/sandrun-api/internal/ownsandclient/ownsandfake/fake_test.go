// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandfake_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

func TestCreateSandboxDetachesStoredRequest(t *testing.T) {
	t.Parallel()

	const org, key = "org", "key"
	fake := ownsandfake.New()
	fake.AddOrg(org, key)
	fake.SetTemplate(org, "original-template", ownsandv1.GuestOs_GUEST_OS_LINUX)
	fake.SetTemplate(org, "changed-template", ownsandv1.GuestOs_GUEST_OS_LINUX)
	client, err := fake.New(org, key)
	if err != nil {
		t.Fatal(err)
	}
	source := &ownsandv1.SandboxSource_TemplateId{TemplateId: "original-template"}
	req := &ownsandv1.CreateSandboxRequest{
		OrganizationId: org,
		IdempotencyKey: "sandbox",
		Source:         &ownsandv1.SandboxSource{Source: source},
		Resources:      &ownsandv1.Resources{VcpuCount: 2},
		Labels:         map[string]string{"runner": "original"},
		IdleTtl:        durationpb.New(time.Minute),
		MaxTtl:         durationpb.New(time.Hour),
	}
	replay := proto.CloneOf(req)
	ctx := t.Context()
	created, err := client.CreateSandbox(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	source.TemplateId = "changed-template"
	req.Resources.VcpuCount++
	req.Labels["runner"] = "changed"
	req.IdleTtl.Seconds++
	req.MaxTtl.Seconds++

	checkSandbox := func(operation string, got *ownsandv1.Sandbox, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v", operation, err)
		} else if !proto.Equal(got, created) {
			t.Errorf("%s returned %v, want %v", operation, got, created)
		}
	}
	got, err := client.GetSandbox(ctx, created.GetSandboxId())
	checkSandbox("get", got, err)
	got, err = client.CreateSandbox(ctx, replay)
	checkSandbox("replay", got, err)
	got, err = client.GetSandboxByCreateRequest(ctx, replay)
	checkSandbox("get by create request", got, err)
	if _, err := client.CreateSandbox(ctx, req); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("replay with changed request returned %v, want already_exists", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) {
	return f(p)
}

func TestReadFileCountsBytesAcceptedBeforeWriterError(t *testing.T) {
	t.Parallel()

	const org, key, path = "org", "key", "/work/fixture.txt"
	const startOffset = 4
	fake := ownsandfake.New()
	fake.AddOrg(org, key)
	client, err := fake.New(org, key)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := client.CreateSandbox(t.Context(), &ownsandv1.CreateSandboxRequest{IdempotencyKey: "sandbox"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("0123456789"), 110)
	fake.SetFile(org, sb.GetSandboxId(), path, data)

	writeErr := errors.New("writer full")
	for _, tc := range []struct {
		name       string
		failOnCall int
		count      int
		wantOffset int64
	}{
		{name: "first chunk partial", failOnCall: 1, count: 2, wantOffset: 6},
		{name: "second chunk partial", failOnCall: 2, count: 3, wantOffset: 1007},
		{name: "second chunk zero", failOnCall: 2, wantOffset: 1004},
		{name: "second chunk negative count", failOnCall: 2, count: -1, wantOffset: 1004},
		{name: "first chunk excessive count", failOnCall: 1, count: 1001, wantOffset: 1004},
		{name: "complete read", wantOffset: 1100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			var dst io.Writer = &buf
			var wantErr error
			calls := 0
			if tc.failOnCall > 0 {
				wantErr = writeErr
				dst = writerFunc(func(p []byte) (int, error) {
					calls++
					if calls == tc.failOnCall {
						buf.Write(p[:min(max(tc.count, 0), len(p))])
						return tc.count, writeErr
					}
					return buf.Write(p)
				})
			}

			offset, err := client.ReadFile(t.Context(), sb.GetSandboxId(), ownsand.FileReadParams{
				ReadID: api.NewID(),
				Path:   path,
				Offset: startOffset,
			}, dst)
			if offset != tc.wantOffset || err != wantErr {
				t.Errorf("ReadFile = (%d, %v), want (%d, %v)", offset, err, tc.wantOffset, wantErr)
			}
			if tc.failOnCall > 0 && calls != tc.failOnCall {
				t.Errorf("writer calls = %d, want %d", calls, tc.failOnCall)
			}
			if !bytes.Equal(buf.Bytes(), data[startOffset:tc.wantOffset]) {
				t.Errorf("writer did not receive the expected file prefix [%d:%d]", startOffset, tc.wantOffset)
			}
		})
	}
}

func TestActiveWritePathBinding(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		finish bool
	}{
		{name: "chunk"},
		{name: "finish", finish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			const org, key = "org", "key"
			const original, other = "/fixture/original.txt", "/fixture/other.txt"
			salt := []byte("0123456789abcdef0123456789abcdef")
			fake := ownsandfake.New()
			fake.AddOrg(org, key)
			client, err := fake.New(org, key)
			if err != nil {
				t.Fatal(err)
			}
			sb, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: "sandbox"})
			if err != nil {
				t.Fatal(err)
			}
			sandboxID := sb.GetSandboxId()
			open := func(id, path string) ownsandclient.FileWrite {
				t.Helper()
				w, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: id, Path: path, BindingSalt: salt})
				if err != nil {
					t.Fatal(err)
				}
				return w
			}
			checkFile := func(path, want string) {
				t.Helper()
				got, ok := fake.File(org, sandboxID, path)
				if !ok || string(got) != want {
					t.Fatalf("file %s = %q (exists %t), want %q", path, got, ok, want)
				}
			}

			id := api.NewID()
			if _, err := open(id, original).WriteChunk(ctx, 0, []byte("a")); err != nil {
				t.Fatal(err)
			}
			fake.SetFile(org, sandboxID, other, []byte("existing"))

			changed := open(id, other)
			var res *ownsandv1.WriteFileResponse
			if tc.finish {
				res, err = changed.Finish(ctx, 1, []byte("x"), 2, 0o600)
			} else {
				res, err = changed.WriteChunk(ctx, 1, []byte("x"))
			}
			if res != nil {
				t.Fatalf("changed path returned an acknowledgment: %v", res)
			}
			var dpErr *ownsand.DataPathError
			if !errors.As(err, &dpErr) || dpErr.Operation != "write-file" || dpErr.OperationID != id || dpErr.OutcomeUnknown {
				t.Fatalf("changed path error = %v, want a write-file data path error for %s with a known outcome", err, id)
			}
			var wireErr *connect.Error
			if !errors.As(dpErr.Err, &wireErr) || !connect.IsWireError(wireErr) ||
				wireErr.Code() != connect.CodePermissionDenied ||
				wireErr.Message() != "request does not match the recorded operation" {
				t.Fatalf("wrapped error = %v, want the permission_denied wire error for a mismatched operation", dpErr.Err)
			}
			if got, ok := fake.File(org, sandboxID, original); ok {
				t.Fatalf("original path exists with %q before a matching finish", got)
			}
			checkFile(other, "existing")

			res, err = open(id, original).Finish(ctx, 1, []byte("b"), 2, 0o600)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != 2 {
				t.Fatalf("finish with original path = %v, %v, want a finished 2-byte write", res, err)
			}
			checkFile(original, "ab")

			res, err = open(api.NewID(), other).Finish(ctx, 0, []byte("new"), 3, 0o600)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != 3 {
				t.Fatalf("finish with new ID = %v, %v, want a finished 3-byte write", res, err)
			}
			checkFile(other, "new")
		})
	}
}

func TestCanceledFileWrite(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{"chunk", "finish", "finish_hook"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			const org, key, path = "org", "key", "/work/fixture.txt"
			fake := ownsandfake.New()
			fake.AddOrg(org, key)
			client, err := fake.New(org, key)
			if err != nil {
				t.Fatal(err)
			}
			sb, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: "sandbox"})
			if err != nil {
				t.Fatal(err)
			}
			sandboxID := sb.GetSandboxId()
			fake.SetFile(org, sandboxID, path, []byte("existing"))
			write, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: api.NewID(), Path: path})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := write.WriteChunk(ctx, 0, []byte("a")); err != nil {
				t.Fatal(err)
			}

			writeCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			hookCalled := false
			fake.Update(org, func(o *ownsandfake.Org) {
				o.OnFileWriteFinish = func(context.Context, ownsand.FileWriteParams) error {
					hookCalled = true
					cancel()
					return nil
				}
			})
			if scenario != "finish_hook" {
				cancel()
			}
			var res *ownsandv1.WriteFileResponse
			if scenario == "chunk" {
				res, err = write.WriteChunk(writeCtx, 1, []byte("x"))
			} else {
				res, err = write.Finish(writeCtx, 1, []byte("x"), 2, 0o600)
			}
			if res != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled write = %v, %v, want nil, context.Canceled", res, err)
			}
			if hookCalled != (scenario == "finish_hook") {
				t.Fatalf("finish hook called = %t", hookCalled)
			}
			if data, ok := fake.File(org, sandboxID, path); !ok || string(data) != "existing" {
				t.Fatalf("file after canceled write = %q (exists %t), want existing", data, ok)
			}

			fake.Update(org, func(o *ownsandfake.Org) { o.OnFileWriteFinish = nil })
			// A different byte at the canceled offset can succeed only if the fixture did not stage "x".
			res, err = write.Finish(ctx, 1, []byte("b"), 2, 0o600)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != 2 {
				t.Fatalf("finish after cancellation = %v, %v, want a finished 2-byte write", res, err)
			}
			if data, ok := fake.File(org, sandboxID, path); !ok || string(data) != "ab" {
				t.Fatalf("file after successful finish = %q (exists %t), want ab", data, ok)
			}
		})
	}
}

func TestCompletedWriteReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		const org, key, path = "org", "key", "/work/fixture.txt"
		fake := ownsandfake.New()
		fake.AddOrg(org, key)
		client, err := fake.New(org, key)
		if err != nil {
			t.Fatal(err)
		}
		sb, err := client.CreateSandbox(ctx, &ownsandv1.CreateSandboxRequest{IdempotencyKey: "sandbox"})
		if err != nil {
			t.Fatal(err)
		}
		open := func(id string) ownsandclient.FileWrite {
			t.Helper()
			w, err := client.OpenFileWrite(sb.GetSandboxId(), ownsand.FileWriteParams{WriteID: id, Path: path})
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		checkFile := func(want string) {
			t.Helper()
			got, ok := fake.File(org, sb.GetSandboxId(), path)
			if !ok || string(got) != want {
				t.Fatalf("file = %q (exists %t), want %q", got, ok, want)
			}
		}

		id := api.NewID()
		first := open(id)
		if _, err := first.WriteChunk(ctx, 0, []byte("abc")); err != nil {
			t.Fatal(err)
		}
		want := &ownsandv1.WriteFileResponse{WriteId: id, Offset: 3, Length: 3, Finished: true, SizeBytes: 6}
		finish := func(w ownsandclient.FileWrite) {
			t.Helper()
			got, err := w.Finish(ctx, 3, []byte("def"), 6, 0o600)
			if err != nil || !proto.Equal(got, want) {
				t.Fatalf("finish = %v, %v, want %v", got, err, want)
			}
			got.SizeBytes = 0 // The caller does not own the stored result.
		}
		finish(first)
		checkFile("abcdef")
		finish(first)
		reopened := open(id)
		finish(reopened)

		if _, err := open(api.NewID()).Finish(ctx, 0, []byte("newer"), 5, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name   string
			offset int64
			data   string
			size   int64
			mode   uint32
		}{
			{name: "offset", offset: 2, data: "def", size: 6, mode: 0o600},
			{name: "data", offset: 3, data: "xyz", size: 6, mode: 0o600},
			{name: "size", offset: 3, data: "def", size: 7, mode: 0o600},
			{name: "mode", offset: 3, data: "def", size: 6, mode: 0o644},
		} {
			if _, err := reopened.Finish(ctx, tc.offset, []byte(tc.data), tc.size, tc.mode); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Errorf("changed %s: got %v, want failed_precondition", tc.name, err)
			}
		}
		if _, err := reopened.WriteChunk(ctx, 0, []byte("abc")); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("non-final chunk: got %v, want failed_precondition", err)
		}
		time.Sleep(15*time.Minute - time.Millisecond)
		finish(reopened)
		checkFile("newer")

		time.Sleep(time.Millisecond)
		if _, err := reopened.Finish(ctx, 3, []byte("def"), 6, 0o600); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("finish at expiration: got %v, want not_found", err)
		}
		if _, err := open(id).WriteChunk(ctx, 0, []byte("abc")); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("chunk through reopened expired ID: got %v, want not_found", err)
		}
		checkFile("newer")
	})
}
