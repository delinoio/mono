// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestEnrollRequiresSelectedOrganizationEvenOnRetry(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	// The retry below spells the organization ID in uppercase.
	f := retryCaseID(t, func(int) *enrollOrgLockFixture {
		return newEnrollOrgLockFixture(t, env)
	}, func(f *enrollOrgLockFixture) string { return f.org.ID })
	other, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	client := f.env.Clients("").Agent
	enroll := func(org string) (*connect.Response[ownsandv1.EnrollResponse], error) {
		return client.Enroll(t.Context(), connect.NewRequest(&ownsandv1.EnrollRequest{
			EnrollmentToken: f.token, PublicKey: f.pub, Name: "host", HostOs: ownsandv1.HostOs_HOST_OS_LINUX,
			Arch: ownsandv1.Arch_ARCH_AMD64, AgentVersion: "1.0.0", ExpectedOrganizationId: org,
		}))
	}
	for i := range 2 {
		if _, err := enroll(other); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("wrong organization: %v", err)
		}
		if total, active := f.deviceCounts(t); total != i || active != i {
			t.Fatalf("unexpected device counts %d/%d", total, active)
		}
		if _, err := enroll(mustUpper(t, f.org.ID)); err != nil {
			t.Fatal(err)
		}
	}
	if total, active := f.deviceCounts(t); total != 1 || active != 1 {
		t.Fatalf("retry device counts %d/%d", total, active)
	}
}

func TestEnrollReplacementTokenRecoversLostReply(t *testing.T) {
	t.Parallel()
	f := newEnrollOrgLockFixture(t, testenv.New(t))
	ctx := t.Context()
	client := f.env.Clients("").Agent
	enroll := func(token string, key ed25519.PublicKey) (string, error) {
		resp, err := client.Enroll(ctx, connect.NewRequest(&ownsandv1.EnrollRequest{
			EnrollmentToken: token, PublicKey: key, Name: "host", HostOs: ownsandv1.HostOs_HOST_OS_LINUX,
			Arch: ownsandv1.Arch_ARCH_AMD64, AgentVersion: "1.0.0", ExpectedOrganizationId: f.org.ID,
		}))
		if err != nil {
			return "", err
		}
		return resp.Msg.GetDeviceId(), nil
	}
	original, err := enroll(f.token, f.pub)
	if err != nil {
		t.Fatal(err)
	}
	f.env.Clock.Advance(time.Hour)
	if _, err := enroll(f.token, f.pub); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("expired token: %v", err)
	}
	replacement, err := f.org.OwnerClient.Device.CreateEnrollmentToken(ctx,
		connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: f.org.ID, Ttl: durationpb.New(time.Hour)}))
	if err != nil {
		t.Fatal(err)
	}
	token := replacement.Msg.GetEnrollmentToken()
	for range 2 {
		if got, err := enroll(token, f.pub); err != nil || got != original {
			t.Fatalf("recovery: %q %v, want %q", got, err, original)
		}
	}
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enroll(token, other); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("reused consumed token with another key: %v", err)
	}
	if total, active := f.deviceCounts(t); total != 1 || active != 1 {
		t.Fatalf("duplicate device counts %d/%d", total, active)
	}
}
