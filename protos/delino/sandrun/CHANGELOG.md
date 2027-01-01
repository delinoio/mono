# @delino/sandrun-protos

## 0.4.2

### Patch Changes

- 40a5f81: Keep a newly saved runner profile template when a reopened editor changes the guest OS. Ask the administrator to select a source before replacing the template.

## 0.4.1

### Patch Changes

- 0127e51: Report delegated device runner counts and show the SandRun Overview device direct runner counts from the live queue while keeping delegated runner counts.

## 0.4.0

### Minor Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.3.0

### Minor Changes

- 21ebf72: Use `base_image` or `ownsand_template_id` in runner profile update masks. SandRun rejects the oneof name `source`.

### Patch Changes

- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.

## 0.2.3

### Patch Changes

- 268535e: Correct the runner profile queue wait documentation to require a positive duration of at most 24 hours in whole milliseconds.

## 0.2.2

### Patch Changes

- db3ea64: Reword unclear doc comments and an error message of the OwnSand and SandRun SDKs and schemas.

## 0.2.1

### Patch Changes

- 633a42e: Retire vendor-initiated agent sessions. Before upgrading, drain external sessions and remove their profiles and integrations using the previous release. SandCrew continues to use dev sessions and GitHub Actions continues to use self-hosted runners.

## 0.2.0

### Minor Changes

- 41d6959: Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.

## 0.1.0

### Minor Changes

- 01d5dd4: Allow services with the Logto `sandrun:act-for-user` scope to call dev session RPCs and read organizations for the user in `Delino-Acting-User`. Audit events identify the calling service in `actor_client_id`.

## 0.0.3

### Patch Changes

- c1896b7: Document that the `WatchQueue` keepalive interval is an idle interval that request, runner and `snapshot_complete` events restart.
- 27e1756: State in the runner profile field comments that `idle_ttl`, `max_ttl` and `max_queue_wait` must be whole milliseconds.

## 0.0.2

### Patch Changes

- cb314a3: Document that a nonempty `states` filter takes precedence over `include_ended` in `ListRequestsRequest` and `ListRunnersRequest`, and list the open-state defaults of each request.

## 0.0.1

### Patch Changes

- 293ff22: Bind OwnSand unlink confirmation to the selected link. Deploy the API before the console.
- ccf17c4: Rename the tide project to SandRun. The server, console, CLI, SDKs and Connect RPC package (`delino.sandrun.v1`) use the `sandrun` name, the `SANDRUN_` environment variable prefix, the `sandrun_` API key prefix and the `sandrun.delino.io` and `sandrun.api.delino.io` origins.
- 5b70223: Cancel a queued request only when its start-attempt count still matches the count that the user confirmed. A stale confirmation of an earlier attempt no longer cancels a request that returned to the queue.
- 87a21ff: Let users correct their SandRun organization choice during GitHub setup with the original callback. Deploy the API before the console so the console can recognize the mismatch.
