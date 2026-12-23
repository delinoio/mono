// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"flag"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// Agent integrations.

type integrationFlags struct {
	vendor, name, poolName, outpostName stringFlag
	credentialsFile                     stringFlag
	credentialsStdin                    bool
}

func addIntegrationFlags(fs *flag.FlagSet, create bool) *integrationFlags {
	f := &integrationFlags{}
	if create {
		fs.Var(&f.vendor, "vendor", "vendor: claude-code, cursor, openai-codex or devin")
	}
	fs.Var(&f.name, "name", "integration name")
	fs.Var(&f.poolName, "pool-name", "Cursor self-hosted pool name")
	fs.Var(&f.outpostName, "outpost-name", "Devin outpost name")
	fs.Var(&f.credentialsFile, "credentials-file", "file with the vendor credentials as a JSON object (create: default standard input)")
	if !create {
		fs.BoolVar(&f.credentialsStdin, "credentials-stdin", false, "read new credentials as a JSON object from standard input")
	}
	return f
}

func (f *integrationFlags) validateVendorSettings(v sandrunv1.AgentVendor) error {
	if f.poolName.set && v != sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR {
		return usageErr("--pool-name applies only to cursor")
	}
	if f.outpostName.set && v != sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN {
		return usageErr("--outpost-name applies only to devin")
	}
	return nil
}

// integrationSettings returns the settings oneof value for the vendor.
func integrationSettings(v sandrunv1.AgentVendor, f *integrationFlags) any {
	switch v {
	case sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE:
		return &sandrunv1.ClaudeCodeSettings{}
	case sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR:
		return &sandrunv1.CursorSettings{PoolName: f.poolName.v}
	case sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX:
		return &sandrunv1.OpenAiCodexSettings{}
	case sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN:
		return &sandrunv1.DevinSettings{OutpostName: f.outpostName.v}
	}
	return nil
}

// readIntegrationCredentials reads the vendor credentials message as JSON
// with the protobuf field names, for example {"environment_key": "..."}.
func (a *app) readIntegrationCredentials(v sandrunv1.AgentVendor, file string) (any, error) {
	raw, err := a.readSecret(file, "integration credentials")
	if err != nil {
		return nil, err
	}
	opts := protojson.UnmarshalOptions{DiscardUnknown: false}
	parseErr := func(err error) error {
		// The JSON parser error can quote the input, which holds secrets.
		return usageErr("the integration credentials must be a JSON object with the credential fields of the vendor (for example {\"environment_key\": \"...\"})")
	}
	switch v {
	case sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE:
		m := &sandrunv1.ClaudeCodeCredentials{}
		if err := opts.Unmarshal([]byte(raw), m); err != nil {
			return nil, parseErr(err)
		}
		return m, nil
	case sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR:
		m := &sandrunv1.CursorCredentials{}
		if err := opts.Unmarshal([]byte(raw), m); err != nil {
			return nil, parseErr(err)
		}
		return m, nil
	case sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX:
		m := &sandrunv1.OpenAiCodexCredentials{}
		if err := opts.Unmarshal([]byte(raw), m); err != nil {
			return nil, parseErr(err)
		}
		return m, nil
	case sandrunv1.AgentVendor_AGENT_VENDOR_DEVIN:
		m := &sandrunv1.DevinCredentials{}
		if err := opts.Unmarshal([]byte(raw), m); err != nil {
			return nil, parseErr(err)
		}
		return m, nil
	}
	return nil, usageErr("unknown vendor")
}

func (a *app) integrationCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	f := addIntegrationFlags(fs, true)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	vendor, err := parseEnum("vendor", f.vendor.v, vendorValues)
	if err != nil {
		return err
	}
	if err := f.validateVendorSettings(vendor); err != nil {
		return err
	}
	if f.name.v == "" {
		return usageErr("--name is required")
	}
	// An explicitly empty --credentials-file would otherwise look omitted, so the
	// command would read credentials from standard input instead of failing.
	if f.credentialsFile.set && f.credentialsFile.v == "" {
		return usageErr("--credentials-file requires a nonempty path")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	creds, err := a.readIntegrationCredentials(vendor, f.credentialsFile.v)
	if err != nil {
		return err
	}
	req := &sandrunv1.CreateAgentIntegrationRequest{OrganizationId: org, Vendor: vendor, Name: f.name.v}
	switch s := integrationSettings(vendor, f).(type) {
	case *sandrunv1.ClaudeCodeSettings:
		req.Settings = &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: s}
	case *sandrunv1.CursorSettings:
		req.Settings = &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: s}
	case *sandrunv1.OpenAiCodexSettings:
		req.Settings = &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: s}
	case *sandrunv1.DevinSettings:
		req.Settings = &sandrunv1.CreateAgentIntegrationRequest_Devin{Devin: s}
	}
	switch m := creds.(type) {
	case *sandrunv1.ClaudeCodeCredentials:
		req.Credentials = &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: m}
	case *sandrunv1.CursorCredentials:
		req.Credentials = &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: m}
	case *sandrunv1.OpenAiCodexCredentials:
		req.Credentials = &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: m}
	case *sandrunv1.DevinCredentials:
		req.Credentials = &sandrunv1.CreateAgentIntegrationRequest_DevinCredentials{DevinCredentials: m}
	}
	res, err := c.AgentIntegrations().CreateAgentIntegration(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetIntegration())
}

func (a *app) integrationList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllAgentIntegrations(ctx, &sandrunv1.ListAgentIntegrationsRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, i := range items {
		set := 0
		for _, cs := range i.GetCredentials() {
			if cs.GetCredentialSet() {
				set++
			}
		}
		rows = append(rows, []string{i.GetAgentIntegrationId(), i.GetName(), enumName(i.GetVendor()), fmt.Sprintf("%d/%d", set, len(i.GetCredentials()))})
	}
	return a.printList(&sandrunv1.ListAgentIntegrationsResponse{Integrations: items}, []string{"id", "name", "vendor", "credentials set"}, rows)
}

func (a *app) integrationGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.AgentIntegrations().GetAgentIntegration(ctx, connect.NewRequest(&sandrunv1.GetAgentIntegrationRequest{OrganizationId: org, AgentIntegrationId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetIntegration())
}

func (a *app) integrationUpdate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	f := addIntegrationFlags(fs, false)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	// An explicitly empty --credentials-file would otherwise look omitted, so a
	// name-only update succeeds and the empty value bypasses the exclusion below.
	if f.credentialsFile.set && f.credentialsFile.v == "" {
		return usageErr("--credentials-file requires a nonempty path")
	}
	if f.credentialsFile.set && f.credentialsStdin {
		return usageErr("pass only one of --credentials-file and --credentials-stdin")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	cur, err := c.AgentIntegrations().GetAgentIntegration(ctx, connect.NewRequest(&sandrunv1.GetAgentIntegrationRequest{OrganizationId: org, AgentIntegrationId: rest[0]}))
	if err != nil {
		return err
	}
	vendor := cur.Msg.GetIntegration().GetVendor()
	if err := f.validateVendorSettings(vendor); err != nil {
		return err
	}
	req := &sandrunv1.UpdateAgentIntegrationRequest{OrganizationId: org, AgentIntegrationId: rest[0], UpdateMask: &fieldmaskpb.FieldMask{}}
	if f.name.set {
		req.Name = f.name.v
		req.UpdateMask.Paths = append(req.UpdateMask.Paths, "name")
	}
	if f.poolName.set || f.outpostName.set {
		switch s := integrationSettings(vendor, f).(type) {
		case *sandrunv1.CursorSettings:
			req.Settings = &sandrunv1.UpdateAgentIntegrationRequest_Cursor{Cursor: s}
		case *sandrunv1.DevinSettings:
			req.Settings = &sandrunv1.UpdateAgentIntegrationRequest_Devin{Devin: s}
		default:
			return usageErr("--pool-name applies only to cursor and --outpost-name only to devin")
		}
		req.UpdateMask.Paths = append(req.UpdateMask.Paths, "settings")
	}
	if f.credentialsFile.set || f.credentialsStdin {
		creds, err := a.readIntegrationCredentials(vendor, f.credentialsFile.v)
		if err != nil {
			return err
		}
		switch m := creds.(type) {
		case *sandrunv1.ClaudeCodeCredentials:
			req.Credentials = &sandrunv1.UpdateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: m}
		case *sandrunv1.CursorCredentials:
			req.Credentials = &sandrunv1.UpdateAgentIntegrationRequest_CursorCredentials{CursorCredentials: m}
		case *sandrunv1.OpenAiCodexCredentials:
			req.Credentials = &sandrunv1.UpdateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: m}
		case *sandrunv1.DevinCredentials:
			req.Credentials = &sandrunv1.UpdateAgentIntegrationRequest_DevinCredentials{DevinCredentials: m}
		}
		req.UpdateMask.Paths = append(req.UpdateMask.Paths, "credentials")
	}
	if len(req.UpdateMask.Paths) == 0 {
		return usageErr("nothing to update: pass --name, --pool-name, --outpost-name, --credentials-file or --credentials-stdin")
	}
	res, err := c.AgentIntegrations().UpdateAgentIntegration(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetIntegration())
}

func (a *app) integrationDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	if _, err := c.AgentIntegrations().DeleteAgentIntegration(ctx, connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{OrganizationId: org, AgentIntegrationId: rest[0]})); err != nil {
		return err
	}
	fmt.Fprintf(a.env.Stderr, "Deleted the integration %s.\n", rest[0])
	return nil
}
