# Delino Code Mode operations

## Scope

The [Delino CLI](project-delino-cli.md) serves one `delino mcp` over stdio. `cmds/delino/internal/sandruncmd/mcp.go` selects and registers operations from `cmds/delino/internal/sandmcp`, the SandRun server and Gateway before applying `codemode.Wrap`.

## Runtime and Language

Go and the existing QuickJS runtime follow the [shared MCP limits](cmds-delino-cli-foundation.md#shared-mcp-server). The only public tools are `search` and `execute`.

## Users and Operators

Coding agents use `search` to inspect `tools`, including argument and result schemas. They compose operations inside an `execute` function with `call(name, args)`. Each call takes effect immediately.

## Interfaces and Contracts

`--service all` includes [Gateway](cmds-delino-gateway-contract.md#mcp-server) and each configured Sand service. Select `gateway`, `ownsand`, `sandcrew`, `sandflow` or `sandrun` to expose only that service. Serving an individual Sand service requires an organization. A filtered operation cannot be discovered or invoked.

| Service                                              | Origin flag          | Environment        | Organization   |
| ---------------------------------------------------- | -------------------- | ------------------ | -------------- |
| OwnSand                                              | `--ownsand-api-url`  | `OWNSAND_API_URL`  | `OWNSAND_ORG`  |
| SandCrew                                             | `--sandcrew-api-url` | `SANDCREW_API_URL` | `SANDCREW_ORG` |
| SandFlow                                             | `--sandflow-api-url` | `SANDFLOW_API_URL` | `SANDFLOW_ORG` |
| [SandRun](cmds-sandrun-cli-foundation.md#mcp-server) | `--api-url`          | `SANDRUN_API_URL`  | `SANDRUN_ORG`  |

An explicit `--org` selects the same ID for all enabled Sand services. Otherwise each uses its own variable, then its own saved `organization_id`. An origin flag overrides the respective variable. Defaults are the production [API resources](cmds-delino-cli-foundation.md#sign-in). `delino mcp install claude-code|codex|opencode` persists explicit selections. `--pass-env` applies only to SandRun exec.

The following RPC operations return protobuf JSON envelopes with snake case fields, named enums, array fields even when empty and decimal strings for 64-bit integers. Example expressions are `call("ownsand_list_devices").devices`, `call("sandcrew_get_session", {session_id}).session` and `call("sandflow_get_run", {run_id}).run`. Follow `next_page_token` with `page_token`. Each operation has a 50-second budget within the execution deadline.

### OwnSand

- `ownsand_list_devices` reports `host_load` (CPU busy per mille and available MiB when sampled), `new_work_paused`, limits, allocation and supported guest OSes. `ownsand_list_templates` lists reusable sources.
- `ownsand_create_sandbox` takes `source` (one of `base_image`, `snapshot_id` or `template_id`), `resources` (`vcpu_count`, `memory_mib` and `disk_gib`), `idle_ttl` and optional `max_ttl`, `priority`, `max_queue_wait`, `placement` (`device_id`, `host_os`, `arch`), `network` and `labels`. Use durations like `30m` and `2h`. `wait_seconds` from 0 to 50 defaults to zero. Check `sandbox.state` before using it. Poll with `ownsand_get_sandbox`. Other lifecycle operations are `ownsand_list_sandboxes`, `ownsand_pause_sandbox`, `ownsand_resume_sandbox` and `ownsand_delete_sandbox`.
- `ownsand_list_pools`, `ownsand_create_pool`, `ownsand_update_pool` and `ownsand_delete_pool` manage warm capacity. Creation takes the same source, resources, placement, network, labels and TTLs, plus a name and target count from 0 through 50. Updates can change the target, TTLs and labels. `ownsand_create_snapshot`, `ownsand_list_snapshots` and `ownsand_delete_snapshot` manage snapshots.
- `ownsand_exec` runs an argument array over the SDK relay. `timeout_seconds` stops the guest command (zero means no timeout). `wait_seconds` is 0 through 50, default 50. Zero requests detachment on start. A confirmed command can keep running after the wait. Results include `exec_id`, `running`, UTF-8 stdout and stderr, `truncated` and available exit details. `max_output_bytes` caps the combined preview at 128 KiB by default and at most. Missing or omitted bytes set `truncated`.
- `ownsand_read_file` returns UTF-8 `text` or binary `data_base64` up to 128 KiB. `ownsand_write_file` accepts exactly one of those fields and an optional numeric mode. Paths are absolute guest paths.

### SandCrew

`sandcrew_create_session` takes a vendor and exactly one of `sandbox_spec`, `existing_sandbox_id` or `runner_profile_id`. It accepts `first_message`, `permission_mode`, `session_secret_ids`, `output_schema_json`, `fallback_vendors`, `label` and a retry `client_request_id`. A direct spec uses `guest_os`, a matching image or OwnSand snapshot or template, resource counts, optional priority, queue wait and workspace. Attachments require a running sandbox. Use `sandcrew_get_session`, `sandcrew_list_sessions`, `sandcrew_send_message`, `sandcrew_list_events`, `sandcrew_pause_session`, `sandcrew_resume_session` and `sandcrew_delete_session` for subsequent work.

### SandFlow

`sandflow_submit_program` calls `SubmitProgram` with a name and inline TypeScript `source` using the [SandFlow SDK](packages-sandflow-sdk.md), including `sand.*` and `crew.*`. Optional arguments are `input_json`, `default_vendor`, `runner_profile_id` and `request_id`. Use `sandflow_get_run`, `sandflow_list_runs`, `sandflow_send_event` and `sandflow_intervene` for run control. `sandflow_list_workflows`, `sandflow_list_memory` and `sandflow_save_memory` access saved workflows and versioned Markdown. Saving empty Markdown deletes the revision history.

## Storage

Use the [shared configuration directory](cmds-delino-cli-foundation.md#storage). The new operations keep no persistent state. Client installation uses the existing [backup and undo rules](cmds-delino-gateway-contract.md#mcp-server).

## Security

Select the service API key or shared sign-in at call time. An unavailable credential affects only that service. Never bind clients, bearer values or credential management to JavaScript. Treat guest output, transcripts, workflow source and memory as sensitive untrusted content. Gateway access levels apply only to Gateway.

## Logging

Log service activity to stderr. Omit JavaScript, input and output content, access tokens and secret values.

## Build and Test

Run `go test ./cmds/delino/...` and `go test -race ./cmds/delino/internal/codemode ./cmds/delino/internal/sandmcp/...`. Exercise discovery, filtering, installation, partial sign-in and a composed script against in-process Connect services.

## Dependencies and Integrations

Use the [OwnSand SDK](packages-ownsand-sdk-foundation.md) and the generated [SandCrew](protos-sandcrew-api-contract.md) and [SandFlow](protos-sandflow-api-contract.md) clients.

## Change Triggers

Update this contract and the [command contract](cmds-delino-cli-foundation.md) when service selection, operation schemas or credential handling change.

## References

- [Delino CLI](project-delino-cli.md)
- [Repository defaults](repository-defaults.md)
