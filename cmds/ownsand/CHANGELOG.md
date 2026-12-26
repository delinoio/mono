# ownsand-cli

## 0.2.1

### Patch Changes

- 0be5a3c: On Linux and macOS, stop waiting for a slow read of the stored sign-in when the command is canceled, when its deadline expires, or after 30 seconds.
- 16ae173: The debug log now records a relay `exec` or file read as failed, with its Connect code, when the request cannot be sent, for example because the command is canceled or a deadline passes during the send. Before, the log recorded the call as successful.
- e68317e: Keep a second Ctrl-C that arrives before the CLI handled the first one, so that it still ends a command that does not return.

## 0.2.0

### Minor Changes

- 2a3f37f: Create sandboxes without a maximum lifetime: omit `--max-ttl` in the CLI or `maxTtl` in the SDK. `--idle-ttl` and `idleTtl` stay required and are then at most 7 days. The CLI rejects an empty or zero `--max-ttl`.

### Patch Changes

- 131ff91: Fail a file write with a data path error when the agent acknowledges a chunk without `finish` as finished. The Go SDK `WriteFile` and `FileWrite.WriteChunk` no longer return success for such an acknowledgement, and `FileWrite` keeps the path and the salt for a retry after a rejected first acknowledgement.

## 0.1.2

### Patch Changes

- 76d2522: Exit with status `2` and the usage hint when `--api-url` or `OWNSAND_API_URL` is not a valid API origin. Before, the CLI exited with status `1`.
- 6fb2ed0: Continue a `file read` on the relay when the data channel fails after an earlier agent capacity rejection and a later served attempt that stayed quiet. The Go SDK `ReadFile` and `ReadFileFrom` no longer fail with the stale `resource_exhausted` error of that rejection.
- dc9410a: Copy `sandbox exec` output before a write that can be abandoned after an interrupt, so that the unfinished write never reads a buffer that the caller reuses.
- d000c64: Count the circled M with the emoji presentation selector (`U+24C2 U+FE0F`) as two cells in text tables, so the next column aligns. The plain circled M keeps one cell.
- 6e5358f: The `sandbox create` help now says that Windows sources (image, and Windows-backed snapshots and templates) require an explicit `--network none`.
- 0d3f11f: Fail `file read` with `short write` when standard output accepts fewer bytes than given without an error. The Go SDK `ReadFile` now returns `io.ErrShortWrite` in that case and counts only the bytes that the writer accepted.
- d40dde9: Fail with exit status 1 and a `short write` diagnostic when standard output accepts only part of a record, a JSON result or a `billing status` result (text fields and notes), and write nothing more of that result.
- beb9ad1: Keep the deadline error and exit status `1` when a command deadline expires during `sandbox exec` or `file write`, instead of reporting an interruption with status `130`. Ctrl-C still exits with status `130`, and a guest exec timeout still exits with status `124` in text mode.
- 428d798: Keep the deadline error and exit status `1` when a command deadline expires while `member accept` waits for the invitation secret. Ctrl-C still exits with status `130`.
- 2179eb8: On Windows, when both the replacement of a file and the removal of its temporary file fail, the error message no longer shows the path of the temporary file.
- df2da15: Finish `ownsand sandbox exec` on the first Ctrl-C while standard error is blocked, instead of waiting for a warning, an interrupt diagnostic or a `--verbose` record to be written.
- 5fea3bd: On macOS, `ownsand file read --to` now keeps the extended access control list of the file that it replaces. The new file no longer gets the inherited entries of the directory when the replaced file had no access control list.
- 2c9617e: In text mode, `member invite`, `enrollment-token create` and `api-key create` now write the one-time secret to standard output before they write the other fields and the warning to standard error. A stalled writer of standard error no longer delays the secret.
- f83f42d: On Windows, `file read --to` over an existing file now creates its temporary file with the access control list of that file. A local user whom the file denies can no longer open the temporary file while the download prepares it.
- c1bf49e: Keep the effective access of a replaced file on Windows when its access control list has an Owner Rights entry. `file read --to` now gives the temporary file the owner of the replaced file before it writes any content, and fails without replacing the file when it cannot assign that owner.
- 494d643: Say in the `billing status` suspension note that OwnSand pauses running sandboxes automatically and that a pause can still be pending, instead of stating that sandboxes are already paused.
- 7a606e2: The CLI now reports a billing error and does not retry when the server sends the billing reason in an error detail after a detail that has no reason.
- 10a2c12: Reject an explicitly empty `--to` for `file read` and `--from` for `file write` with a usage error (exit status `2`) instead of using standard output or standard input. Omitting the flag still selects the standard stream.
- 5d2b0fe: Reject an API origin with an empty explicit port, such as `http://example.test:` or `http://[::1]:`, in the Go SDK client constructor. It now returns an error that wraps `ErrInvalidBaseURL`, and the CLI reports it as a usage error.
- ea7dbce: Reject an explicitly empty `--secret-file` value in `member accept` with a usage error instead of reading standard input.
- 4159f33: Reject an explicitly empty `--format` value (`--format=` or `--format ""`) with exit status `2` and an `unknown format ""` diagnostic, also when the command asks for help. Before, the empty value fell back to the text format. An omitted `--format` still defaults to text.
- b146445: Fail a file read with a data path error when a chunk has a negative offset or an end offset that overflows an `int64`. The Go SDK `ReadFile` and `ReadFileFrom` no longer write the bytes of such a chunk at the wrong position or drop them as a duplicate.
- d437f24: Reject an unsupported `--format` value even when a later occurrence is valid, so help no longer succeeds after an earlier invalid format.
- 26f0ab6: `ownsand login` and `ownsand logout` now reject an operand that accompanies `-h` or `--help` (for example `ownsand login --help -- extra`) with a usage error and exit status 2, and they write no help. Help without an operand still exits with 0.
- 40ebfe8: The Go SDK no longer delivers a peer-to-peer frame that it handles at or after the caller's deadline. A peer receive returns `context.DeadlineExceeded` and no frame, even when the context has not yet reported the deadline, so no exec callback, file bytes or terminal result comes from that frame.
- 6028dba: The Go SDK no longer accepts a file write acknowledgement that it handles at or after the caller's deadline. `WriteFile`, `WriteChunk` and `Finish` return `context.DeadlineExceeded` and do not count the chunk as written, even when the context has not yet reported the deadline.
- 50ced2a: Reject a Windows root device path with no rooted suffix, such as `\??\foo`, as `invalid_argument` before a file read or write sends a request.
- 085eeba: Fail `sandbox exec` with exit status 1 and `short write` when a writer takes fewer bytes of the raw guest output than given, without an error.
- e3592c8: Exit with status `1` when the standard error writer accepts only part of a text confirmation of `org delete`, `org transfer`, `member remove`, `snapshot delete` or `template delete`. The server operation stays in effect.
- 53fc9bc: Exit with status 1 when the stderr writer accepts only part of the text confirmation of `file write`. The upload stays committed.
- 8855c95: Exit with status `130` and `error: interrupted` when Ctrl-C cancels the automatic Logto token refresh or the wait for a rotated refresh token, instead of status `1` and a credential diagnostic. A refresh failure with an active command context keeps status `1`.

## 0.1.1

### Patch Changes

- 2eb03c0: Redact the whitespace-trimmed form of the API key in SDK errors, as well as the form the caller gave, because Go's HTTP/1.1 transport trims whitespace at the end of a header value that a server or proxy may echo.
- 2eb03c0: Enforce the caller deadline during device token polling. A due caller deadline now returns `context.DeadlineExceeded` before another request, a late token or `ErrExpired` can win, even while the context has not published the deadline yet.
- 2eb03c0: Return the HTTP status or OAuth error of a 3xx response when the caller redirect policy returns `http.ErrUseLastResponse`, instead of a redirect policy diagnostic.
- 2eb03c0: Keep polling for a device token after a proxy dial timeout. The timeout inside the `proxyconnect` error is now found in the whole error chain, so the poller doubles its interval instead of ending the login.
- 3e5acfd: Align text tables that contain decomposed Hangul syllables like their precomposed forms.
- f8dcd0d: End the wait for the Windows credential-store lock at the cancellation or deadline of the command. The first credential read of a command and the reads before and after a Logto token refresh now return the context error while another process holds the lock, and a canceled command starts no further issuer request.
- 56b9fd5: `ownsand sandbox create` no longer polls `GetSandbox` when the create reply is already `FAILED` or `DELETED`, as for an idempotent replay of an ended sandbox. It prints the received record with its state and end reason and exits with status 1 for `FAILED` and 0 for `DELETED`. Before, the extra read ran first, and a failing read hid the record.
- 1143632: Escape control characters in the confirmation that `org delete`, `member remove`, `snapshot delete` and `template delete` print in text mode, so an ID with a line feed or escape sequence can no longer forge an extra line. The request still carries the exact ID.
- 3dd9c5b: Report an interrupted `sandbox exec` as running in the sandbox only after the `started` event arrived, and as unconfirmed when the interrupt came earlier, instead of claiming that the command keeps running in every case.
- 3dd9c5b: Report an interrupted `file write` as possibly completed once its source reader returned end of file, because the final chunk may already have been published in the sandbox, instead of claiming that the write was not finished.
- 0439643: Validate the global flags after the command group when a help alias comes first, so `ownsand --help org --format yaml` exits with status 2 and the unknown-format diagnostic instead of printing the usage.
- 8491305: Validate the flags of the command behind a root help alias, so `ownsand --help org list --bogus` exits with `2` and a diagnostic instead of printing the usage.
- e039198: Exit `sandbox exec` with status 130 after one interrupt while a write of its output to a full standard output pipe is blocked.
- 56b9fd5: Exit with status 130 and `error: interrupted` when an interrupt (Ctrl-C) cancels the wait of `ownsand sandbox create`, as it already does for the create request. Before, the wait ended with exit status 1 and `error: context canceled`. A cancellation that the server reports and a command deadline still exit with status 1.
- 7217358: Keep the POSIX access ACL of a replaced file when `file read --to` replaces an existing regular file on Linux, and fail without touching the original when the CLI cannot copy the ACL.
- 51f2e6f: Keep one interrupt registration for the whole run so that a second Ctrl-C that arrives right after the first one always ends a command that does not return after the cancellation. A normal process ends by SIGINT again, and a process that started with SIGINT ignored exits with status 130.
- 9f58941: Align text tables that contain fully qualified keycap emoji such as `1️⃣`: the CLI now counts a keycap as two terminal cells instead of one.
- fffb26e: Report an out-of-range `--vcpu-overcommit` value of `device set-limits` as an invalid `limits.vcpu_overcommit_percent` (100 to 400 in steps of 25) instead of a generic flag range error.
- 4d87823: Exit with status 130 and `error: interrupted` when an interrupt (Ctrl-C) cancels the device authorization request or the refresh grant of `ownsand login`, as it already does for the token polling. Before, those steps ended with exit status 1 and `error: logto: ...: context canceled`. Neither step stores credentials.
- 1ec3e07: Report an invalid `--state` of `sandbox list` as a usage error before the sign-in and organization checks, as `device list` does.
- 2eb03c0: Check an elapsed caller deadline before a peer request sends its first data channel message. The request now returns `context.DeadlineExceeded` without writing a torn frame or retiring the session.
- 2eb03c0: End the sandbox lookup of a peer exec when the handle closes. A reply that arrives after `Close` is discarded and the exec returns the handle-closed error.
- 2eb03c0: End relay exec recovery at the recovery cutoff when a stream that the agent did not accept ends cleanly, with a data path error that wraps the last failure. A peer-served attempt now resets the capacity-rejection window, and bytes that arrive after the idle deadline are dropped.
- 2eb03c0: End an operation with a data path error that wraps the last failure when the recovery window ends on a local relay timeout and the caller context is still live, instead of a bare Connect error.
- 2eb03c0: End the peer setup deadline wait with the handle-closed error as soon as the sandbox handle closes, instead of waiting for the caller deadline.
- 2eb03c0: Keep the create sandbox request stable across retries of one idempotency key. The request now owns copies of the labels and the host OS and architecture values, so a caller that changes them after the first attempt no longer makes the control plane reject the retry.
- 2eb03c0: Log a relay exec, attach or file read stream that ends at its terminal event once, with the RPC name and duration, instead of logging only streams that end with an error or EOF.
- 2eb03c0: Keep the first failure of a relay file read when an unaccepted continuation ends cleanly at the recovery cutoff. The read now ends with the recovery deadline error that wraps that failure instead of `errNotAccepted`.
- 2eb03c0: Read the failure error of a peer stream only after its failed signal closes. This fixes a data race and a stale nil that could trigger recovery for a stream that had already recorded an invalid frame.
- 2eb03c0: Reset the count of consecutive failed peer sessions of an exec when it handles a paused event, so failures before a pause and after the resume no longer add up to a data path error.
- 2f480ae: Return the caller deadline, not a lock timeout, when a credential store lock retry succeeds at or after a deadline that the caller shares.

## 0.1.0

### Minor Changes

- 52008fa: Add `ownsand billing status`, which shows the linked billing account, the billing status and reason, the block and suspension times and, for an organization owner or admin, the balance and this month's usage and cost for each meter (text or `--format json`; members and API keys see the status only). A command that billing rejects prints `billing: <message>` with the `https://accounts.delino.io` link and exits 1, and `sandbox exec` exits 255. `ownsand device list` now shows the exact allocated vCPUs and the exact effective vCPU limit, including values above 2147483647, from `vcpu_total_count` and `effective_vcpu_limit_count`, and falls back to `vcpu_count` when an older server does not send the exact allocation.

### Patch Changes

- 5f9d7ed: Accept a standalone `--` between a command group and its subcommand, such as `ownsand org -- create`. The CLI selects the subcommand after the `--` and treats the remaining arguments as operands.
- 7d5201e: Align text table columns for emoji sequences (skin tone modifiers, presentation selectors, joined emoji and flags) by counting each sequence as two terminal cells.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- 59dfa13: Allow Ctrl-C to interrupt a file upload while the local FIFO writer is idle.
- bae698d: `ownsand file read --to <FIFO>` now ends when the command is interrupted (Ctrl-C) while it waits for a reader to open the FIFO, before it sends any request. Before, the blocked open ignored the cancellation and the command kept waiting. A FIFO with an attached reader still receives the contents.
- c29c655: Show the billing banner of blocked and suspended organizations to every member, the linked billing account, balance and this month's usage to owners and admins, and let the owner link and unlink a billing account from the organization settings. The OwnSand CLI shows billing, the SDK stops retrying billing errors, and the sandrun API ships with them.
- 44d03d9: Show the exact allocated vCPUs of a device, including totals above 2147483647, from the new 64-bit allocation field, and fall back to the 32-bit count when the server does not send it.
- 75c3fbb: The OwnSand API adds the strict `ReplaceDeviceLimits` RPC. It replaces all four limits together, requires all four fields, and preserves an explicit zero for vCPU, memory, or disk.

  The `ownsand device set-limits` command and the console's device settings use this RPC to save limits. The console reports missing limits before sending a request. The generated TypeScript bindings expose `ReplaceDeviceLimits` on `DeviceService`.

- 7342085: Count the device code lifetime of `login` from the device authorization response, so a login whose sign-in prompt write blocks past the lifetime ends with the expiry error without sending a token request.
- abde63f: Enforce the 30-second credential lock deadline in OwnSand and SandRun. After contention, a retry that acquires the lock at or after the deadline releases it and reports a timeout before the command can change credentials.
- ec4692a: Escape control characters in the `sandbox create` progress line and in `--verbose` log records, so a server-supplied value cannot move the cursor or forge a line on standard error.
- 821dd08: Escape control characters in OwnSand CLI errors, warnings, and sign-in prompts.
- 21e73a7: Escape non-printable characters in the OwnSand CLI's text-mode next page hint.
- 32f1a49: Exit with an error when `billing status` writes the usage table and the output accepts fewer bytes than given without an error. The command no longer prints the notes after the table in that case.
- 589c789: `ownsand --format json sandbox exec` now writes the bytes of an incomplete UTF-8 character that it held back as replacement text when a local interrupt ends the command. Before, an interrupt dropped those bytes from the JSON output. The exit status 130 and the diagnostic are unchanged.
- e7d700c: The Go `WriteFile` now checks the caller's context before every call to the source's `Read`, including the further `Read` calls that fill one chunk after a short read. A read that returns a partial chunk and cancels the context no longer lets the SDK read the source again; `WriteFile` returns the context error with the last acknowledged byte count and sends no further write request.
- e3d904d: Keep a private copy of the sandbox record that a Go SDK handle caches, so a caller that changes a returned sandbox or an `Info()` result no longer changes the handle's record or races with other readers.
- 9f99d23: Discard Go SDK relay grants returned after the authorization window expires.
- a8a7d6c: Reject Logto device authorization lifetimes and polling intervals that exceed the supported range before showing sign-in instructions or polling for a token.
- aa91951: Reject a Logto device poll result if login was canceled, its deadline passed, or its device code expired while the response was being processed.
- aa91951: Restrict redirects during Logto device authorization, token polling, and refresh to the configured tenant origin.
- 7abcbc3: A command that refreshes the Logto access token now reloads the stored credentials first and uses a refresh that another `ownsand` process already finished, and it publishes its own result only over the refresh token it sent. Before, overlapping commands refreshed with a spent refresh token, failed with `invalid_grant`, or overwrote a newer rotated refresh token with an older one.
- d359c89: `ownsand billing status` keeps the first billing status and omits usage when the two responses identify different billing accounts. The command asks you to rerun it for a fresh result.
- 9e41825: Bound the credential reads and lock waits used to adopt a rotated Logto token to the same cancellation-aware deadline as the refresh recovery wait.
- e7d17b0: Cancel `file read --to` on the first Ctrl-C when a full FIFO blocks the download on Linux or macOS. The reader can still drain the bytes already in the FIFO.
- 912ecae: Allow Ctrl-C to cancel `ownsand file write --from` while it waits for a FIFO writer.
- 0d1ae28: On Linux and macOS, the first Ctrl-C now cancels `ownsand member accept --secret-file` while it waits for a FIFO writer or reads from a stalled writer. The CLI exits with status 130 before sending an invitation acceptance request.
- 8bdd1fb: Report a broken stdout pipe on stderr and exit with status 1 when OwnSand prints help on Linux or macOS.
- a95f0f1: Report one UTF-8 replacement character per run of invalid bytes in JSON exec output, even when the run spans output chunks.
- 4bfe22e: A failed write of the guest output to standard output in a text-mode `ownsand sandbox exec` (for example a full disk or `/dev/full`) now exits with status `1` and prints the write error on standard error. Before, it exited with `255` and a `data path:` prefix, as if the data path had failed. A real data path failure still exits with `255`.
- 5066c72: End a still-blocked command on the second interrupt when the process started with SIGINT ignored. The CLI exits with status 130.
- 48ed624: When Ctrl-C cancels an in-progress `ownsand member accept` request, the command prints `error: interrupted` and exits with status 130.
- 22ecc8d: Make `member accept` and `file write` end with status `130` when Ctrl-C interrupts them while they wait for data on standard input, and let a second Ctrl-C end any command that is still running.
- 50d5741: Return exit status 1 when text-mode sandbox exec cannot write guest output to local standard error.
- b740d50: `ownsand login` now exits with status 1 and the write error when it cannot write the sign-in instructions (the verification URL and the user code) to standard error, and it sends no token request in that case. Before, it ignored the write error and polled until the device code expired, so a user who never saw the instructions waited for a sign-in that could not finish.
- 1566f05: Name the offending option (`--vcpu`, `--memory`, `--disk` or `--vcpu-overcommit`) in the usage error of `ownsand device set-limits` when a limit is invalid.
- 5dc9a5a: Preserve the destination directory path when staging file downloads. On Linux and macOS, a missing directory before `..` now produces a local error before the CLI requests the file.
- 9ad4934: Use a fresh token saved by another OwnSand CLI process even after the last refresh attempt fails. Check for a saved token again when the wait for a concurrent refresh ends.
- 3789c0c: Reject a peer-to-peer data channel that becomes ready after setup cancellation. A setup timeout falls back to the relay in automatic mode and returns a peer-to-peer setup error in forced peer mode.
- 7abcbc3: `ownsand login` and `ownsand logout` now reject any operand, also after `--`, with a usage error (exit status 2). Before, they ignored the operands: `ownsand logout extra` deleted the stored tokens and `ownsand login extra` started a sign-in.
- 0c0d007: Return exit status 130 and print `error: interrupted` when Ctrl-C cancels sandbox creation during its API request or login during device-token polling.
- 371985a: Exit with status `1` when the OwnSand CLI cannot write a text confirmation after a successful API request.
- 43b6426: Return exit status 1 when a file upload succeeds and standard error rejects the byte-count confirmation. The uploaded file stays in place.
- fb14fc4: `ownsand help`, `ownsand --help` and `ownsand <command> <subcommand> --help` now exit with status 1 and the write error on standard error when standard output rejects the help (a full disk, a closed pipe or `/dev/full`). Before, they exited with 0 and dropped the error.
- 3e714f2: Return exit status 130 when Ctrl-C cancels an in-flight API request such as `ownsand org list`.
- 4e9189f: OwnSand text list commands now exit with status 1 if they cannot write the next page hint to standard error.
- f1afcb9: Align text table columns when names contain wide characters or combining marks.
- 02221ba: OwnSand usage errors now honor `--no-color` when the subcommand has parsed it before a flag error or an unsupported output format.
- 5486498: Report invalid device limits before checking the organization or credentials. Usage errors identify the flag and field for negative capacity limits and invalid vCPU overcommit percentages.
- 2e2b178: `ownsand file read` and `ownsand file write` now check the guest path before opening local files. A relative guest path exits with status 2 immediately, even if the local path is a named pipe with no peer.
- a846bc0: `ownsand help` now reports unknown flags and unsupported format values on standard error and exits with status 2.
- 814e119: A command whose Logto refresh was rejected with `invalid_grant` now waits up to 5 seconds for another `ownsand` process to publish the rotated refresh token before it reports a revoked token, and it ends that wait when the command is cancelled. Before, a command that overlapped with a refresh of another process failed at once with a revoked-token error while the other process was still storing the new token.
- 0f8150c: Preserve one-time secrets on standard output when a closed standard error pipe prevents OwnSand from writing metadata on Linux or macOS. The command exits with status 1 after it prints the secret.
- 41e1a41: Return exit status `1` and report the original write error on stderr when `ownsand sandbox exec --format json` cannot write an event to stdout.
- fc69382: Reject a finished OwnSand write when the reported file size differs from the requested total. The SDK returns a data path error on either transport without retrying.
- a06afaf: The OwnSand Go SDK bounds sandbox state lookups during relay recovery for `Exec` and `AttachExec`. If the recovery window expires, the SDK cancels the lookup and returns the last relay failure in a data path error. An earlier caller cancellation takes precedence.
- 43860a8: The OwnSand CLI rejects API origins with explicit ports above 65535 before sending a request. The error omits the configured URL.
- 73c0d04: The Go OwnSand SDK sends the relay requests of each grant to the `relay_origin` that `AuthorizeRelay` returns, or to the API origin when the field is empty. It rejects a relay origin with another scheme than the API origin, a path, a query, a fragment or user information.
- a6d424e: Honor the root `--` option terminator when handling OwnSand commands.
- 148236a: Return the caller's cancellation or deadline error when its context ends as a peer exec or file read reaches the session retry limit. A file read still reports the bytes it delivered.
- c4d03f5: Go SDK: a peer-to-peer session that fails while no operation uses it (the data channel closes without a session-end frame, the peer connection or ICE fails, or the byte stream is invalid) now moves an automatic handle to the relay. Before, the next operation ignored the cause of the ended session and ran `GetIceServers` and `OpenSession` again, so every operation on that handle could retry direct setup. Now the next and later operations use the relay with no further `GetIceServers` or `OpenSession` call. A session-end frame or a retirement of an idle session still keeps direct setup available, and a handle with the transport forced to peer-to-peer still opens a new session. A late failure of a session that another session already replaced no longer changes the route.
- a48a773: Start the Go SDK's peer-to-peer file write attempt deadline before sending the request. The send and result wait share one deadline, including time spent waiting for the data channel to accept more data.
- 43860a8: When the Logto token source returns an error that matches `io.EOF` while opening a relay stream for sandbox exec or file read, the OwnSand CLI reports the credential error. The Go SDK preserves the cause and ends the operation without sending a relay stream request or retrying.
- 9c1228f: Reject successful relay authorization responses with an empty grant ID in the Go and TypeScript SDKs.
- 0e72d29: Send each full upload chunk after one byte of lookahead so the CLI can continue streaming uploads as input becomes available.
- 9cd29fe: Reject OwnSand API origins with repeated trailing slashes. If the CLI reports an invalid origin, remove the extra slashes from `--api-url` or `OWNSAND_API_URL`.
- 22c1918: `login` backs off when the connection to the Logto token endpoint times out (after 10 seconds for the default HTTP client) while the device code is still valid. The poll interval doubles for every such timeout and stays longer for the later polls, instead of ending the login with the transport error. A refused connection, a response timeout and other transport failures still end the login.
- 24b35f9: `ownsand device set-limits` preserves the vCPU overcommit percentage in effect when the API writes the new limits if you omit `--vcpu-overcommit`. Deploy the API before publishing the CLI so both support preservation.
- 31a8963: Preserve the group of the destination file when `file read --to` replaces it on Linux or macOS. If the CLI cannot set the group, the command fails, removes the temporary file and leaves the original file unchanged.
- 8f9db5b: On Windows, `file read --to` now keeps the access control list of an existing destination when it replaces the file, including whether the list is protected from inheritance. If the CLI cannot read or apply the list, the command fails and leaves the original file unchanged.
- f5a5ae0: Report a failed Logto redirect without the redirect destination or request data. Sign-in diagnostics now name only the reason: a redirect limit, an invalid Location header, a rejected redirect or a foreign origin.
- cad3fbb: Reject Logto tenant URLs with a query or fragment before either CLI sends a device authorization request.
- 97e0c54: Reject Logto tenant URLs that lack a hostname before attempting device authorization.
- 7873033: Reject an exec request whose command, environment or working directory is not valid UTF-8 with an invalid-argument error before any transport setup.
- 6abb292: Return the caller's context error, and do not advance progress, when a write acknowledgement arrives after the caller's context ended.
- 7fc09b0: Return the caller's abort reason when sandbox creation completes after cancellation. Return the last retry failure when a retry completes at or after the 60-second recovery deadline.
- 1115aaf: Reject a credential file that holds the JSON value `null` as an invalid file. The CLI now tells the user to run `logout` and `login` instead of treating the file as empty credentials.
- 5e6cff5: Reject Logto tenant ports above 65535 before sending a login request.
- 06f71f6: Reject Logto resource token lifetimes that would overflow during login or refresh. Report a fixed `expires_in` error and preserve any existing credentials.
- bc746ad: Reject Logto response bodies larger than 1 MiB before decoding them. For oversized OAuth error replies, report the HTTP status.
- 3034fe1: Creating a sandbox with a `disk_gib` above 8589934591 now fails with `invalid_argument` that names `resources.disk_gib`, on the control plane before scheduling and on the device agent before its capacity check, because the byte count of a larger disk overflows a signed 64-bit integer. The OwnSand CLI rejects `--disk 8589934592` locally with a usage error and sends no create request.
- b55bfd8: Keep credential locks usable under restrictive umasks on Linux and macOS. The CLIs restore an existing lock's owner permissions in place so login, token refresh, and logout can use it again.
- 57ad82c: Report a failed local write of `sandbox exec` output with exit status 1 even when the caller cancels at the same time, instead of exiting 130 as an interrupt.
- 31a8963: Create the temporary file of `file read --to` with no permission bit that the replaced file lacks on Linux and macOS. The CLI still sets the exact permission bits of the replaced file before it renames the temporary file.
- e61ffe9: Retry credential reads that a transient Windows sharing violation blocks.
- eafeec2: On Windows, `logout` now retries the deletion of the credential file for up to 2 seconds while another program holds it open and the deletion fails with access denied or a sharing violation. After that time it exits with an error and keeps the credentials. Linux and macOS delete the file with a single attempt, as before.
- 0767c37: Return the caller's deadline error when the wait for the credential store lock ends at the same instant as the caller deadline. The wait no longer reports a lock timeout in that case.
- 5cb27b7: Report fixed Logto sign-in and refresh errors so that tenant response text stays out of CLI output.
- 043a994: Share one atomic file replacement across the agent state, the guest write records, the credential file and the `sandrun` settings file. The `sandrun` settings file is now synced before the rename and retries a blocked rename on Windows for up to 2 seconds. The agent retries a blocked Windows rename until a 1-second deadline.
- 3884213: Stop retrying a blocked Windows credential file replace or delete once the two-second budget is used up. A retry no longer starts at or after the deadline, and each wait is capped at the time that remains.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- 29fd719: Reject an unknown flag or an invalid format after `-h` or `--help` with exit status 2, and show the operands of a subcommand in its help usage line.
- 78c1009: `ownsand file read` and `ownsand file write` now check the guest path before they load credentials or open a local file. Before, a relative guest path without credentials reported a credential error instead of the usage error. Now the command exits with status 2 and the absolute-path message in both cases.
- ddd00cf: On Windows, coordinate credential reads with saves and sign-outs so concurrent CLI readers cannot block file replacement or removal.
