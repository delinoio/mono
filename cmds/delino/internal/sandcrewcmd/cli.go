// SPDX-License-Identifier: Apache-2.0

// Package sandcrewcmd implements delino sandcrew.
package sandcrewcmd

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/sandapi"
	"github.com/delinoio/mono/cmds/delino/internal/sandcmd"
	"github.com/delinoio/mono/cmds/delino/internal/signin"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	api "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
)

func Run(ctx context.Context, env sandcmd.Env) int {
	return sandcmd.Run(ctx, env, signin.SandCrew, register)
}

func register(a *sandcmd.App) {
	list := a.Command("org list", "")
	list.Columns = []string{"organization_id", "name", "caller_role"}
	size, token := list.Page()
	list.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		n, err := sandcmd.PageSize(*size)
		if err != nil {
			return nil, err
		}
		return sandapi.Unary(ctx, api.NewOrganizationServiceClient(a.Config, a.Origin).ListOrganizations, &pb.ListOrganizationsRequest{PageSize: n, PageToken: *token})
	}
	credentials(a)
	create(a, false)
	create(a, true)
	sessions := func() api.SessionServiceClient { return api.NewSessionServiceClient(a.Config, a.Origin) }
	ls := a.Command("session list", "")
	ls.Columns = []string{"session_id", "label", "vendor", "state", "ownsand_sandbox_id"}
	count, page := ls.Page()
	ls.Run = func(ctx context.Context, _ string) (proto.Message, error) {
		n, err := sandcmd.PageSize(*count)
		if err != nil {
			return nil, err
		}
		return sandapi.Unary(ctx, sessions().ListSessions, &pb.ListSessionsRequest{OrganizationId: a.Org, PageSize: n, PageToken: *page})
	}
	const idArg = "<session-id>"
	a.Command("session get", idArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, sessions().GetSession, &pb.GetSessionRequest{OrganizationId: a.Org, SessionId: id})
	}
	a.Command("session pause", idArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, sessions().PauseSession, &pb.PauseSessionRequest{OrganizationId: a.Org, SessionId: id})
	}
	a.Command("session resume", idArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, sessions().ResumeSession, &pb.ResumeSessionRequest{OrganizationId: a.Org, SessionId: id})
	}
	a.Command("session delete", idArg).Run = func(ctx context.Context, id string) (proto.Message, error) {
		return sandapi.Unary(ctx, sessions().DeleteSession, &pb.DeleteSessionRequest{OrganizationId: a.Org, SessionId: id})
	}
	events := a.Command("session events", idArg)
	after := events.Uint64("after-sequence", 0, "last received sequence")
	limit := events.Int("page-size", 0, "number of events (up to 500)")
	events.Run = func(ctx context.Context, id string) (proto.Message, error) {
		n, err := sandcmd.PageSize(*limit)
		if err != nil {
			return nil, err
		}
		return sandapi.Unary(ctx, sessions().ListSessionEvents, &pb.ListSessionEventsRequest{OrganizationId: a.Org, SessionId: id, AfterSequence: *after, PageSize: n})
	}
	send := a.Command("session send", idArg)
	message := send.String("message", "", "message (default stdin)")
	request := send.String("client-message-id", "", "UUID v7 for retries")
	send.Run = func(ctx context.Context, id string) (proto.Message, error) {
		key, err := sandapi.RequestID(*request)
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		text := *message
		if text == "" {
			text, err = a.Read(ctx, "")
			if err != nil {
				return nil, err
			}
		}
		if strings.TrimSpace(text) == "" {
			return nil, sandcmd.Usage("a message is required")
		}
		return sandapi.Unary(ctx, sessions().SendMessage, &pb.SendMessageRequest{OrganizationId: a.Org, SessionId: id, ClientMessageId: key, Text: text})
	}
}

func create(a *sandcmd.App, attach bool) {
	var input sandapi.Session
	var spec sandapi.SandboxSpec
	name, operand := "session create", ""
	if attach {
		name, operand = "session attach", "<sandbox-id>"
	}
	cmd := a.Command(name, operand)
	if !attach {
		cmd.StringVar(&input.Profile, "profile", "", "legacy runner profile ID")
		cmd.StringVar(&spec.OS, "os", "", "linux, macos or windows")
		cmd.StringVar(&spec.Image, "image", "", "base image (defaults to guest OS)")
		cmd.StringVar(&spec.Template, "template", "", "OwnSand template ID")
		cmd.StringVar(&spec.Snapshot, "snapshot", "", "OwnSand snapshot ID")
		cmd.Int64Var(&spec.VCPU, "vcpu", 0, "vCPU count")
		cmd.Int64Var(&spec.Memory, "memory", 0, "memory in MiB")
		cmd.Int64Var(&spec.Disk, "disk", 0, "disk in GiB")
		cmd.StringVar(&spec.Priority, "priority", "", "low, normal or high")
		cmd.StringVar(&spec.MaxQueueWait, "max-queue-wait", "", "queue duration, up to 24h")
	}
	workspace := cmd.String("workspace", "", "absolute guest workspace path")
	cmd.StringVar(&input.Vendor, "vendor", "", "claude-code or openai-codex")
	cmd.StringVar(&input.Permission, "permission-mode", "", "auto-approve, ask or read-only")
	cmd.StringVar(&input.Message, "message", "", "first message (default stdin)")
	cmd.StringVar(&input.RequestID, "client-request-id", "", "UUID v7 for retries")
	cmd.StringVar(&input.Label, "label", "", "session label")
	cmd.Func("secret", "session secret ID (repeatable)", func(v string) error { input.Secrets = append(input.Secrets, v); return nil })
	cmd.Func("fallback-vendor", "alternative vendor (repeatable)", func(v string) error { input.Fallback = append(input.Fallback, v); return nil })
	schema := cmd.OptionalString("output-schema-file", "JSON Schema file")
	cmd.Run = func(ctx context.Context, id string) (proto.Message, error) {
		var invalid string
		cmd.Visit(func(f *flag.Flag) {
			if getter, ok := f.Value.(flag.Getter); ok && getter.Get() == "" {
				invalid = "empty --" + f.Name
			}
			switch f.Name {
			case "os", "image", "snapshot", "template", "vcpu", "memory", "disk", "workspace", "priority", "max-queue-wait":
				if input.Profile != "" {
					invalid = "--profile cannot be combined with sandbox options"
				}
			}
		})
		if invalid != "" {
			return nil, sandcmd.Usage(invalid)
		}
		if attach {
			input.Existing = id
			input.Workspace = *workspace
		} else if input.Profile == "" {
			spec.Workspace = *workspace
			input.Spec = &spec
		}
		if *schema != "" {
			data, err := a.Read(ctx, *schema)
			if err != nil {
				return nil, err
			}
			if data == "" {
				return nil, sandcmd.Usage("empty output schema")
			}
			input.Schema = data
		}
		m, err := input.Request(a.Org)
		if err != nil {
			return nil, sandcmd.Usage(err.Error())
		}
		if m.FirstMessage == "" {
			m.FirstMessage, err = a.Read(ctx, "")
			if err != nil {
				return nil, err
			}
		}
		return sandapi.Unary(ctx, api.NewSessionServiceClient(a.Config, a.Origin).CreateSession, m)
	}
}

func credentials(a *sandcmd.App) {
	client := func() api.CredentialServiceClient { return api.NewCredentialServiceClient(a.Config, a.Origin) }
	for _, group := range []string{"credential", "secret"} {
		list := a.Command(group+" list", "")
		size, page := list.Page()
		list.Columns = []string{"vendor_credential_id", "vendor", "scope", "kind", "value_set_at"}
		if group == "secret" {
			list.Columns = []string{"session_secret_id", "name", "value_set_at"}
		}
		list.Run = func(ctx context.Context, _ string) (proto.Message, error) {
			n, err := sandcmd.PageSize(*size)
			if err != nil {
				return nil, err
			}
			if group == "secret" {
				return sandapi.Unary(ctx, client().ListSessionSecrets, &pb.ListSessionSecretsRequest{OrganizationId: a.Org, PageSize: n, PageToken: *page})
			}
			return sandapi.Unary(ctx, client().ListVendorCredentials, &pb.ListVendorCredentialsRequest{OrganizationId: a.Org, PageSize: n, PageToken: *page})
		}
		a.Command(group+" delete", "<"+group+"-id>").Run = func(ctx context.Context, id string) (proto.Message, error) {
			if group == "secret" {
				return sandapi.Unary(ctx, client().DeleteSessionSecret, &pb.DeleteSessionSecretRequest{OrganizationId: a.Org, SessionSecretId: id})
			}
			return sandapi.Unary(ctx, client().DeleteVendorCredential, &pb.DeleteVendorCredentialRequest{OrganizationId: a.Org, VendorCredentialId: id})
		}
		set := a.Command(group+" set", "")
		file := set.OptionalString("value-file", "read value from file (default stdin)")
		var name, vendor, kind, scope string
		if group == "secret" {
			set.StringVar(&name, "name", "", "environment variable name")
		} else {
			set.StringVar(&vendor, "vendor", "", "claude-code or openai-codex")
			set.StringVar(&kind, "kind", "api-key", "api-key, claude-oauth-token or codex-auth-json")
			set.StringVar(&scope, "scope", "user", "user or organization")
		}
		set.Run = func(ctx context.Context, _ string) (proto.Message, error) {
			req := &pb.SetVendorCredentialRequest{OrganizationId: a.Org, Vendor: sandapi.CrewVendor(vendor), Kind: sandapi.Enum[pb.VendorCredentialKind](pb.VendorCredentialKind_value, "VENDOR_CREDENTIAL_KIND_", kind), Scope: sandapi.Enum[pb.CredentialScope](pb.CredentialScope_value, "CREDENTIAL_SCOPE_", scope)}
			if group == "secret" {
				if strings.TrimSpace(name) == "" {
					return nil, sandcmd.Usage("--name is required")
				}
			} else if req.Vendor == 0 || req.Kind == 0 || req.Scope == 0 ||
				(req.Kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON && (req.Scope != pb.CredentialScope_CREDENTIAL_SCOPE_USER || req.Vendor != pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX)) ||
				(req.Kind == pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CLAUDE_OAUTH_TOKEN && req.Vendor != pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE) {
				return nil, sandcmd.Usage("invalid vendor, kind or scope")
			}
			// Check local sign-in coverage before accepting private input. Remote
			// diagnostics below must remain private even if the API quotes the value.
			if _, _, err := a.Credential(ctx); err != nil {
				return nil, err
			}
			value, err := a.Read(ctx, *file)
			if err != nil {
				return nil, err
			}
			if *file == "" || *file == "-" {
				value = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
			}
			if value == "" {
				return nil, sandcmd.Usage("a nonempty value is required")
			}
			var result proto.Message
			if group == "secret" {
				result, err = sandapi.Unary(ctx, client().SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: a.Org, Name: name, Value: value})
			} else {
				req.Value = []byte(value)
				result, err = sandapi.Unary(ctx, client().SetVendorCredential, req)
			}
			// Never repeat upstream diagnostics that may quote private request bytes.
			if err != nil {
				return nil, fmt.Errorf("%s: could not set %s", connect.CodeOf(err), group)
			}
			return result, nil
		}
	}
}
