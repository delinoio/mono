# @delino/sandcrew-protos

## 0.1.2

### Patch Changes

- d3ce673: Add the Lino assistant runner profile atomically so setup preserves concurrent organization settings changes.

## 0.1.1

### Patch Changes

- 0ac4e51: Confirm accepted SandCrew follow-ups until the bridge starts or drops each message.

## 0.1.0

### Minor Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.

## 0.0.7

### Patch Changes

- afed486: Let session owners pause an idle session immediately. Allow workflow delegates to pause and delete their own sessions and select the owner's session secrets for sessions that allow them.

## 0.0.6

### Patch Changes

- f4f0bcf: Authenticate SandCrew approval inputs and the bridge start configuration. Save a new permission mode only after the bridge confirms the accepted control-plane request.

## 0.0.5

### Patch Changes

- 4e149ff: Restrict Codex sign-in files to personal credentials. Legacy organization sign-in files stay visible and can be deleted or replaced by an organization manager.

## 0.0.4

### Patch Changes

- d230657: Store personal memory, run delegated follow-ups, prepare briefings and accept mobile shares for Lino. Recheck retrieved sources before starting a model session. Keep a slot for conversation while specialists work.
- c80ead8: Allow trusted services to start scoped sessions for one user and enforce read-only sessions from the first turn.

## 0.0.3

### Patch Changes

- 6d7abd0: Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.

## 0.0.2

### Patch Changes

- 63a02f3: Send a `client_request_id` with a new session and with a restart from a transcript, and keep it when you retry the same request, so that the service can recognize the retry.

## 0.0.1

### Patch Changes

- e436065: Add `client_message_id` to `AnswerPermissionRequest` so a retry of an accepted permission answer can be told apart from a second answer to a settled request.
