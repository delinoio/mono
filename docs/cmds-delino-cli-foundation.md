# cmds-delino-cli foundation contract

## Scope

This contract owns the shared parts of the `delino` command, component `delino-cli` of [`delino-cli`](project-delino-cli.md), at `cmds/delino/`:

- `cmds/delino/main.go`: process entry point, interrupts and output streams.
- `cmds/delino/internal/cli`: shared commands and the selection of a service.
- `cmds/delino/internal/signin`: the sign-in and the access tokens of the services.
- `cmds/delino/internal/protoview`: the values that the service commands print from protobuf messages: JSON field names, the `key: value` pairs of text mode, enum names and times.
- `cmds/delino/internal/term`: colors, escaping of untrusted text, the log format and the Unicode list of emoji variation bases that the text tables use to measure cells.
- `cmds/delino/internal/sandcrewcmd` and `cmds/delino/internal/sandflowcmd`: session and workflow commands. They share flags and output in `sandcmd` and authenticated Connect clients and request types in `sandapi`.
- `cmds/delino/internal/version`: the release version.

The credential file is in `cmds/internal/credstore` and the Logto device flow is in `internal/logto`. The command uses Apache-2.0 and must not import code from `servers/`.

## Runtime and Language

- Go in the root module, without cgo.
- Targets: Linux, macOS and Windows on `amd64` and `arm64`.
- Release builds set `github.com/delinoio/mono/cmds/delino/internal/version.Version`. Other builds report `dev`.
- Release: `deploy.yml` releases the command as the `github-release` deployable `delino-cli` (`cmds/delino/package.json`, a release-only workspace package without scripts) when a pending changeset selects it, according to the [workflow contract](repository-workflow-contract.md#binary-releases). The GitHub Release `delino-cli@<version>` holds `delino-<GOOS>-<GOARCH>` (`.exe` on Windows) for all six targets, with the root `LICENSE-APACHE` and `NOTICE`, `LICENSE-QUICKJS`, `GO-LICENSE`, `THIRD-PARTY-LICENSES.txt` and `SHA256SUMS`. The darwin executables carry a Developer ID signature with the hardened runtime (identifier `io.delino.delino`, no entitlements) and are notarized. No package repository publishes the command yet.

## Users and Operators

- People who use the hosted Delino services from a terminal.
- Programs and CI jobs that use an API key of a service.

## Interfaces and Contracts

### Services

| Service    | Contract                                           |
| ---------- | -------------------------------------------------- |
| `ownsand`  | [OwnSand commands](cmds-ownsand-cli-foundation.md) |
| `sandrun`  | [SandRun commands](cmds-sandrun-cli-foundation.md) |
| `sandcrew` | [Agent sessions](#sandcrew-commands)               |
| `sandflow` | [Workflows and runs](#sandflow-commands)           |

### Commands

| Command          | Purpose                                             |
| ---------------- | --------------------------------------------------- |
| `delino login`   | Sign in once for every service.                     |
| `delino logout`  | Delete the stored sign-in and revoke it.            |
| `delino whoami`  | Show the stored sign-in. It sends no request.       |
| `delino version` | Print the version. `delino --version` is a synonym. |
| `delino help`    | Print the usage. `-h` and `--help` are synonyms.    |

- The shared commands take no operands. They accept `--output text|json`, `--no-color`, `--verbose` and `--help` after the command name.
- `delino <service> ...` passes all later arguments to the service. The contract of the service owns its flags, commands and exit statuses.
- Exit statuses of the shared commands: `0` for success, `1` for a failure, `2` for a usage error and `130` after an interrupt.
- Results go to standard output. Prompts, warnings and errors go to standard error. A failed write of a result exits with `1`.
- `--no-color` and a non-empty `NO_COLOR` turn color off. An empty `NO_COLOR` counts as unset.
- Text output escapes control characters and other non-printable characters of every value that a server or the user supplied.
- The first interrupt cancels the command. A second interrupt ends the process.

### SandCrew and SandFlow flags

Both groups accept `--org`, `--api-url`, `--output text|json`, `--no-color`, `--verbose` and `--help` before the command or among its arguments. The shared exit statuses apply. Use `SANDCREW_ORG` or `SANDFLOW_ORG` for an organization and `SANDCREW_API_URL` or `SANDFLOW_API_URL` for the HTTP or HTTPS origin. Explicit flags take precedence. The service resource below is the default origin. Each service reads its own saved `organization_id` in `<configuration directory>/<service>/config.json` when both organization overrides are absent. Send the selected `Delino-Organization-Id` on each organization request. Never follow redirects with credentials.

- Text mode escapes keys and values and shows lists as tables or indexed records. JSON mode uses protobuf field names, prints a single record or a page with its cursor, and prints one record per line for watches. Use `--page-token` to continue a paginated list.
- Both groups support `api-key create --name NAME [--expires-in 30d]`, `api-key list` and `api-key revoke ID`. Use a Logto user for key administration. In text mode, only the new secret goes to stdout and metadata goes to stderr. JSON mode prints one object containing the metadata and `secret`.
- File and stdin inputs are limited to 1 MiB before service-specific limits. Reads can be interrupted. Commands that accept a retry ID generate a lowercase UUID v7 when omitted. Reuse an ID only for retries of identical input.

### SandCrew commands

The [SandCrew API](protos-sandcrew-api-contract.md) owns the session and credential rules.

- `org list` ignores organization selection. `credential list` and `secret list` show metadata. Use `credential delete ID` and `secret delete ID` to remove entries. Use `credential set --vendor V [--scope user|organization] [--kind api-key|claude-oauth-token|codex-auth-json]` or `secret set --name NAME`. The defaults are user scope and API key. Read private values from stdin (remove a final line ending) or `--value-file PATH` (preserve file bytes). Never take the value as an argument or repeat it in output, logs or diagnostics.
- `session create --vendor V --os linux|macos|windows --vcpu N --memory MiB --disk GiB` creates a direct OwnSand executor. Choose a matching `--image` (default guest OS), `--snapshot ID` or `--template ID`. Optional flags are `--priority low|normal|high`, `--max-queue-wait DURATION` and `--workspace PATH`. For legacy sessions use `--profile ID` alone as the executor selection.
- `session attach SANDBOX-ID --vendor V` passes `existing_sandbox_id` for a running sandbox, with an optional `--workspace PATH`. SandCrew does not own that sandbox.
- Both take `--message TEXT` or stdin, `--label`, `--client-request-id`, `--permission-mode auto-approve|ask|read-only`, `--output-schema-file PATH`, repeatable `--secret ID` and `--fallback-vendor V`. Vendors are `claude-code` and `openai-codex`. A fallback must differ from the primary. Read-only sessions cannot use secrets.
- `session list` lists sessions. `session get|pause|resume|delete ID` acts on one. `session send ID` accepts `--message` or stdin and `--client-message-id`. `session events ID` reads a transcript page with `--after-sequence` and `--page-size`.

### SandFlow commands

The [SandFlow API](protos-sandflow-api-contract.md) owns workflow revisions and run state.

- `workflow list` and `workflow save --name NAME` list and save definitions. Supply source through `--file PATH` or stdin. Use `--mode typescript|goal`, `--vendor`, `--profile`, `--constraints`, `--allow-delegation`, `--event-name` and `--interval-seconds` as needed. Updates require `--workflow-id` and the current `--revision`.
- `run submit --name NAME` calls `SubmitProgram` directly with TypeScript from `--file PATH` or stdin, optional `--vendor` and `--profile`. `--wait` follows the returned run with `WatchRun`. `run start WORKFLOW-ID` starts a saved workflow with an optional `--event-name`. Both accept `--input-json` and `--request-id`.
- `run list WORKFLOW-ID` lists runs. `run get RUN-ID` reads one. `run watch RUN-ID` reports histories, ignores keepalives, reconnects after stream rotation and stops on success or cancellation.
- `run event RUN-ID --name NAME --value-json JSON` optionally targets `--step-id`. `run intervene RUN-ID --action retry|approve|reject|event|resolve|cancel` takes `--step-id` except for cancellation and `--value-json` for event or resolution. `run cancel RUN-ID` sends the cancel action.
- `memory list WORKFLOW-ID [--query TEXT]` searches revisions. `memory save WORKFLOW-ID [--revision N]` reads Markdown from `--file PATH` or stdin. Revision zero starts a history. Saving empty Markdown deletes the revision history.

### Shared MCP server

`delino mcp` serves one client over stdio. It replaces both product-specific commands. Only `search` and `execute` appear in the tool list. Direct calls to individual operations fail. Both tools take one `code` string containing a JavaScript function expression, including an async arrow function. Only the returned JSON reaches the client. Arrays, scalars and null are wrapped in an object under `value`. Use BigInt for integers outside the safe JavaScript range.

- `search` has a local `tools` array of available operation definitions, including their input and output schemas. It cannot call operations.
- `execute` has `call(name, args = {})`, which runs an operation synchronously and returns its result or throws. An execution can combine up to 32 calls. An error leaves earlier effects in place. A confirmation preview goes directly to the client and prevents further operations in that execution. A form response can resume only the pending operation, once, in the same session within ten minutes. The server keeps up to 16 pending forms.
- The default `--service all` enables [Gateway](cmds-delino-gateway-contract.md#mcp-server) at `--allow read` and each Sand service with a selected organization. The [Code Mode operations contract](cmds-delino-mcp-foundation.md) defines service filters, origins and organization selection. Credentials and authority stay separate. Gateway access levels do not limit Sand operations, including guest commands and [SandRun local file transfers](cmds-sandrun-cli-foundation.md#mcp-server).
- `delino mcp install claude-code|codex|opencode` registers a single `delino` entry. It records the executable path, service and target flags and the names of forwarded variables. It stores no credential. The [operator setup rules](cmds-delino-gateway-contract.md#mcp-server) cover backups, preview and undo. Replace manually configured product entries when switching.
- `cmds/delino/internal/codemode` runs each request in a fresh JavaScript interpreter with dynamic code generation disabled. It exposes no direct host filesystem, environment, network or standard stream access. Limit the server to four concurrent evaluations, 32 MiB of JavaScript heap each, 64 KiB of source, 1 MiB per operation input, operation result and script result, 3 seconds for search and 55 seconds for execution. The caller can cancel earlier. Only explicitly registered operations can access external services. Logs never contain the program or its output.

### Sign-in

- `delino login` uses the Logto device authorization flow. The program is one Logto native application with device flow and `offline_access`.
- One sign-in requests every service of this table. The [access token of a service](repository-auth-contract.md#token-validation) is valid for that service only.

| Service    | API resource                     | Scope          | Variable that replaces the sign-in |
| ---------- | -------------------------------- | -------------- | ---------------------------------- |
| `ownsand`  | `https://ownsand.api.delino.io`  | `ownsand:use`  | `OWNSAND_API_KEY`                  |
| `sandrun`  | `https://sandrun.api.delino.io`  | `sandrun:use`  | `SANDRUN_API_KEY`                  |
| `sandcrew` | `https://sandcrew.api.delino.io` | `sandcrew:use` | `SANDCREW_API_KEY`                 |
| `sandflow` | `https://sandflow.api.delino.io` | `sandflow:use` | `SANDFLOW_API_KEY`                 |

- An interrupt before `delino login` writes `credentials.json` keeps the previous sign-in, removes the new keychain entry and exits with `130`. When the keychain has not answered, the command first waits up to 5 seconds for it. An entry that the keychain stores after the process ended can stay. The command does not revoke its new token: Logto uses one grant for all sign-ins of a browser session to the application, so a revocation could also end the previous sign-in. When a credential save ends after its replacement may have committed, the command reconciles the stored generation and keeps the keychain entry that the stored sign-in references.
- Logto issues an access token only for a resource that the device authorization named. When a release adds a service, a stored sign-in does not cover it. The commands of that service then tell the user to run `delino login` again; the other services keep working.
- `DELINO_LOGTO_ENDPOINT` and `DELINO_LOGTO_APP_ID` select the tenant and the application. The program has no built-in values, because the shared tenant has no registered application for it yet. Before a release that offers the sign-in, register the application, assign the scopes of the table and record its ID here.
- The stored sign-in records its tenant and application. When one of the variables names another value, a command fails before it sends a request.

#### Logto client rules

- `delino login` sends `POST <endpoint>/oidc/device/auth` with the application ID, the scopes `openid offline_access` plus the scope of each service, and one `resource` parameter for each API resource. It polls `POST <endpoint>/oidc/token` with the device code grant at least every 5 seconds, and longer after `slow_down`. A timeout while the connection to the endpoint is established (the TCP connection and, for an HTTPS endpoint, the TLS handshake, each limited to 10 seconds for the default HTTP client, whose whole request timeout is 30 seconds) doubles the interval for every later poll, as [RFC 8628 section 3.5](https://datatracker.ietf.org/doc/html/rfc8628#section-3.5) requires. A refused connection, a response timeout and any other transport failure end the login. The polling ends at `access_denied`, `expired_token` or the device code expiry.
- The device code expiry is a local deadline of `expires_in` seconds after the device authorization response (10 minutes when `expires_in` is not positive). It bounds the wait between polls and every token request: the CLI starts no token request at or after the deadline, also not after `slow_down` has moved the next poll past it, cancels a token request that is still pending at the deadline, and then ends the login with the expiry error. Cancellation of the command or an earlier deadline of the command context ends the login with that cancellation, not with the expiry error.
- A failed write of the sign-in instructions (the verification URL and the user code) to standard error exits with status `1` and the write error before the CLI sends any token request, because the user cannot finish a sign-in that they never saw.
- Login rejects a device authorization response with an `expires_in` or `interval` above 9,223,372,036 seconds. It names the field without quoting response contents, showing sign-in instructions, or sending a token request. A missing or nonpositive `interval` uses the five-second polling minimum.
- Login checks the command context and device code expiry after processing each poll response. If either has ended the poll, login discards the response and returns the caller cancellation, caller deadline, or device code expiry error in that order.
- `DELINO_LOGTO_ENDPOINT` requires an HTTP or HTTPS tenant URL with a hostname. The URL can include a port number up to 65535, a path prefix, or a trailing slash. Login rejects a missing hostname, a query, a fragment, or a port number above 65535 before sending any request to Logto. A query or fragment delimiter (`?` or `#`) is invalid even without a value. The error omits the configured URL.
- Logto device authorization, token polling, and refresh follow redirects only when every destination has the scheme, normalized hostname, and effective port of the configured tenant. The CLI stops a redirect that changes the origin before sending a request to the destination. The error omits the destination and request data. Same-origin redirects use the standard HTTP redirect limit. A caller redirect policy that returns `http.ErrUseLastResponse` keeps the redirect response, and the CLI reports it as an HTTP status error; the origin and limit checks still run first.
- The CLI decodes Logto response bodies up to and including 1 MiB. For larger bodies, it reports a fixed invalid-response message for successful HTTP statuses and the numeric HTTP status for all other replies.
- For Logto OAuth errors during device authorization, token polling and refresh, the CLI reports a fixed message for a recognized code. Unknown codes, missing codes and malformed OAuth error bodies use the numeric HTTP status. Diagnostics omit free-form text from the response.
- During a refresh, the CLI rejects resource token responses whose `expires_in` falls outside −9,223,372,036 to 9,223,372,036 whole seconds. The error names `expires_in` and omits all response values. The CLI discards the rejected response and leaves the credential file as it was. Omitted and zero lifetimes produce an expiry at the time the CLI processes the response.

### Access tokens

Logto rotates the refresh token on each use. When a spent refresh token returns, Logto revokes the whole sign-in, for every service. Only one process at a time therefore spends the refresh token:

- A command uses the stored access token of its service until one minute before its expiry.
- To get a new one, it takes the refresh lock, reads the stored sign-in again and uses an access token that another command stored meanwhile. Otherwise it sends the refresh token, writes the rotated token with the new access token to a private pending publication file in the credential store directory, and tries to publish it under the store lock.
- The wait for the lock ends at the cancellation or the deadline of the command, or after 60 seconds. The immediate publication attempt is bounded by the command deadline too: pending-publication reads, credential reads during publication recovery, staging and syncing the credential replacement, and the final replacement with its failure cleanup stop at the deadline. A publication or stage that cannot finish within the deadline stays for a later command; an abandoned stage removes its temporary file when it finishes, and an abandoned replacement cannot publish over a newer generation. A later command removes an abandoned credential staging file while it holds the store lock, reconciles the destination's registered replacement turns against the filesystem including stages absent from the scan, releases a turn when its stage is removed or absent, and leaves the live or deferred stage of another holder alone. On Windows, staging handles share delete and a stage that an older handle keeps open is left for a later recovery instead of blocking later writes; ordinary writes continue past a deferred stage, while logout reports incomplete cleanup when a stage remains. A direct credential save also bounds its wait for a destination turn. A pending publication whose name matches `pending-*.json` and is not a regular file fails the scan without blocking it, including a directory. Obsolete keychain cleanup after a refresh runs in the background, deduplicates in-flight deletions per entry, and keeps its pending publication until the cleanup succeeds, so a stalled keychain does not consume the refresh deadline; logout still waits for pending cleanup within its deadline and reports an incomplete logout when it cannot finish.
- A command that is canceled during the token request returns at once. The request still finishes, for at most 30 seconds, and the process waits up to 10 seconds for its rotated credential to reach a pending publication before it exits. It does not wait for the later publication cleanup once the rotated credential is in a pending publication. The process exit decision and the start of a refresh are synchronized: after the process decides that it can exit, a token request that has not spent its refresh token does not start a refresh.
- A pending publication replaces the credential file only when the stored sign-in still has the same session and the refresh token generation that its refresh spent. The generation includes a publication identity written for each refresh result, so a refresh that keeps the same refresh token still stores its new access token. When the sign-in was removed or replaced, or already holds another refresh token, the pending publication is discarded and the stored state stays. When the stored sign-in already holds the result of a pending publication, for example after a process ended before it removed the pending file, the later command removes the pending file and keeps the keychain entry that the stored sign-in references. The command deletes a keychain entry of a superseded or discarded publication only when the stored sign-in does not reference it. If keychain or pending-file cleanup fails after the publication succeeds, the pending file stays for a later command to retry, and refresh and login continue with the stored sign-in; logout reports the cleanup failure as an incomplete logout.
- A later command publishes pending publications under the store lock before it refreshes or changes the stored sign-in. A bounded wait, such as `delino sandrun session wait --timeout` or `delino sandrun session create --wait`, sends no request with an unpublished credential. When the store wait limit expires before the command deadline, the command keeps the pending publication and retries its publication until the command deadline; when the store lock is still held at the command deadline, the pending publication stays for a later command.
- When another command signed out or signed in again, a running command does not use its old tokens, even when they are still valid. It therefore reads the stored sign-in again each time it needs an access token. It reports the change and tells the user what to do. When a refresh result is discarded because the stored sign-in changed or was removed, the command does not use that result's access token: it continues with the stored sign-in when the session is the same, or fails with the removed or replaced session. When immediate publication fails or is deferred outside a bounded wait, the command still confirms the stored session and generation before it returns the refreshed token; a removed or replaced session fails with the corresponding error.

- `delino logout` takes the same lock, reads the refresh token, deletes the stored sign-in and then revokes it. Without a stored sign-in, it succeeds and sends no revocation, recovers abandoned credential staging files when the credential directory exists, and removes any pending publication and its unreferenced keychain entries. If pending or stage cleanup cannot finish, including a Windows staging file another handle keeps open without delete sharing, logout fails and says that the logout is not complete, keeps the pending publication or stage for a later logout to retry, and does not report success. Incomplete pending cleanup also fails a logout with a stored sign-in before it deletes the sign-in.

- When Logto does not confirm a revocation that the command sent, the command prints a warning and succeeds. The warning never reports a revocation that the command did not send.
- When the keychain cannot be read (for example, it is locked or does not answer in 20 seconds), the command keeps the stored sign-in and sends no revocation. It fails and says that the logout is not complete. A later `delino logout` can then revoke the token. To remove the sign-in without a revocation, delete `credentials.json`. A credential file that cannot be read also stays, with the same kind of failure.
- When there is no token to revoke, the command deletes the credential file, sends no revocation, fails and says that the logout is not complete. This applies when the keychain answers that it holds no token for the sign-in and when the credential file is not valid. In the second case the message also tells the user to delete a keychain entry that can remain.
- An interrupt before the deletion keeps the stored sign-in. An interrupt during the revocation prints the warning and exits with `130`. An interrupt after the deletion and before the request, for example while the keychain waits to delete the entry, says that no revocation was sent and exits with `130`.
- When the keychain does not delete the entry of the refresh token, the command still sends the revocation. It then fails and tells the user to delete the entry.

An access token stays valid until it expires.

## Storage

- Configuration directory: `<user configuration directory>/delino`, or `DELINO_CONFIG_DIR`.
- `credentials.json` holds the session ID, the tenant, the application, the user ID, the covered resources and the access tokens. `credentials.lock` and `refresh.lock` hold no secret.
- A successful token refresh writes its replacement to a private `pending-*.json` file in the same directory before it publishes it. The file has the same owner-only permissions as `credentials.json` and holds no refresh token when the keychain stores it. A later command publishes or discards it under the store lock and removes it.
- The refresh token is in the OS keychain (macOS Keychain, Windows Credential Manager or the Linux Secret Service) under the service `delino`. Each write uses a new random entry name and then deletes the previous entry. Deleting an abandoned obsolete entry does not block reading or storing a different active entry, so a stalled cleanup does not stop the next refresh; cleanup after a refresh runs in the background and the pending publication keeps the obsolete name until the cleanup succeeds. When the keychain is missing, refuses the entry or does not answer in 20 seconds, the refresh token stays in `credentials.json` and `delino login` says so. `DELINO_LOGIN_STORE=file` selects the file directly, for a host where the keychain is locked.
- A service keeps its own settings in a subdirectory with its service name.

### Credential file rules

- Only the user can read the file. The CLI writes it atomically through a temporary file in the same directory that it restricts before it writes the tokens: mode `0600` in a `0700` directory on Linux and macOS, and on Windows a protected DACL that grants access only to the current user's SID (`golang.org/x/sys/windows`), which removes inherited entries.
- On Windows, the rename that replaces the file fails while another program (for example an antivirus scanner) holds the file open for a short time, so the CLI retries the rename for up to 2 seconds while it fails with access denied or a sharing violation. Credential reads also retry a Windows sharing violation every 10 milliseconds for up to 2 seconds, then return the last error. Reads return a missing-file or other error without retrying.
- For the same reason, `logout` retries the deletion of the file on Windows every 10 milliseconds for up to 2 seconds while it fails with access denied or a sharing violation. It treats a file that is already absent as success and returns any other error at once. When the file stays blocked, `logout` fails with the error of the last attempt and keeps the credentials, so a later `logout` can succeed. Linux and macOS delete the file with a single attempt.
- Every change of the file runs under a cross-process lock, an advisory OS file lock on `credentials.lock` (`flock` on Linux and macOS, `LockFileEx` on Windows). The lock file stays in place. It is never held during a network request, and a wait for it ends with an error after 30 seconds. The refresh lock on `refresh.lock` is a separate lock of the same kind, and a program takes it before the store lock.
- On Linux and macOS, a lock file has mode `0600` even if the process umask removes owner access on creation. If an owner-owned regular lock file in the private store directory has lost owner read or write permission, the CLI restores those permissions on the existing file. The inode stays the same, so a process holding the lock continues to exclude other processes.
- On Windows, a credential read that finishes in time holds the store lock until it closes the file. A concurrent save or logout waits for the read to finish before it attempts to replace or remove the file. A read leaves a missing configuration directory absent.
- A read of the stored credentials ends at the cancellation or deadline of the command or at the 30-second store wait limit, whichever comes first, so a held store lock does not keep a command pending after an interrupt. On Linux and macOS, a pending filesystem read does not keep it pending either: the CLI stops waiting for the read and discards its later result. On Windows, a read of the credential file during a store-lock operation cancels a pending overlapped read at the deadline; the caller stops waiting and releases the store lock even if the driver delays the cancellation completion. The read goroutine keeps the handle until it returns and closes it then, and a later replacement retries a sharing violation while that handle closes.
- The Windows ACL and lock path are compiled and vetted but not verified on a Windows host.

## Security

- Tokens and device codes never appear in output, errors or logs.
- The refresh token goes only to the tenant that issued it.
- Secrets never come from command-line arguments, because other local users can read them.

## Logging

`--verbose` writes `log/slog` records to standard error, one escaped line for each record. The MCP server always logs to standard error. Other shared commands write no records without this flag.

## Build and Test

- `go test ./cmds/delino/... ./cmds/internal/... ./internal/logto`.
- `GOOS=darwin go vet ./cmds/delino/...` and `GOOS=windows go vet ./cmds/delino/...`.
- `cmds/delino/internal/signin/signintest` is a fake tenant with the rotation and revocation rules of Logto. A test of a token change uses it.

## Dependencies and Integrations

- Shared MCP uses the Go MCP SDK, `github.com/go-quickjs/go-quickjs` (MIT) and its internationalization dependency `github.com/go-quickjs/go-intl` (Unicode-3.0). The interpreter works without cgo, executable memory or a system JavaScript runtime, including under the macOS hardened runtime.

- `internal/logto`, `cmds/internal/credstore` and `github.com/zalando/go-keyring` (MIT) for the OS keychain.
- Logto: [device flow](https://docs.logto.io/quick-starts/device-flow).

## Change Triggers

- Update this contract with a change of a shared command, the sign-in, the storage or the distribution.
- Update the service table, `signin.Services` and the Logto application together when a service joins.
- Update the [authentication contract](repository-auth-contract.md) when a credential of the program changes.

## References

- [Project index](project-delino-cli.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Development and CI](repository-workflow-contract.md)
