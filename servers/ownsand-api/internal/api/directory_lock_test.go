// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

type blockingGrantDirectory struct {
	*testDirectory
	ownerTransferred atomic.Bool
	blockAfter       atomic.Int32
	entered          chan struct{}
	release          chan struct{}
}

func (d *blockingGrantDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	grant, err := d.testDirectory.Check(ctx, user, org)
	if err == nil && d.ownerTransferred.Load() {
		grant.Owner = user == "bob"
	}
	if waitErr := d.wait(ctx); waitErr != nil {
		return productaccess.Grant{}, waitErr
	}
	return grant, err
}

func (d *blockingGrantDirectory) Membership(ctx context.Context, user, org string) (productaccess.Membership, error) {
	if err := d.wait(ctx); err != nil {
		return productaccess.Membership{}, err
	}
	return d.testDirectory.Membership(ctx, user, org)
}

func (d *blockingGrantDirectory) CheckService(ctx context.Context, org, client string) error {
	if err := d.wait(ctx); err != nil {
		return err
	}
	return d.testDirectory.CheckService(ctx, org, client)
}

func (d *blockingGrantDirectory) wait(ctx context.Context) error {
	if d.blockAfter.Load() > 0 && d.blockAfter.Add(-1) == 0 {
		close(d.entered)
		select {
		case <-d.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func directoryLockEnv(t *testing.T) (*testenv.Env, *blockingGrantDirectory) {
	t.Helper()
	var d *blockingGrantDirectory
	env, _ := sharedEnv(t, func(opts *app.Options) {
		d = &blockingGrantDirectory{
			testDirectory: opts.Directory.(*testDirectory),
			entered:       make(chan struct{}),
			release:       make(chan struct{}),
		}
		opts.Directory = d
		// Only the RPC can use the blocked directory check.
		opts.LeaseRenew = func(context.Context, lease.RenewFunc) (bool, error) { return false, nil }
	})
	if _, err := env.User("alice").Organization.GetOrganization(t.Context(), connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})); err != nil {
		t.Fatal(err)
	}
	env.AllowBilling(t.Context(), d.org)
	return env, d
}

func checkDirectoryWait(t *testing.T, env *testenv.Env, d *blockingGrantDirectory, checks int32, rpc func(context.Context) error, whileBlocked func(context.Context), want connect.Code) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	d.blockAfter.Store(checks)
	go func() { done <- rpc(ctx) }()
	select {
	case <-d.entered:
	case err := <-done:
		t.Fatalf("request completed before the directory check blocked: %v", err)
	case <-ctx.Done():
		t.Fatalf("waiting for the directory check: %v", ctx.Err())
	}

	var locked int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id=$1 FOR UPDATE NOWAIT", d.org).Scan(&locked); err != nil {
		t.Fatalf("organization lock while directory check is blocked: %v", err)
	}
	// The app's background workers can briefly acquire pool connections.
	testenv.Eventually(t, "all pool connections returned while the directory check is blocked", func() bool {
		return env.DB.Pool.Stat().AcquiredConns() == 0
	})
	if whileBlocked != nil {
		whileBlocked(ctx)
	}
	close(d.release)
	if err := <-done; testenv.Code(err) != want {
		t.Fatalf("request after directory check: got %v, want code %v", err, want)
	}
}

type batchedGrantDirectory struct {
	*testDirectory
	active  atomic.Bool
	checks  atomic.Int32
	width   int32
	arrived chan struct{}
	proceed [2]chan struct{}
}

func (d *batchedGrantDirectory) Check(ctx context.Context, user, org string) (productaccess.Grant, error) {
	grant, err := d.testDirectory.Check(ctx, user, org)
	if d.active.Load() {
		batch := (d.checks.Add(1) - 1) / d.width
		if batch < int32(len(d.proceed)) {
			d.arrived <- struct{}{}
			select {
			case <-d.proceed[batch]:
			case <-ctx.Done():
				return productaccess.Grant{}, ctx.Err()
			}
		}
	}
	return grant, err
}

func TestSharedDirectoryConcurrentGrantProjection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		prime bool
		users []string
	}{
		{name: "first access", users: []string{"alice", "alice", "alice", "alice"}},
		{name: "rename", prime: true, users: []string{"alice", "alice", "alice", "alice"}},
		{name: "different memberships", users: []string{"alice", "bob"}},
		{name: "rename and new membership", prime: true, users: []string{"alice", "bob"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var d *batchedGrantDirectory
			env, _ := sharedEnv(t, func(opts *app.Options) {
				d = &batchedGrantDirectory{
					testDirectory: opts.Directory.(*testDirectory),
					width:         int32(len(tc.users)),
					arrived:       make(chan struct{}, len(tc.users)),
					proceed:       [2]chan struct{}{make(chan struct{}), make(chan struct{})},
				}
				opts.Directory = d
				opts.LeaseRenew = func(context.Context, lease.RenewFunc) (bool, error) { return false, nil }
			})
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			get := func(user string) error {
				_, err := env.User(user).Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org}))
				return err
			}
			if tc.prime {
				if err := get("alice"); err != nil {
					t.Fatal(err)
				}
				if _, err := env.DB.Pool.Exec(ctx, "UPDATE organizations SET name='Previous name' WHERE organization_id=$1", d.org); err != nil {
					t.Fatal(err)
				}
			}
			d.active.Store(true)
			done := make(chan error, len(tc.users))
			for _, user := range tc.users {
				go func() { done <- get(user) }()
			}
			// Release the first lookups as a batch. Then wait until every RPC
			// has read the same local projection and started its second lookup.
			for _, proceed := range d.proceed {
				for range tc.users {
					select {
					case <-d.arrived:
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				close(proceed)
			}
			for range tc.users {
				if err := <-done; err != nil {
					t.Errorf("concurrent organization lookup: %v", err)
				}
			}
		})
	}
}

func TestSharedDirectoryGrantWaitDuringOwnershipTransfer(t *testing.T) {
	t.Parallel()
	env, d := directoryLockEnv(t)
	ctx := t.Context()
	get := func(ctx context.Context, user string) error {
		_, err := env.User(user).Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org}))
		return err
	}
	if err := get(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE organizations SET name='Previous name' WHERE organization_id=$1", d.org); err != nil {
		t.Fatal(err)
	}
	checkDirectoryWait(t, env, d, 2, func(ctx context.Context) error { return get(ctx, "alice") }, func(ctx context.Context) {
		tx, err := env.DB.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var locked int
		if err := tx.QueryRow(ctx, "SELECT 1 FROM organizations WHERE organization_id=$1 FOR UPDATE", d.org).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role=$2 WHERE membership_id=$1", d.owner, pb.Role_ROLE_MEMBER); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "UPDATE memberships SET role=$2 WHERE membership_id=$1", d.member, pb.Role_ROLE_OWNER); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}, connect.CodeUnavailable)
	var owner string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT user_id FROM memberships WHERE organization_id=$1 AND role=$2", d.org, pb.Role_ROLE_OWNER).Scan(&owner); err != nil || owner != "bob" {
		t.Fatalf("owner after stale response: %q, %v", owner, err)
	}
}

func TestSharedDirectoryGrantRechecksAfterProjectionChangesBack(t *testing.T) {
	t.Parallel()
	env, d := directoryLockEnv(t)
	rename := func(ctx context.Context, name string) {
		t.Helper()
		if _, err := env.DB.Pool.Exec(ctx, "UPDATE organizations SET name=$2 WHERE organization_id=$1", d.org, name); err != nil {
			t.Fatal(err)
		}
	}
	rename(t.Context(), "Previous name")
	checkDirectoryWait(t, env, d, 2, func(ctx context.Context) error {
		_, err := env.User("alice").Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org}))
		return err
	}, func(ctx context.Context) {
		rename(ctx, "Temporary name")
		rename(ctx, "Previous name")
		d.offline.Store(true)
	}, connect.CodeUnavailable)
	var name string
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT name FROM organizations WHERE organization_id=$1", d.org).Scan(&name); err != nil || name != "Previous name" {
		t.Fatalf("name after stale response: %q, %v", name, err)
	}
}

func TestSharedDirectoryCredentialWaitDuringMembershipRemoval(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"key", "token", "device"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env, d := directoryLockEnv(t)
			ctx := t.Context()
			owner := env.User("alice")
			issueToken := func(ctx context.Context) (*connect.Response[pb.CreateEnrollmentTokenResponse], error) {
				return owner.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&pb.CreateEnrollmentTokenRequest{OrganizationId: d.org, Ttl: durationpb.New(time.Hour)}))
			}
			var rpc func(context.Context) error
			var countSQL string
			checks, want := int32(2), connect.CodeNotFound
			switch kind {
			case "key":
				countSQL = "SELECT count(*) FROM api_keys"
				rpc = func(ctx context.Context) error {
					_, err := owner.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "key"}))
					return err
				}
			case "token":
				countSQL = "SELECT count(*) FROM enrollment_tokens"
				rpc = func(ctx context.Context) error {
					_, err := issueToken(ctx)
					return err
				}
			case "device":
				countSQL = "SELECT count(*) FROM devices"
				checks, want = 1, connect.CodeUnauthenticated
				token, err := issueToken(ctx)
				if err != nil {
					t.Fatal(err)
				}
				rpc = func(ctx context.Context) error {
					_, err := env.Clients("").Agent.Enroll(ctx, connect.NewRequest(&pb.EnrollRequest{
						EnrollmentToken: token.Msg.GetEnrollmentToken(), PublicKey: make([]byte, ed25519.PublicKeySize),
						Name: "host", HostOs: pb.HostOs_HOST_OS_LINUX, Arch: pb.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
					}))
					return err
				}
			}
			checkDirectoryWait(t, env, d, checks, rpc, func(ctx context.Context) {
				// Remove the projection while leaving the fake grant and any token intact.
				if _, err := env.DB.Pool.Exec(ctx, "DELETE FROM memberships WHERE membership_id=$1", d.owner); err != nil {
					t.Fatal(err)
				}
			}, want)
			var count int
			if err := env.DB.Pool.QueryRow(ctx, countSQL).Scan(&count); err != nil || count != 0 {
				t.Fatalf("%s created after membership removal: count=%d, err=%v", kind, count, err)
			}
		})
	}
}

func TestSharedDirectoryIssuerRoleChangesDuringGrantCheck(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"key", "token"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env, d := directoryLockEnv(t)
			owner := env.User("alice")
			var issue func(context.Context) error
			var countSQL string
			switch kind {
			case "key":
				countSQL = "SELECT count(*) FROM api_keys"
				issue = func(ctx context.Context) error {
					_, err := owner.APIKey.CreateApiKey(ctx, connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "key"}))
					return err
				}
			case "token":
				countSQL = "SELECT count(*) FROM enrollment_tokens"
				issue = func(ctx context.Context) error {
					_, err := owner.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&pb.CreateEnrollmentTokenRequest{
						OrganizationId: d.org, Ttl: durationpb.New(time.Hour),
					}))
					return err
				}
			}
			checkDirectoryWait(t, env, d, 2, issue, func(ctx context.Context) {
				if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET role=$2 WHERE membership_id=$1", d.owner, pb.Role_ROLE_MEMBER); err != nil {
					t.Fatal(err)
				}
			}, connect.CodePermissionDenied)
			var count int
			if err := env.DB.Pool.QueryRow(t.Context(), countSQL).Scan(&count); err != nil || count != 0 {
				t.Fatalf("%s created after issuer demotion: count=%d, err=%v", kind, count, err)
			}
		})
	}
}

func TestSharedDirectoryAPIKeyWaitBeforeResourceWrites(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ method, credential string }{
		{"DeleteSnapshot", "personal"}, {"DeleteSnapshot", "organization"},
		{"CreateTemplate", "personal"}, {"CreateTemplate", "organization"},
		{"DeleteSandbox", "personal"}, {"DeleteSandbox", "organization"}, {"DeleteSandbox", "managed service"},
	} {
		t.Run(tc.method+"/"+tc.credential, func(t *testing.T) {
			t.Parallel()
			env, d := directoryLockEnv(t)
			var client *testenv.Clients
			if tc.credential == "managed service" {
				client = env.ClientsWith("machine-token", http.Header{productaccess.ManagedOrganizationHeader: {d.org}})
			} else {
				owner := env.ClientsWith(testenv.UserToken("alice"), http.Header{"Delino-Key-Scope": {tc.credential}})
				key, err := owner.APIKey.CreateApiKey(t.Context(), connect.NewRequest(&pb.CreateApiKeyRequest{OrganizationId: d.org, Name: "key"}))
				if err != nil {
					t.Fatal(err)
				}
				client = env.Clients(key.Msg.GetApiKeySecret())
			}
			missing := newUUID(t)
			checkDirectoryWait(t, env, d, 1, func(ctx context.Context) error {
				switch tc.method {
				case "DeleteSnapshot":
					_, err := client.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&pb.DeleteSnapshotRequest{OrganizationId: d.org, SnapshotId: missing}))
					return err
				case "CreateTemplate":
					_, err := client.Snapshot.CreateTemplate(ctx, connect.NewRequest(&pb.CreateTemplateRequest{OrganizationId: d.org, SnapshotId: missing, Name: "template"}))
					return err
				default:
					_, err := client.Sandbox.DeleteSandbox(ctx, connect.NewRequest(&pb.DeleteSandboxRequest{OrganizationId: d.org, SandboxId: missing}))
					return err
				}
			}, nil, connect.CodeNotFound)
		})
	}
}

func TestSharedDirectoryInvalidEnrollmentSkipsGrantCheck(t *testing.T) {
	t.Parallel()
	env, d := directoryLockEnv(t)
	secret, err := auth.NewSecret(auth.SecretEnrollmentToken)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d.blockAfter.Store(1)
	_, err = env.Clients("").Agent.Enroll(ctx, connect.NewRequest(&pb.EnrollRequest{
		EnrollmentToken: secret.Value, PublicKey: make([]byte, ed25519.PublicKeySize),
		Name: "host", HostOs: pb.HostOs_HOST_OS_LINUX, Arch: pb.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
	}))
	if connect.CodeOf(err) != connect.CodeUnauthenticated || d.blockAfter.Load() != 1 {
		t.Fatalf("unknown token checked the directory or returned the wrong code: %v", err)
	}
}

func TestSharedDirectoryEnrollmentRechecksAccess(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"revoked token", "demoted issuer"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			env, d := directoryLockEnv(t)
			token, err := env.User("alice").Device.CreateEnrollmentToken(t.Context(), connect.NewRequest(&pb.CreateEnrollmentTokenRequest{
				OrganizationId: d.org, Ttl: durationpb.New(time.Hour),
			}))
			if err != nil {
				t.Fatal(err)
			}
			tokenID := token.Msg.GetToken().GetEnrollmentTokenId()
			checkDirectoryWait(t, env, d, 1, func(ctx context.Context) error {
				_, err := env.Clients("").Agent.Enroll(ctx, connect.NewRequest(&pb.EnrollRequest{
					EnrollmentToken: token.Msg.GetEnrollmentToken(), PublicKey: make([]byte, ed25519.PublicKeySize),
					Name: "host", HostOs: pb.HostOs_HOST_OS_LINUX, Arch: pb.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
				}))
				return err
			}, func(ctx context.Context) {
				if change == "demoted issuer" {
					if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET role=$2 WHERE membership_id=$1", d.owner, pb.Role_ROLE_MEMBER); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err := env.DB.Pool.Exec(ctx, "UPDATE enrollment_tokens SET revoke_time=now() WHERE enrollment_token_id=$1", tokenID); err != nil {
						t.Fatal(err)
					}
				}
			}, connect.CodeUnauthenticated)
			var devices int
			var tokenUsed bool
			err = env.DB.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM devices WHERE organization_id=$1), use_time IS NOT NULL
				FROM enrollment_tokens WHERE enrollment_token_id=$2`, d.org, tokenID).Scan(&devices, &tokenUsed)
			if err != nil || devices != 0 || tokenUsed {
				t.Fatalf("rejected enrollment changed state: devices=%d token used=%t err=%v", devices, tokenUsed, err)
			}
		})
	}
}

func TestSharedDirectoryEnrollmentWithStaleIssuerRole(t *testing.T) {
	t.Parallel()
	env, d := directoryLockEnv(t)
	ctx := t.Context()
	token, err := env.User("alice").Device.CreateEnrollmentToken(ctx, connect.NewRequest(&pb.CreateEnrollmentTokenRequest{
		OrganizationId: d.org, Ttl: durationpb.New(time.Hour),
	}))
	if err != nil {
		t.Fatal(err)
	}

	// Bob projects the transfer. Alice still has a live product admin grant.
	d.ownerTransferred.Store(true)
	if _, err := env.User("bob").Organization.GetOrganization(ctx, connect.NewRequest(&pb.GetOrganizationRequest{OrganizationId: d.org})); err != nil {
		t.Fatal(err)
	}
	var role pb.Role
	if err := env.DB.Pool.QueryRow(ctx, "SELECT role FROM memberships WHERE membership_id=$1", d.owner).Scan(&role); err != nil || role != pb.Role_ROLE_MEMBER {
		t.Fatalf("expected stale member role: got %v, err=%v", role, err)
	}

	res, err := env.Clients("").Agent.Enroll(ctx, connect.NewRequest(&pb.EnrollRequest{
		EnrollmentToken: token.Msg.GetEnrollmentToken(), PublicKey: make([]byte, ed25519.PublicKeySize),
		Name: "host", HostOs: pb.HostOs_HOST_OS_LINUX, Arch: pb.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.GetDeviceId() == "" || res.Msg.GetOrganizationId() != d.org {
		t.Fatalf("unexpected enrollment response: %v", res.Msg)
	}
}
