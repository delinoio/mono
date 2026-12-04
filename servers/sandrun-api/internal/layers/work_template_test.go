// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// sandboxTemplateSourceError reports why sb was not created from templateID.
// A base image of the same guest OS reports the same guest OS as the template,
// so only the stored create source tells the two apart.
func sandboxTemplateSourceError(sb *ownsandv1.Sandbox, templateID string) error {
	if sb == nil {
		return errors.New("sandbox not found")
	}
	if got := sb.GetSource().GetTemplateId(); got != templateID {
		return fmt.Errorf("sandbox %q source = %v, want template %q", sb.GetSandboxId(), sb.GetSource(), templateID)
	}
	return nil
}

func findSandbox(sandboxes []*ownsandv1.Sandbox, sandboxID string) *ownsandv1.Sandbox {
	for _, sb := range sandboxes {
		if sb.GetSandboxId() == sandboxID {
			return sb
		}
	}
	return nil
}

func TestDeferredRunnerTemplateGuestOS(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		warm int32
		// baseImageControl makes the fake create request use a macOS base image
		// in place of the replacement template. The sandbox keeps the macOS
		// guest OS, so only the source assertion can reject it.
		baseImageControl bool
	}{
		{name: "cold"},
		{name: "warm", warm: 1},
		{name: "cold base image control", baseImageControl: true},
		{name: "warm base image control", warm: 1, baseImageControl: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &workWorld{world: newWorld(t), osOrg: api.NewID()}
			linuxTemplate, macTemplate := api.NewID(), api.NewID()
			// A Windows template cannot be saved: the profile rejects it because
			// OwnSand needs NONE networking for Windows guests. macOS stands in as
			// the guest OS that differs from the first template.
			p := devProfileProto("macos-dev", tc.warm, 0)
			p.GuestOs = sandrunv1.GuestOs_GUEST_OS_MACOS
			p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: linuxTemplate}
			profileID := w.createProfile(t, p)
			member := w.env.User(w.org.Member)
			var sessionID string
			if tc.warm == 0 {
				sessionID = w.createSession(t, member, profileID).GetDevSessionId()
			}

			if tc.baseImageControl {
				w.fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
					if req.GetSource().GetTemplateId() == macTemplate {
						req.Source = &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{
							BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS,
						}}
					}
					return nil
				})
			}
			key := ownsandKey('a')
			w.fake.AddOrg(w.osOrg, key)
			w.fake.SetTemplate(w.osOrg, linuxTemplate, ownsandv1.GuestOs_GUEST_OS_LINUX)
			w.fake.SetTemplate(w.osOrg, macTemplate, ownsandv1.GuestOs_GUEST_OS_MACOS)
			if _, err := w.setLink(w.org.Admin, w.osOrg, key); err != nil {
				t.Fatal(err)
			}
			eventually(t, "dispatch checks the deferred template repeatedly", func() bool {
				return w.fake.Calls("ListTemplates") >= 2
			})
			if n := w.fake.Calls("CreateSandbox"); n != 0 || w.fake.Calls("Exec") != 0 {
				t.Fatalf("incompatible template made %d create calls and %d exec calls", n, w.fake.Calls("Exec"))
			}
			if sessionID != "" {
				before := workRequest(t, w, sessionID)
				if before.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || before.GetStartAttempts() != 0 {
					t.Fatalf("request after template mismatch: %v", before)
				}
			}
			_, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
				OrganizationId: w.org.ID, RunnerProfileId: profileID,
				Profile:    &sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: macTemplate}},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"ownsand_template_id"}},
			}))
			if err != nil {
				t.Fatal(err)
			}

			var warmSandboxID string
			if tc.warm > 0 {
				eventually(t, "matching template becomes warm", func() bool {
					return profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM) == 1
				})
				warmSandboxID = w.fake.Sandboxes(w.osOrg)[0].GetSandboxId()
				sessionID = w.createSession(t, member, profileID).GetDevSessionId()
			}
			session := w.waitState(t, sessionID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
			sandboxID := w.runner(t, session.GetRunnerId()).GetOwnsandSandboxId()
			if w.fake.Calls("Exec") == 0 || (warmSandboxID != "" && sandboxID != warmSandboxID) {
				t.Fatalf("matching sandbox %q did not prepare or did not reuse warm sandbox %q", sandboxID, warmSandboxID)
			}
			sourceErr := sandboxTemplateSourceError(findSandbox(w.fake.Sandboxes(w.osOrg), sandboxID), macTemplate)
			if tc.baseImageControl {
				if sourceErr == nil {
					t.Fatal("source assertion accepted a macOS base image in place of the replacement template")
				}
				t.Logf("The source assertion rejected the base image: %v", sourceErr)
				return
			}
			if sourceErr != nil {
				t.Fatal(sourceErr)
			}
			t.Log("The deferred mismatch caused zero sandbox creations and zero guest execs. The matching template prepared and served the request.")
		})
	}
}

func TestRunnerTemplateGuestOSMismatchAfterLostCreateResponse(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	template := api.NewID()
	w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
	p := devProfileProto("linux-dev", 0, 0)
	p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
	profileID := w.createProfile(t, p)

	var creates atomic.Int32
	w.fake.SetCreateHook(func(context.Context) error {
		switch creates.Add(1) {
		case 1:
			// Change what OwnSand provisions after the preflight lookup.
			w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_MACOS)
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				o.CreateResponseError = connect.NewError(connect.CodeUnavailable, errors.New("lost create response"))
			})
		case 2:
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateResponseError = nil })
		}
		return nil
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.DeleteError = connect.NewWireError(connect.CodeUnavailable, errors.New("cleanup temporarily unavailable"))
	})
	sessionID := w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
	eventually(t, "cleanup tries to delete the recovered incompatible sandbox", func() bool {
		return w.fake.Calls("DeleteSandbox") > 0
	})
	if sandboxes := w.fake.Sandboxes(w.osOrg); len(sandboxes) != 1 ||
		sandboxes[0].GetGuestOs() != ownsandv1.GuestOs_GUEST_OS_MACOS || w.fake.Calls("Exec") != 0 {
		t.Fatalf("sandboxes after create retry: %v, exec calls: %d", sandboxes, w.fake.Calls("Exec"))
	}
	if n := creates.Load(); n != 2 {
		t.Fatalf("create RPCs after recovery = %d, want 2 using one idempotency key", n)
	}
	if count := profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_FAILED); count != 1 {
		t.Fatalf("failed incompatible runners = %d, want 1", count)
	}

	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.DeleteError = nil })
	eventually(t, "cleanup retry deletes the incompatible sandbox", func() bool {
		return w.fake.Sandboxes(w.osOrg)[0].GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
	})
	if n := w.fake.Calls("Exec"); n != 0 {
		t.Fatalf("mismatched sandbox received %d exec calls", n)
	}
	w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
	w.l.Engine.Kick(w.org.ID)
	w.waitState(t, sessionID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if req := workRequest(t, w, sessionID); req.GetStartAttempts() != 2 {
		t.Fatalf("recovered request start attempts = %d, want 2", req.GetStartAttempts())
	}
	t.Log("The idempotent create retry recovered one incompatible sandbox. The cleanup retry deleted it with zero guest execs. A later matching sandbox served the request.")
}

func TestRunnerTemplateGuestOSMismatchOnResumedPreparation(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	w.env.StopBackground()
	ctx := t.Context()
	template := api.NewID()
	w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
	p := devProfileProto("linux-dev", 0, 0)
	p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
	profileID := w.createProfile(t, p)
	w.fake.SetCreateHook(func(context.Context) error {
		w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_MACOS)
		return nil
	})
	sessionID := w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
	w.l.Engine.Pass(ctx, w.org.ID)
	req := workRequest(t, w, sessionID)
	runnerID := req.GetRunnerId()
	if runnerID == "" {
		t.Fatalf("request did not bind to a runner: %v", req)
	}
	// Simulate an older instance accepting the sandbox before it stopped.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runners SET state = $1 WHERE runner_id = $2",
		int16(sandrunv1.RunnerState_RUNNER_STATE_PREPARING), runnerID); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.l.Engine.RunReconciler(ctx)
	}()
	t.Cleanup(func() { <-done })
	eventually(t, "the reconciler deletes the incompatible PREPARING sandbox", func() bool {
		return w.fake.Active(w.osOrg) == 0
	})
	if runner := w.runner(t, runnerID); runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED || w.fake.Calls("Exec") != 0 {
		t.Fatalf("resumed runner: %v, exec calls: %d", runner, w.fake.Calls("Exec"))
	}
	t.Log("The reconciler deleted an incompatible sandbox whose runner was already PREPARING. It made zero guest exec calls.")
}
