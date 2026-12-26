# @servers/sandcrew-api

## 0.1.2

### Patch Changes

- e31a434: Keep the error text of the agent out of the start failure event and log. The message now holds only the JSON-RPC error code or the failure class.
- a6225e5: Deploy Accounts, Gateway Cloud, SandRun and SandCrew on Fly.io in Ashburn while keeping OwnSand and its relay on the existing server. Preserve existing public API domains.
- 4e92a5e: Do not write an ACP request or notification that reaches the writer after the connection closed. The call now reports the closed connection.
- 7e36d75: Finish a database commit that already started when its caller is canceled, so that a session change keeps its log record, its metrics and its push notification.
- bf65472: Release a lease that was acquired while the instance stopped, so that the next instance does not wait for it to expire before it runs the background work.
- dcae799: Do not announce a final credential update when the credential file is empty or holds an incomplete JSON object after the agent ends.

## 0.1.1

### Patch Changes

- 48be7d4: Move the public Go packages of BYOA to `github.com/delinoio/mono/go/byoa`. The import path `github.com/delinoio/mono/oss/byoa` no longer exists. Go programs that import `agent`, `codex`, `claude`, `acp` or `serve` must change the path. The exported API and the `byoa` command stay the same.
- e18b9b1: Keep the files of a SandCrew session out of Git staging when the session workspace is inside a Git worktree.
- cbd9ebd: Share the BYOA ACP client and approval policy with SandCrew guests. Use BYOA to limit unchanged context in restart diffs.
- 6d7abd0: Adding a session secret no longer replaces an existing secret with the same name when the settings page shows an older list. The console now reports that the name is in use.
- da8f941: Do not replace or create the cached Node.js runtime when the install is canceled or times out before the publication starts.

## 0.1.0

### Minor Changes

- 8507be3: Add the complete SandCrew control plane: the public organization, credential, session and notification services, durable session creation, the event collector with guest log recovery, pause and resume, transcripts, credential refresh, membership reconciliation and Web Push triggers.
- 63c3520: Add the SandCrew control plane foundation, including durable storage, encrypted credentials, transcript uploads, notifications and the bridge distribution.
