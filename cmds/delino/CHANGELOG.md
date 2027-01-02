# delino-cli

## 0.4.2

### Patch Changes

- 68c3b59: Use the standard library to sort subcommand names.
- 04f2186: Serialize client setup commits and undo so a failed setup cannot remove the key, undo record or backup from a concurrent setup.
- 827e6b3: Reject environment proxies for cleartext HTTP/2 OwnSand API and relay requests. Report how to configure a direct connection or use HTTPS.
- a76a9dc: Copy the input of a `delino sandrun` output write before it runs in the background, so an abandoned write does not retain or read a caller buffer that the caller reuses after Write returns.
- 330fc9f: Exit with status `130` and print a resume command when an interrupt ends a blocked final JSON status line or a blocked replacement record for pending decoder bytes in `delino sandrun session exec` or `delino sandrun session attach`.
- 11d5674: Exit with status 130 when an interrupt cancels the initial stored sign-in lookup for `delino sandrun session exec`. Report that the command did not start and include the cancellation cause in text and JSON modes.

## 0.4.1

### Patch Changes

- 6dcc566: Sign in to SandCrew and SandFlow with Delino, manage sessions and workflows from the CLI, and compose OwnSand, SandCrew and SandFlow operations in Code Mode.
- 84567c8: Show live host load and let callers queue sandbox creation by priority when capacity is temporarily unavailable. Allow configured SandCrew and SandFlow services to act for users on ordinary organization resources.
- 41986f5: Manage OwnSand warm pools from the CLI or SDKs. Matching sandbox requests can take a running VM with fresh deadlines. Idle capacity yields to ordinary workloads.
- a9b7fce: Queue GitHub Actions runners on OwnSand with their request priority and show live CPU, available memory and paused admission in `delino sandrun status`. Existing SandRun dev sessions and MCP clients remain supported during deprecation.

## 0.4.0

### Minor Changes

- ab9b0b4: Replace the separate SandRun and Gateway MCP servers with `delino mcp`. Register one client entry and use `search` and `execute` to discover and combine operations in JavaScript. Remove old manual entries when upgrading.

### Patch Changes

- 7422914: Remove the mention of credential file flags from `delino sandrun help`. The SandRun commands have no such flags.
- 0bfdb59: Tell OwnSand users to link a billing account in Delino Accounts, not in the organization settings.

## 0.3.0

### Minor Changes

- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

## 0.2.0

### Minor Changes

- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

- 5a3a624: SandRun sync treats a manifest without validated paths as empty. It uploads the selected files again and never uses that manifest to delete guest files.

### Patch Changes

- 8e550aa: Reject empty network and placement flags for `delino ownsand sandbox create` and an empty timeout flag for `delino ownsand sandbox exec`.
- 21ebf72: Use `base_image` or `ownsand_template_id` in runner profile update masks. SandRun rejects the oneof name `source`.
- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.
- 14007c8: Reject malformed SandRun guest sync results without allocating a slice for every separator.

## 0.1.8

### Patch Changes

- 7837d78: Bound SandRun sync marker retention to sent paths.
- 999a063: Disable Git filesystem monitoring when SandRun sync scans a local checkout.
- 169e4ec: Open nested worktree gitfiles without blocking when a regular file is swapped for a FIFO.
- e7c4464: Report an interrupt during `login` as an interrupt. An interrupt that arrived while the CLI checked a poll response could end the sign-in with a message that the device code expired.
- 046d2b2: Restrict the initial mode of OwnSand download temporary files to the destination's owner read and write bits when replacing a file on Linux or macOS.
- 961d6f3: Prevent concurrent SandRun MCP syncs for the same dev session and return the active transfer ID when a retry arrives before the sync ends.
- ddc2b56: Keep files under case aliases of skipped directories out of SandRun sync uploads to macOS and Windows guests.
- d73d7e0: Reword the OwnSand error for a peer-to-peer stream whose reader fell behind.

## 0.1.7

### Patch Changes

- 1fc9b9e: Exit with status 1 and report `short write` when standard output takes fewer bytes of a one-time secret than given without an error, in text mode.
- 1fc9b9e: List every action that OwnSand rejects while an organization is suspended in the `billing status` note, instead of only exec and file operations.
- f2dc2ed: Keep the sign-in and report an incomplete logout when `delino logout` cannot read the OS keychain or the credential file, and report an unconfirmed revocation only after a revocation request was sent.
- c612230: Show each request once in `delino sandrun request list` when a request ends while the pages are read.
- 90fa76d: Exit with status 0 when `delino sandrun mcp` abandons the only pending response because the client closed standard input and stopped reading standard output.
- 90fa76d: Keep `delino sandrun mcp` responses whole when the client closes standard input and then reads standard output slowly. The server no longer cuts off a response that the client is still reading.
- 4f26ffc: Measure each lone Hangul vowel or trailing jamo as one cell in the text tables of `delino ownsand`, so the columns after such a cell stay aligned.
- 9eb67e6: Align `delino ownsand` text tables when a cell holds an emoji such as ▶️ that needs the emoji presentation selector to be drawn two cells wide.
- a9896d5: `delino ownsand sandbox exec` now says on standard error that it is waiting when the sandbox is paused, and how to resume it.
- 9eb67e6: Show the real defaults of the global flags in `delino ownsand` subcommand help, also when the flags are passed before the command.
- a9896d5: `delino ownsand` now reports a rejected `--api-url` or `OWNSAND_API_URL` origin as a usage error even when you are not signed in.
- 74d5d4d: Measure each lone Hangul vowel or trailing jamo as one cell in the text tables of `delino sandrun`, so the columns after such a cell stay aligned.
- 1a5475c: A SandRun download of a Linux or macOS guest path that the guest user cannot look up, for example below a directory without search permission, now reports the permission failure instead of saying that the path does not exist.
- 1e952f4: Remove guest Git configuration and hooks from SandRun downloads while preserving commit history and working files.
- 1a5475c: A SandRun sync no longer treats a Linux or macOS guest file that it cannot look up as absent: it keeps the record of a file from an earlier failed sync, and fails before it would overwrite such a file with unrecorded content.
- 9b15474: Sync no longer fails when a symbolic link to a nested Git repository or linked worktree replaces a tracked directory. It deletes the old files in the sandbox and syncs the link.

## 0.1.6

### Patch Changes

- d059129: Keep `login` polling when the TLS handshake with the Logto token endpoint times out. The poll interval doubles, as for a TCP connection timeout, instead of ending the sign-in.
- c11e14b: Accept a transfer_status result that was ready before the caller deadline when the poll resumes after it.
- fe331c7: Print the help of `delino ownsand sandbox exec --help <sandbox-id> <command> ...` and exit with 0 when the guest arguments after the first command word look like a flag, such as `--output yaml` or `--env`. Before, the CLI applied them to its own flags and exited with 2.

## 0.1.5

### Patch Changes

- 8126665: Say that `OWNSAND_API_KEY` accepts any API key in the `delino ownsand` help, and tidy a file mode message.

## 0.1.4

### Patch Changes

- 2dfa037: Direct users to Delino Console to link OwnSand billing accounts, check device access and complete GitHub setup.
- e7f8c84: Stop telling MCP clients that SandRun dev sessions can be Windows sandboxes.

## 0.1.3

### Patch Changes

- db3ea64: Reword unclear `delino` messages and help text: billing notices, an interrupted exec, a sync lock, the Windows base image error and the device table headers.
- db3ea64: Reword unclear doc comments and an error message of the OwnSand and SandRun SDKs and schemas.
- 5bdea87: Download a file or directory from a Windows dev session when its guest path has 260 or more characters. `delino` and its MCP server reported such a path as not found.
- 9d4f70a: Keep sync from deleting files through a junction or directory symbolic link on Windows guests. When a parent directory of a removed file became such a link in the guest, sync no longer deletes it, reports a warning and does not count it as deleted. Sync still writes new and changed files through such a link.
- 8946215: Reject a Windows root device UNC path with an empty host or share, such as `\??\UNC\server\\`, as `invalid_argument` before a file read or write reaches the guest.
- 292d890: Share the protobuf output values of the OwnSand and SandRun commands. The output does not change.
- 68be05d: Show prepaid balances, usage and alerts in credits. One USD buys 1,000 credits before tax. Enter top-ups and thresholds in multiples of 10 credits. Payments and invoices stay in USD.

## 0.1.2

### Patch Changes

- d290152: `delino ownsand` no longer moves a sandbox to the relay when the agent ends a peer-to-peer session and closes the connection at once, for example at the session expiry on a busy computer. The session now ends with the reason that the agent sent, and the next operation opens a new peer-to-peer session.
- f76a9b0: Complete the message for a sandbox with too many labels: `invalid labels: must have at most 32 entries`.
- a73a675: Make the wording of the `delino` help text, messages and MCP tool descriptions read more naturally.
- f76a9b0: Reword the message of a `delino sandrun sync` that finds the sync lock. It now starts with `another sync is running in this dev session`.

## 0.1.1

### Patch Changes

- 27cf91b: Build with Go 1.26.12, which fixes GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in the standard library.
- c9cfd6d: Update `golang.org/x/net` to v0.64.0 (GO-2026-7051, GO-2026-7052).

## 0.1.0

### Minor Changes

- 0ab710f: Add the `delino` command. It replaces the separate `ownsand` and `sandrun` commands, which get no new release.

  - Run `delino ownsand <command>` in place of `ownsand <command>`, and `delino sandrun <command>` in place of `sandrun <command>`. Change `sandrun mcp` in the configuration of a coding agent to `delino sandrun mcp`.
  - Use `--output` in place of `--format` of the former `ownsand` command.
  - Sign in with `delino login`. One sign-in covers every service. `DELINO_LOGTO_ENDPOINT`, `DELINO_LOGTO_APP_ID` and `DELINO_CONFIG_DIR` replace the `OWNSAND_LOGTO_*`, `SANDRUN_LOGTO_*`, `OWNSAND_CONFIG_DIR` and `SANDRUN_CONFIG_DIR` variables.
  - Run `delino sandrun org use <organization-id>` again, because the settings are in a new directory.
  - An empty `NO_COLOR` no longer turns color off in the SandRun commands.
  - The other `OWNSAND_*` and `SANDRUN_*` variables, such as `OWNSAND_API_KEY` and `SANDRUN_API_KEY`, keep their meaning.

- 356f10a: Remove vendor-initiated agent sessions from the console, CLI and SDKs. Use SandCrew for coding agents. GitHub Actions runners, dev sessions and the MCP server remain available.
