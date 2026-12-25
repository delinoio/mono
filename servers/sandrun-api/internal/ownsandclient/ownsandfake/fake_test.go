// SPDX-License-Identifier: FSL-1.1-ALv2

package ownsandfake_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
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

// TestListDevicesOmitsRemoved checks that the fake lists devices like the
// OwnSand handler without a state filter: REMOVED devices are omitted, while
// ONLINE, OFFLINE and unspecified-state devices stay.
func TestListDevicesOmitsRemoved(t *testing.T) {
	t.Parallel()

	const org, key = "org", "key"
	fake := ownsandfake.New()
	fake.AddOrg(org, key)
	fake.SetDevices(org,
		&ownsandv1.Device{DeviceId: "online", State: ownsandv1.DeviceState_DEVICE_STATE_ONLINE},
		&ownsandv1.Device{DeviceId: "removed", State: ownsandv1.DeviceState_DEVICE_STATE_REMOVED},
		&ownsandv1.Device{DeviceId: "offline", State: ownsandv1.DeviceState_DEVICE_STATE_OFFLINE},
		&ownsandv1.Device{DeviceId: "unspecified"},
	)
	client, err := fake.New(org, key)
	if err != nil {
		t.Fatal(err)
	}
	devices, err := client.ListDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range devices {
		got = append(got, d.GetDeviceId())
	}
	want := []string{"online", "offline", "unspecified"}
	if !slices.Equal(got, want) {
		t.Errorf("ListDevices returned %v, want %v", got, want)
	}
}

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

// TestCreateRequestOrganizationForms checks that an omitted organization_id and
// the explicit organization of the client are the same create request.
func TestCreateRequestOrganizationForms(t *testing.T) {
	t.Parallel()

	const org, key = "org", "key"
	newRequest := func(idempotencyKey, organizationID string) *ownsandv1.CreateSandboxRequest {
		return &ownsandv1.CreateSandboxRequest{
			OrganizationId: organizationID,
			IdempotencyKey: idempotencyKey,
			Source:         &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX}},
		}
	}
	newClient := func(t *testing.T) ownsandclient.Client {
		t.Helper()
		fake := ownsandfake.New()
		fake.AddOrg(org, key)
		client, err := fake.New(org, key)
		if err != nil {
			t.Fatal(err)
		}
		return client
	}

	for _, test := range []struct {
		name          string
		first, second string
	}{
		{name: "explicit then omitted", first: org, second: ""},
		{name: "omitted then explicit", first: "", second: org},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			client := newClient(t)
			ctx := t.Context()
			first := newRequest("sandbox", test.first)
			created, err := client.CreateSandbox(ctx, first)
			if err != nil {
				t.Fatal(err)
			}
			if got := first.GetOrganizationId(); got != test.first {
				t.Errorf("caller request organization_id = %q, want %q", got, test.first)
			}
			second := newRequest("sandbox", test.second)
			replayed, err := client.CreateSandbox(ctx, second)
			if err != nil {
				t.Fatalf("replay with the other organization form: %v", err)
			}
			if !proto.Equal(replayed, created) {
				t.Errorf("replay returned %v, want %v", replayed, created)
			}
			if got := second.GetOrganizationId(); got != test.second {
				t.Errorf("caller replay organization_id = %q, want %q", got, test.second)
			}
			for _, req := range []*ownsandv1.CreateSandboxRequest{first, second} {
				found, err := client.GetSandboxByCreateRequest(ctx, req)
				if err != nil {
					t.Fatalf("get by create request with organization_id %q: %v", req.GetOrganizationId(), err)
				}
				if !proto.Equal(found, created) {
					t.Errorf("get by create request returned %v, want %v", found, created)
				}
			}
		})
	}

	t.Run("another organization is rejected without side effects", func(t *testing.T) {
		t.Parallel()

		const other = "other"
		fake := ownsandfake.New()
		fake.AddOrg(org, key)
		fake.AddOrg(other, "other-key")
		client, err := fake.New(org, key)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		inconsistent := newRequest("sandbox", other)
		if _, err := client.CreateSandbox(ctx, inconsistent); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("create with another organization returned %v, want not_found", err)
		}
		for _, orgID := range []string{org, other} {
			if got := fake.Sandboxes(orgID); len(got) != 0 {
				t.Errorf("organization %q has %d sandboxes after the rejected create, want 0", orgID, len(got))
			}
		}
		valid := newRequest("sandbox", org)
		if _, err := client.GetSandboxByCreateRequest(ctx, valid); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("get by create request after the rejected create returned %v, want not_found (the key was consumed)", err)
		}
		// A request with different parameters under the same key would conflict
		// if the rejected request had consumed the key.
		valid.Labels = map[string]string{"runner": "valid"}
		created, err := client.CreateSandbox(ctx, valid)
		if err != nil {
			t.Fatalf("create with the same key and the client organization: %v", err)
		}
		if got := created.GetOrganizationId(); got != org {
			t.Errorf("sandbox organization = %q, want %q", got, org)
		}
		if got := fake.Sandboxes(org); len(got) != 1 {
			t.Errorf("organization %q has %d sandboxes, want 1", org, len(got))
		}
	})

	t.Run("distinct parameters conflict", func(t *testing.T) {
		t.Parallel()

		client := newClient(t)
		ctx := t.Context()
		if _, err := client.CreateSandbox(ctx, newRequest("sandbox", "")); err != nil {
			t.Fatal(err)
		}
		changed := newRequest("sandbox", org)
		changed.Labels = map[string]string{"runner": "changed"}
		if _, err := client.CreateSandbox(ctx, changed); connect.CodeOf(err) != connect.CodeAlreadyExists {
			t.Errorf("create with changed parameters returned %v, want already_exists", err)
		}
		if _, err := client.GetSandboxByCreateRequest(ctx, changed); connect.CodeOf(err) != connect.CodeAlreadyExists {
			t.Errorf("get by create request with changed parameters returned %v, want already_exists", err)
		}
	})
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

func TestReadBindingSalt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const org, key, path = "org", "key", "/work/fixture.txt"
	const original = "0123456789abcdef0123456789abcdef"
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
	fake.SetFile(org, sandboxID, path, []byte("abc"))
	p := ownsand.FileReadParams{ReadID: api.NewID(), Path: path, BindingSalt: []byte(original)}
	if _, err := client.ReadFile(ctx, sandboxID, p, io.Discard); err != nil {
		t.Fatal(err)
	}
	fake.SetFile(org, sandboxID, path, []byte("newer"))

	p.Offset = 1
	p.BindingSalt[0] = 'x' // The read record must own its binding.
	var buf bytes.Buffer
	offset, err := client.ReadFile(ctx, sandboxID, p, &buf)
	var wireErr *connect.Error
	if !errors.As(err, &wireErr) || !connect.IsWireError(wireErr) ||
		wireErr.Code() != connect.CodePermissionDenied ||
		wireErr.Message() != "request does not match the recorded operation" || buf.Len() != 0 {
		t.Fatalf("read with changed salt returned %q, %v", buf.String(), err)
	}
	if offset != 1 {
		t.Errorf("rejected read returned offset %d, want the requested offset 1", offset)
	}
	p.BindingSalt = []byte(original)
	size, err := client.ReadFile(ctx, sandboxID, p, &buf)
	if err != nil || size != 3 || buf.String() != "bc" {
		t.Fatalf("read with original salt returned %d, %q, %v", size, buf.String(), err)
	}
}

func TestReadFileRejectsNegativeOffset(t *testing.T) {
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
	fake.SetFile(org, sandboxID, path, []byte("abc"))
	p := ownsand.FileReadParams{ReadID: api.NewID(), Path: path, BindingSalt: []byte("salt"), Offset: -1}
	var buf bytes.Buffer
	_, err = client.ReadFile(ctx, sandboxID, p, &buf)
	var wireErr *connect.Error
	if !errors.As(err, &wireErr) || !connect.IsWireError(wireErr) || wireErr.Code() != connect.CodeInvalidArgument || buf.Len() != 0 {
		t.Fatalf("read at a negative offset returned %q, %v", buf.String(), err)
	}
	// The rejected read must leave no snapshot: even a changed file and salt bind afresh.
	fake.SetFile(org, sandboxID, path, []byte("newer"))
	p.Offset = 0
	p.BindingSalt = []byte("other")
	size, err := client.ReadFile(ctx, sandboxID, p, &buf)
	if err != nil || size != 5 || buf.String() != "newer" {
		t.Fatalf("retry returned %d, %q, %v", size, buf.String(), err)
	}
}

func TestReadFileCancellationAtEndOfFile(t *testing.T) {
	t.Parallel()
	const org, key, path = "org", "key", "/work/fixture.txt"
	for _, tc := range []struct {
		name       string
		data       string
		offset     int64
		cancelPre  bool
		cancelHook bool
		wantErr    error
		wantOffset int64
	}{
		{name: "canceled empty file", cancelPre: true, wantErr: context.Canceled},
		{name: "canceled at end of nonempty file", data: "abc", offset: 3, cancelPre: true, wantErr: context.Canceled, wantOffset: 3},
		{name: "hook cancels at end of file", data: "abc", offset: 3, cancelHook: true, wantErr: context.Canceled, wantOffset: 3},
		{name: "hook cancels empty file", cancelHook: true, wantErr: context.Canceled},
		{name: "uncanceled empty file", wantOffset: 0},
		{name: "uncanceled end of file", data: "abc", offset: 3, wantOffset: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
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
			fake.SetFile(org, sb.GetSandboxId(), path, []byte(tc.data))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelPre {
				cancel()
			}
			if tc.cancelHook {
				fake.Update(org, func(o *ownsandfake.Org) {
					o.OnFileRead = func(context.Context, ownsand.FileReadParams) { cancel() }
				})
			}
			var buf bytes.Buffer
			offset, err := client.ReadFile(ctx, sb.GetSandboxId(), ownsand.FileReadParams{
				ReadID: api.NewID(),
				Path:   path,
				Offset: tc.offset,
			}, &buf)
			if offset != tc.wantOffset || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Errorf("ReadFile = (%d, %v), want (%d, %v)", offset, err, tc.wantOffset, tc.wantErr)
			}
			if buf.Len() != 0 {
				t.Errorf("writer received %q, want nothing", buf.String())
			}
		})
	}
}

func TestCanceledReadLeavesNoSnapshot(t *testing.T) {
	t.Parallel()
	const org, key, path = "org", "key", "/work/fixture.txt"
	for _, tc := range []struct {
		name   string
		offset int64
	}{
		{name: "start of file", offset: 0},
		{name: "end of file", offset: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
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
			sandboxID := sb.GetSandboxId()
			fake.SetFile(org, sandboxID, path, []byte("abc"))
			p := ownsand.FileReadParams{ReadID: api.NewID(), Path: path, BindingSalt: []byte("salt"), Offset: tc.offset}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			var buf bytes.Buffer
			offset, err := client.ReadFile(canceled, sandboxID, p, &buf)
			if offset != tc.offset || !errors.Is(err, context.Canceled) || buf.Len() != 0 {
				t.Fatalf("canceled read = (%d, %v) with %q, want (%d, context canceled) and nothing written", offset, err, buf.String(), tc.offset)
			}
			// The canceled read must leave no snapshot: even a replaced file and a
			// different salt bind afresh under the same read ID.
			fake.SetFile(org, sandboxID, path, []byte("newer"))
			p.Offset = 0
			p.BindingSalt = []byte("other")
			size, err := client.ReadFile(t.Context(), sandboxID, p, &buf)
			if err != nil || size != 5 || buf.String() != "newer" {
				t.Fatalf("retry returned %d, %q, %v", size, buf.String(), err)
			}
		})
	}
}

func TestActiveWriteBinding(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		finish bool
		salt   bool
	}{
		{name: "chunk path"},
		{name: "finish path", finish: true},
		{name: "chunk salt", salt: true},
		{name: "finish salt", finish: true, salt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			const org, key = "org", "key"
			const original, other = "/fixture/original.txt", "/fixture/other.txt"
			const salt = "0123456789abcdef0123456789abcdef"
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
			open := func(id, path string, bindingSalt []byte) ownsandclient.FileWrite {
				t.Helper()
				w, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: id, Path: path, BindingSalt: bindingSalt})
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
			bindingSalt := []byte(salt)
			initial := open(id, original, bindingSalt)
			if _, err := initial.WriteChunk(ctx, 0, []byte("a")); err != nil {
				t.Fatal(err)
			}
			fake.SetFile(org, sandboxID, other, []byte("existing"))

			changedPath := other
			if tc.salt {
				bindingSalt[0] = 'x'
				changedPath = original
			}
			changed := open(id, changedPath, bindingSalt)
			var res *ownsandv1.WriteFileResponse
			if tc.finish {
				res, err = changed.Finish(ctx, 1, []byte("x"), 2, 0o600)
			} else {
				res, err = changed.WriteChunk(ctx, 1, []byte("x"))
			}
			if res != nil {
				t.Fatalf("changed binding returned an acknowledgment: %v", res)
			}
			var dpErr *ownsand.DataPathError
			if !errors.As(err, &dpErr) || dpErr.Operation != "write-file" || dpErr.OperationID != id || dpErr.OutcomeUnknown {
				t.Fatalf("changed binding error = %v, want a write-file data path error for %s with a known outcome", err, id)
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

			res, err = open(id, original, []byte(salt)).Finish(ctx, 1, []byte("b"), 2, 0o600)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != 2 {
				t.Fatalf("finish with original binding = %v, %v, want a finished 2-byte write", res, err)
			}
			checkFile(original, "ab")

			res, err = open(api.NewID(), other, []byte(salt)).Finish(ctx, 0, []byte("new"), 3, 0o600)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != 3 {
				t.Fatalf("finish with new ID = %v, %v, want a finished 3-byte write", res, err)
			}
			checkFile(other, "new")
		})
	}
}

func TestFileWriteFinishValidatesBeforeHook(t *testing.T) {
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
	hooks := 0
	fake.Update(org, func(o *ownsandfake.Org) {
		o.OnFileWriteFinish = func(ctx context.Context, _ ownsand.FileWriteParams) error {
			hooks++
			// The hook can call back into the fake without holding its lock.
			_, err := client.GetSandbox(ctx, sandboxID)
			return err
		}
	})
	for _, tc := range []struct {
		name, org, key, sandboxID string
		code                      connect.Code
		message                   string
	}{
		{"missing org", "absent", key, sandboxID, connect.CodeNotFound, "organization not found"},
		{"unknown key", org, "unknown", sandboxID, connect.CodeUnauthenticated, "invalid API key"},
		{"missing sandbox", org, key, "absent", connect.CodeNotFound, "sandbox not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid, err := fake.New(tc.org, tc.key)
			if err != nil {
				t.Fatal(err)
			}
			write, err := invalid.OpenFileWrite(tc.sandboxID, ownsand.FileWriteParams{WriteID: api.NewID(), Path: path})
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []func() (*ownsandv1.WriteFileResponse, error){
				func() (*ownsandv1.WriteFileResponse, error) { return write.WriteChunk(ctx, 0, []byte("a")) },
				func() (*ownsandv1.WriteFileResponse, error) { return write.Finish(ctx, 0, []byte("a"), 1, 0o600) },
			} {
				res, err := call()
				var wireErr *connect.Error
				if res != nil || !errors.As(err, &wireErr) || !connect.IsWireError(wireErr) ||
					wireErr.Code() != tc.code || wireErr.Message() != tc.message {
					t.Fatalf("write returned %v, %v, want wire error %s: %s", res, err, tc.code, tc.message)
				}
			}
			if _, err := client.GetSandbox(ctx, sandboxID); err != nil {
				t.Fatalf("fake unusable after invalid finish: %v", err)
			}
		})
	}
	if hooks != 0 {
		t.Fatalf("invalid finishes called the hook %d times", hooks)
	}
	write, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: api.NewID(), Path: path})
	if err != nil {
		t.Fatal(err)
	}
	calls := fake.Calls("WriteFile")
	res, err := write.Finish(ctx, 0, []byte("a"), 1, 0o600)
	if err != nil || !res.GetFinished() || hooks != 1 || fake.Calls("WriteFile") != calls+1 {
		t.Fatalf("valid finish returned %v, %v, hook calls %d, RPCs %d", res, err, hooks, fake.Calls("WriteFile")-calls)
	}

	fake.Update(org, func(o *ownsandfake.Org) {
		o.OnFileWriteFinish = func(context.Context, ownsand.FileWriteParams) error {
			fake.RevokeKey(org)
			return nil
		}
	})
	write, err = client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: api.NewID(), Path: path})
	if err != nil {
		t.Fatal(err)
	}
	calls = fake.Calls("WriteFile")
	res, err = write.Finish(ctx, 0, []byte("x"), 1, 0o600)
	if res != nil || connect.CodeOf(err) != connect.CodeUnauthenticated || fake.Calls("WriteFile") != calls+1 {
		t.Fatalf("finish with revoked key returned %v, %v, RPCs %d", res, err, fake.Calls("WriteFile")-calls)
	}
	if data, ok := fake.File(org, sandboxID, path); !ok || string(data) != "a" {
		t.Fatalf("file after rejected finish = %q (exists %t), want a", data, ok)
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
		const salt = "0123456789abcdef0123456789abcdef"
		openBinding := func(id, path, salt string) ownsandclient.FileWrite {
			t.Helper()
			w, err := client.OpenFileWrite(sb.GetSandboxId(), ownsand.FileWriteParams{WriteID: id, Path: path, BindingSalt: []byte(salt)})
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		open := func(id string) ownsandclient.FileWrite {
			t.Helper()
			return openBinding(id, path, salt)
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
		for _, changed := range []ownsandclient.FileWrite{
			openBinding(id, path, "x"+salt[1:]),
			openBinding(id, path+".other", salt),
		} {
			for _, err := range []error{
				func() error { _, err := changed.WriteChunk(ctx, 3, []byte("def")); return err }(),
				func() error { _, err := changed.Finish(ctx, 3, []byte("def"), 6, 0o600); return err }(),
			} {
				var wireErr *connect.Error
				if !errors.As(err, &wireErr) || !connect.IsWireError(wireErr) ||
					wireErr.Code() != connect.CodePermissionDenied ||
					wireErr.Message() != "request does not match the recorded operation" {
					t.Fatalf("completed write with changed binding returned %v", err)
				}
			}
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
		// Zero and 0o644 are the same effective mode, whichever spelling the
		// first finish and its replay use.
		for _, tc := range []struct {
			name         string
			first, retry uint32
		}{
			{name: "default then explicit", first: 0, retry: 0o644},
			{name: "explicit then default", first: 0o644, retry: 0},
			{name: "default then default", first: 0, retry: 0},
			{name: "explicit then explicit", first: 0o644, retry: 0o644},
		} {
			modeID := api.NewID()
			modeWrite := open(modeID)
			modeWant := &ownsandv1.WriteFileResponse{WriteId: modeID, Offset: 0, Length: 1, Finished: true, SizeBytes: 1}
			if got, err := modeWrite.Finish(ctx, 0, []byte("m"), 1, tc.first); err != nil || !proto.Equal(got, modeWant) {
				t.Fatalf("%s: first finish = %v, %v, want %v", tc.name, got, err, modeWant)
			}
			if got, err := open(modeID).Finish(ctx, 0, []byte("m"), 1, tc.retry); err != nil || !proto.Equal(got, modeWant) {
				t.Errorf("%s: replay = %v, %v, want %v", tc.name, got, err, modeWant)
			}
			// A different effective mode still conflicts.
			if _, err := open(modeID).Finish(ctx, 0, []byte("m"), 1, 0o600); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Errorf("%s: replay with 0o600: got %v, want failed_precondition", tc.name, err)
			}
		}
		checkFile("m")

		time.Sleep(15*time.Minute - time.Millisecond)
		finish(reopened)
		checkFile("m")

		time.Sleep(time.Millisecond)
		if _, err := reopened.Finish(ctx, 3, []byte("def"), 6, 0o600); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("finish at expiration: got %v, want not_found", err)
		}
		if _, err := open(id).WriteChunk(ctx, 0, []byte("abc")); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("chunk through reopened expired ID: got %v, want not_found", err)
		}
		checkFile("m")
	})
}

// requireSandboxID fails the test at the call site when an expected-success
// reply carries no sandbox or an empty sandbox ID. The generated getters are
// nil-safe, so comparing GetSandboxId() values alone cannot tell a missing
// result from a legitimate one.
func requireSandboxID(t *testing.T, call string, sb *ownsandv1.Sandbox) string {
	t.Helper()
	if sb == nil || sb.GetSandboxId() == "" {
		t.Fatalf("%s returned %v, want a sandbox with a non-empty ID", call, sb)
	}
	return sb.GetSandboxId()
}

func TestCreateKeyRetention(t *testing.T) {
	const retention = 24 * time.Hour
	const org, key = "org", "key"
	newReq := func(vcpu int32) *ownsandv1.CreateSandboxRequest {
		return &ownsandv1.CreateSandboxRequest{
			OrganizationId: org,
			IdempotencyKey: "sandbox",
			Resources:      &ownsandv1.Resources{VcpuCount: vcpu},
		}
	}
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		expired bool
	}{
		{name: "immediately", elapsed: 0},
		{name: "just before expiry", elapsed: retention - time.Millisecond},
		{name: "at expiry", elapsed: retention, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				fake := ownsandfake.New()
				fake.AddOrg(org, key)
				client, err := fake.New(org, key)
				if err != nil {
					t.Fatal(err)
				}
				created, err := client.CreateSandbox(ctx, newReq(1))
				if err != nil {
					t.Fatal(err)
				}
				createdID := requireSandboxID(t, "create", created)
				time.Sleep(tc.elapsed)

				// The sandbox outlives its create key.
				if got, err := client.GetSandbox(ctx, createdID); err != nil || got.GetSandboxId() != createdID {
					t.Fatalf("get by ID = %v, %v, want the created sandbox", got, err)
				}
				got, lookupErr := client.GetSandboxByCreateRequest(ctx, newReq(1))
				replay, replayErr := client.CreateSandbox(ctx, newReq(1))
				if !tc.expired {
					if lookupErr != nil || got.GetSandboxId() != createdID {
						t.Errorf("lookup = %v, %v, want the created sandbox", got, lookupErr)
					}
					if replayErr != nil || replay.GetSandboxId() != createdID {
						t.Errorf("replay = %v, %v, want the created sandbox", replay, replayErr)
					}
					if _, err := client.CreateSandbox(ctx, newReq(2)); connect.CodeOf(err) != connect.CodeAlreadyExists {
						t.Errorf("create with changed parameters returned %v, want already_exists", err)
					}
					return
				}
				if connect.CodeOf(lookupErr) != connect.CodeNotFound {
					t.Errorf("lookup of expired key returned %v, %v, want not_found", got, lookupErr)
				}
				if replayErr != nil {
					t.Fatalf("create with expired key: %v", replayErr)
				}
				replayID := requireSandboxID(t, "create with expired key", replay)
				if replayID == createdID {
					t.Errorf("create with expired key returned the original sandbox %q, want a new sandbox", replayID)
				}
				// The original sandbox survives the key reuse.
				if got, err := client.GetSandbox(ctx, createdID); err != nil || got.GetSandboxId() != createdID {
					t.Errorf("get original by ID after key reuse = %v, %v, want the created sandbox", got, err)
				}
				// The new sandbox replaced the key mapping.
				again, err := client.GetSandboxByCreateRequest(ctx, newReq(1))
				if err != nil {
					t.Fatalf("lookup after key reuse: %v", err)
				}
				if againID := requireSandboxID(t, "lookup after key reuse", again); againID != replayID {
					t.Errorf("lookup after key reuse = %q, want the new sandbox %q", againID, replayID)
				}
				// The key restarts its retention: until the last nanosecond the
				// replacement binding answers lookups and replays, and rejects
				// changed parameters.
				time.Sleep(retention - time.Nanosecond)
				if got, err := client.GetSandbox(ctx, createdID); err != nil || got.GetSandboxId() != createdID {
					t.Errorf("get original by ID before the renewed expiry = %v, %v, want the created sandbox", got, err)
				}
				lookedUp, err := client.GetSandboxByCreateRequest(ctx, newReq(1))
				if err != nil {
					t.Fatalf("lookup before the renewed expiry: %v", err)
				}
				if lookedUpID := requireSandboxID(t, "lookup before the renewed expiry", lookedUp); lookedUpID != replayID {
					t.Errorf("lookup before the renewed expiry = %q, want the replacement sandbox %q", lookedUpID, replayID)
				}
				replayed, err := client.CreateSandbox(ctx, newReq(1))
				if err != nil {
					t.Fatalf("create before the renewed expiry: %v", err)
				}
				if replayedID := requireSandboxID(t, "create before the renewed expiry", replayed); replayedID != replayID {
					t.Errorf("create before the renewed expiry = %q, want the replacement sandbox %q", replayedID, replayID)
				}
				if _, err := client.CreateSandbox(ctx, newReq(2)); connect.CodeOf(err) != connect.CodeAlreadyExists {
					t.Errorf("create with changed parameters before the renewed expiry returned %v, want already_exists", err)
				}
				// Once the retention has fully elapsed the key is free again and
				// accepts changed parameters.
				time.Sleep(time.Nanosecond)
				if got, err := client.GetSandboxByCreateRequest(ctx, newReq(1)); connect.CodeOf(err) != connect.CodeNotFound {
					t.Errorf("lookup at the renewed expiry returned %v, %v, want not_found", got, err)
				}
				changed, err := client.CreateSandbox(ctx, newReq(2))
				if err != nil {
					t.Fatalf("create with expired key and changed parameters: %v", err)
				}
				if changedID := requireSandboxID(t, "create with expired key and changed parameters", changed); changedID == replayID || changedID == createdID {
					t.Errorf("create with expired key and changed parameters returned the existing sandbox %q, want a new sandbox", changedID)
				}
			})
		})
	}
}

func TestUnfinishedWriteIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		const org, key, path = "org", "key", "/work/fixture.txt"
		const idle = 15 * time.Minute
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
		open := func(id string) ownsandclient.FileWrite {
			t.Helper()
			w, err := client.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: id, Path: path})
			if err != nil {
				t.Fatal(err)
			}
			return w
		}
		wantExpired := func(err error) {
			t.Helper()
			var wireErr *connect.Error
			if !errors.As(err, &wireErr) || wireErr.Code() != connect.CodeNotFound || wireErr.Message() != "write expired" {
				t.Fatalf("error = %v, want not_found write expired", err)
			}
		}
		checkFile := func(want string) {
			t.Helper()
			got, ok := fake.File(org, sandboxID, path)
			if !ok || string(got) != want {
				t.Fatalf("file = %q (exists %t), want %q", got, ok, want)
			}
		}

		// A continuation just before the idle deadline succeeds.
		id := api.NewID()
		w := open(id)
		if _, err := w.WriteChunk(ctx, 0, []byte("ab")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle - time.Millisecond)
		if _, err := w.WriteChunk(ctx, 2, []byte("cd")); err != nil {
			t.Fatalf("chunk before the deadline: %v", err)
		}
		// The accepted chunk extended the deadline.
		time.Sleep(idle - time.Millisecond)
		// A rejected chunk (conflicting bytes) does not extend it.
		if _, err := w.WriteChunk(ctx, 0, []byte("zz")); err == nil {
			t.Fatal("conflicting chunk was accepted")
		}
		time.Sleep(time.Millisecond)
		_, err = w.Finish(ctx, 4, nil, 4, 0o600)
		wantExpired(err)
		checkFile("existing")
		// Offset-zero reuse of the expired ID stays expired.
		_, err = open(id).WriteChunk(ctx, 0, []byte("new"))
		wantExpired(err)
		checkFile("existing")

		// A chunk exactly at the deadline is expired.
		id = api.NewID()
		w = open(id)
		if _, err := w.WriteChunk(ctx, 0, []byte("ab")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle)
		_, err = w.WriteChunk(ctx, 2, []byte("cd"))
		wantExpired(err)
		checkFile("existing")

		// A write that keeps receiving chunks finishes, and the completed
		// replay window is separate from the idle window.
		id = api.NewID()
		w = open(id)
		if _, err := w.WriteChunk(ctx, 0, []byte("ab")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(idle - time.Millisecond)
		if _, err := w.Finish(ctx, 2, []byte("cd"), 4, 0o600); err != nil {
			t.Fatalf("finish before the deadline: %v", err)
		}
		checkFile("abcd")
		time.Sleep(idle - time.Millisecond)
		if _, err := w.Finish(ctx, 2, []byte("cd"), 4, 0o600); err != nil {
			t.Fatalf("replay inside the replay window: %v", err)
		}
	})
}

func TestReadFileEarlyErrorsKeepRequestedOffset(t *testing.T) {
	t.Parallel()

	const org, key, path = "org", "key", "/work/fixture.txt"
	const startOffset = 5
	scripted := errors.New("scripted file error")
	for _, tc := range []struct {
		name     string
		prepare  func(fake *ownsandfake.Fake, sandboxID string)
		p        ownsand.FileReadParams
		wantCode connect.Code // zero for the scripted non-wire error
	}{
		{
			name: "scripted file error",
			prepare: func(fake *ownsandfake.Fake, _ string) {
				fake.Update(org, func(o *ownsandfake.Org) { o.FileError = scripted })
			},
			p: ownsand.FileReadParams{Path: path},
		},
		{
			name: "paused sandbox",
			prepare: func(fake *ownsandfake.Fake, sandboxID string) {
				fake.SetSandboxState(org, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			},
			p:        ownsand.FileReadParams{Path: path},
			wantCode: connect.CodeFailedPrecondition,
		},
		{
			name:     "missing file",
			p:        ownsand.FileReadParams{Path: "/work/missing.txt"},
			wantCode: connect.CodeNotFound,
		},
		{
			// The case runner first binds the read ID to another salt.
			name:     "binding mismatch",
			p:        ownsand.FileReadParams{Path: path, BindingSalt: []byte("other")},
			wantCode: connect.CodePermissionDenied,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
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
			fake.SetFile(org, sandboxID, path, []byte("0123456789"))
			tc.p.ReadID = api.NewID()
			tc.p.Offset = startOffset
			if tc.wantCode == connect.CodePermissionDenied {
				bound := tc.p
				bound.Offset = 0
				bound.BindingSalt = []byte("salt")
				if _, err := client.ReadFile(ctx, sandboxID, bound, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			if tc.prepare != nil {
				tc.prepare(fake, sandboxID)
			}
			var buf bytes.Buffer
			offset, err := client.ReadFile(ctx, sandboxID, tc.p, &buf)
			if err == nil {
				t.Fatal("read succeeded, want an early error")
			}
			if tc.wantCode == 0 {
				if !errors.Is(err, scripted) {
					t.Errorf("error = %v, want the scripted error", err)
				}
			} else if got := connect.CodeOf(err); got != tc.wantCode {
				t.Errorf("error code = %v, want %v (%v)", got, tc.wantCode, err)
			}
			if offset != startOffset || buf.Len() != 0 {
				t.Errorf("ReadFile = (%d, %q bytes sent), want offset %d and no bytes", offset, buf.String(), startOffset)
			}
		})
	}
}

// TestReadFileResumesAfterAdmissionError checks the control of the paused
// admission case: once the sandbox runs again, the same read returns the
// complete size and the suffix from the requested offset.
func TestReadFileResumesAfterAdmissionError(t *testing.T) {
	t.Parallel()

	const org, key, path = "org", "key", "/work/fixture.txt"
	const startOffset = 5
	ctx := t.Context()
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
	fake.SetFile(org, sandboxID, path, []byte("0123456789"))
	p := ownsand.FileReadParams{ReadID: api.NewID(), Path: path, Offset: startOffset}

	fake.SetSandboxState(org, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	var buf bytes.Buffer
	if offset, err := client.ReadFile(ctx, sandboxID, p, &buf); err == nil || offset != startOffset || buf.Len() != 0 {
		t.Fatalf("paused ReadFile = (%d, %d bytes, %v), want offset %d, no bytes and an error", offset, buf.Len(), err, startOffset)
	}

	fake.SetSandboxState(org, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	size, err := client.ReadFile(ctx, sandboxID, p, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if size != 10 || buf.String() != "56789" {
		t.Errorf("running ReadFile = (%d, %q), want size 10 and %q", size, buf.String(), "56789")
	}
}

func TestReadSnapshotIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		const org, key, path = "org", "key", "/work/fixture.txt"
		const idle = 15 * time.Minute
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
		fake.SetFile(org, sandboxID, path, []byte("original"))

		wantExpired := func(id string, offset int64, buf *bytes.Buffer, got int64, err error) {
			t.Helper()
			var wireErr *connect.Error
			if !errors.As(err, &wireErr) || wireErr.Code() != connect.CodeNotFound || wireErr.Message() != "read expired" {
				t.Fatalf("read %s = %v, want not_found read expired", id, err)
			}
			if got != offset || buf.Len() != 0 {
				t.Fatalf("expired read returned offset %d with %d bytes, want offset %d and no bytes", got, buf.Len(), offset)
			}
		}
		read := func(id string, offset int64) (*bytes.Buffer, int64, error) {
			var buf bytes.Buffer
			n, err := client.ReadFile(ctx, sandboxID, ownsand.FileReadParams{ReadID: id, Path: path, BindingSalt: []byte("salt"), Offset: offset}, &buf)
			return &buf, n, err
		}

		// An open call keeps the snapshot alive past the idle window, also for
		// a second call that overlaps it. The gated call is the first call.
		id := api.NewID()
		entered := make(chan struct{})
		release := make(chan struct{})
		// Only the first call waits; a sync.Once would block the second call too.
		var gated atomic.Bool
		fake.Update(org, func(o *ownsandfake.Org) {
			o.OnFileRead = func(context.Context, ownsand.FileReadParams) {
				if gated.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
			}
		})
		var wg sync.WaitGroup
		releaseGate := sync.OnceFunc(func() { close(release) })
		// A failed assertion below must still release and join the gated call,
		// or the bubble panics with a deadlock. Deferred calls run in reverse
		// order, so the release comes first.
		defer wg.Wait()
		defer releaseGate()
		wg.Add(1)
		var firstBuf *bytes.Buffer
		var firstErr error
		go func() {
			defer wg.Done()
			firstBuf, _, firstErr = read(id, 0)
		}()
		<-entered
		time.Sleep(2 * idle)
		fake.SetFile(org, sandboxID, path, []byte("replacement"))
		buf, size, err := read(id, 3)
		if err != nil || size != 8 || buf.String() != "ginal" {
			t.Fatalf("overlapping replay = %d, %q, %v, want the original bytes", size, buf.String(), err)
		}
		releaseGate()
		wg.Wait()
		if firstErr != nil || firstBuf.String() != "original" {
			t.Fatalf("gated read = %q, %v", firstBuf.String(), firstErr)
		}

		// The idle window starts when the last call ends: a retry just before
		// the deadline succeeds and restarts it.
		time.Sleep(idle - time.Millisecond)
		buf, size, err = read(id, 4)
		if err != nil || size != 8 || buf.String() != "inal" {
			t.Fatalf("retry before the deadline = %d, %q, %v", size, buf.String(), err)
		}
		time.Sleep(idle - time.Millisecond)
		buf, size, err = read(id, 7)
		if err != nil || size != 8 || buf.String() != "l" {
			t.Fatalf("retry before the restarted deadline = %d, %q, %v", size, buf.String(), err)
		}

		// At the deadline the ID is expired, also at offset zero, and never
		// binds a snapshot of the replacement bytes.
		time.Sleep(idle)
		buf, size, err = read(id, 0)
		wantExpired(id, 0, buf, size, err)
		buf, size, err = read(id, 5)
		wantExpired(id, 5, buf, size, err)

		// A fresh ID reads the current file.
		buf, size, err = read(api.NewID(), 0)
		if err != nil || size != 11 || buf.String() != "replacement" {
			t.Fatalf("fresh read = %d, %q, %v, want the replacement bytes", size, buf.String(), err)
		}
	})
}

func TestAttachExecReturnsScriptedErrorUnderConcurrentUpdate(t *testing.T) {
	t.Parallel()

	const org, key = "org", "key"
	fake := ownsandfake.New()
	fake.AddOrg(org, key)
	client, err := fake.New(org, key)
	if err != nil {
		t.Fatal(err)
	}
	errA, errB := errors.New("scripted attach error A"), errors.New("scripted attach error B")
	fake.Update(org, func(o *ownsandfake.Org) { o.AttachError = errA })

	const attachers, attaches = 4, 200
	stop := make(chan struct{})
	var updater sync.WaitGroup
	updater.Add(1)
	go func() {
		defer updater.Done()
		for next := errB; ; next = map[error]error{errA: errB, errB: errA}[next] {
			select {
			case <-stop:
				return
			default:
			}
			fake.Update(org, func(o *ownsandfake.Org) { o.AttachError = next })
		}
	}()

	var attachWG sync.WaitGroup
	for range attachers {
		attachWG.Add(1)
		go func() {
			defer attachWG.Done()
			for range attaches {
				res, err := client.AttachExec(t.Context(), "sandbox", "exec", ownsand.AttachParams{})
				if res != nil || (!errors.Is(err, errA) && !errors.Is(err, errB)) {
					t.Errorf("AttachExec = %v, %v, want one of the scripted errors", res, err)
					return
				}
			}
		}()
	}
	attachWG.Wait()
	close(stop)
	updater.Wait()

	if got, want := fake.Calls("AttachExec"), attachers*attaches; got != want {
		t.Fatalf("AttachExec calls = %d, want %d", got, want)
	}
}

func TestAttachExecClearedErrorRestoresNormalPath(t *testing.T) {
	t.Parallel()

	const org, key = "org", "key"
	fake := ownsandfake.New()
	fake.AddOrg(org, key)
	client, err := fake.New(org, key)
	if err != nil {
		t.Fatal(err)
	}
	scripted := errors.New("scripted attach error")
	fake.Update(org, func(o *ownsandfake.Org) { o.AttachError = scripted })
	if _, err := client.AttachExec(t.Context(), "missing", "exec", ownsand.AttachParams{}); !errors.Is(err, scripted) {
		t.Fatalf("AttachExec with a scripted error = %v, want %v", err, scripted)
	}
	if got := fake.Calls("AttachExec"); got != 1 {
		t.Fatalf("AttachExec calls = %d, want 1", got)
	}

	fake.Update(org, func(o *ownsandfake.Org) { o.AttachError = nil })
	_, err = client.AttachExec(t.Context(), "missing", "exec", ownsand.AttachParams{})
	if err == nil || errors.Is(err, scripted) {
		t.Fatalf("AttachExec after clearing = %v, want the normal path error", err)
	}
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("AttachExec after clearing code = %v, want NotFound", connect.CodeOf(err))
	}
}
