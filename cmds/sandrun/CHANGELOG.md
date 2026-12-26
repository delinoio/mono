# sandrun-cli

## 0.1.1

### Patch Changes

- 0be5a3c: On Linux and macOS, stop waiting for a slow read of the stored sign-in when the command is canceled, when its deadline expires, or after 30 seconds.
- f605768: Keep the Git file selection and the file reads of `sync` in one local directory. A local directory that is renamed, removed or replaced while `sync` selects the files now fails the sync before any guest write, instead of uploading a mix of two worktrees.
- 7443988: Report a sync lock conflict when a symbolic link with a missing target occupies the lock path in a Linux or macOS guest.
- 3a11504: After its input ends, `sandrun mcp` now measures a stalled response write with the monotonic clock. A system clock change no longer cuts off a response that is still making progress, and no longer keeps a blocked response open longer than the stall interval.
- 5cae962: The `sync` and `download` MCP tools now return `canceled` or `deadline_exceeded` when the caller cancels or its deadline passes after a transfer starts. Before, they could return a successful transfer result. The transfer continues and stays queryable.
- d75d628: The `transfer_status` MCP tool now returns `deadline_exceeded` when its result is ready at or after the deadline of the caller. Before, it could return the result of a finished sync or download after that deadline. A later call still returns the stored result.

## 0.1.0

### Minor Changes

- 41d6959: Create `DEV_SESSION` runner profiles without a maximum lifetime. Leave the maximum TTL empty in the console, or omit `--max-ttl` or pass `--max-ttl none` in the CLI. The dev sessions of such a profile continue until they are deleted or their idle TTL ends, and the idle TTL is at most 7 days. `ListDevSessionProfiles` then reports no `max_ttl`. `GITHUB_JOB` and `AGENT_SESSION` profiles still require a maximum TTL.
- 41d6959: Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.

### Patch Changes

- 6469fde: Stop the exec stream recovery at the caller's absolute deadline, even before the context reports the expiry. The SDK now sends no continuation request after the deadline, and a terminal initial status that arrives at or after the deadline returns an `*ExecStreamError` with the exec ID and offsets.
- 43e9e00: Keep the resume offsets of JSON `session exec` and `session attach` correct after an interrupt. When the CLI had already written the replacement character for pending UTF-8 bytes and the interrupt abandoned the following truncation notice or data, the printed `sandrun session attach` command no longer rewinds over the bytes that the replacement record delivered.
- d8edf9f: Keep the width of narrow characters that have no emoji presentation, such as U+2801, when U+FE0F follows them in text tables, so the next column stays aligned.

## 0.0.5

### Patch Changes

- 20d578f: Keep the exec chunk that revealed an output gap available for replay when the caller's absolute deadline passes while the gap callback runs, even before the context reports the expiry.
- 19810f1: Return `deadline_exceeded` from an ordinary MCP tool call whose handler completes strictly after the 50-second tool deadline, instead of accepting the late result.
- 302e4e3: Stop `wait_session` from sending a session lookup when client setup returns at or after the wait deadline.

## 0.0.4

### Patch Changes

- 447d450: Count a received download chunk in the progress even when its local write fails, so `BytesDone` reports the bytes received as documented.

## 0.0.3

### Patch Changes

- 78c5193: Stop a blocked standard error write of the lost-output warning from keeping `sandrun session exec` and `sandrun session attach` running after one interrupt, and omit the interrupt diagnostic when standard error was abandoned.
- 7414166: Do not look up a token or open a queue watch stream after the caller deadline, also when a reconnect backoff crosses it.
- 9fe7849: Discard a credential rotation read that returns after the caller deadline.
- b3cc3a7: Escape control characters in structured log messages, keys and values on standard error, so a configured value with a line break no longer splits a startup log record.
- 4d8e8dd: Escape control characters and other nonprintable text in the warning that `sandrun org delete` and `sandrun member leave` print when they cannot clear the saved organization. The warning now starts with `warning:`, like the other CLI warnings.
- 45945f9: Print the saved-organization cleanup warning in the standard warning format, so it stays one escaped line and follows the color mode.
- b28ff20: Finish a sync retry when a path that an earlier failed sync turned from a file into a directory was then removed locally. Sync no longer fails on every attempt with "Is a directory".
- 819bb6a: Keep guest files below a skipped repository during sync on macOS and Windows guests, even when the guest path spells the repository directory with a different case.
- 83a5644: Do not let a concurrent `sandrun org use` save an organization again after `sandrun org delete` or `sandrun member leave` removed it. The older command now exits with an error.
- 25c18f5: Keep sync from deleting files through a symbolic link on Linux and macOS guests. When a parent directory of a removed file became a symbolic link in the guest, sync now keeps the file, reports a warning and does not count it as deleted.
- 564d607: A `sandrun` wait for a dev session now reports the cancellation or deadline of the caller, not a temporary server error, when the caller ends the wait while that error is handled.
- c5669a6: The MCP `exec` and `exec_output` tools now return `deadline_exceeded` when an earlier caller deadline ends before the result completes.
- af3aeff: An MCP tool of `sandrun mcp` now returns `deadline_exceeded`, not `unauthenticated`, when the deadline ends during credential setup before the call's context reports it.
- 9e92315: Keep the sync lock, and warn, when a sync cannot confirm its rewrite of the created-file record, so that a late write cannot replace the record of a newer sync.
- 42289d9: A positive `wait_session` of `sandrun mcp` now advertises its timeout to the server rounded up, so the server cannot end a lookup before the tool deadline. A server deadline error before that deadline, also in the last millisecond, now returns as an error instead of the last session state.
- 474231f: Keep Windows sync changes inside the workspace. Sync ignores invalid Windows paths in the guest manifest and stops on such paths in the pending update list or the created-file record.
- 4d2e233: Keep the recovery record of Windows sync when the guest cannot inspect a file or its parent.
- 4c29643: Omit an inherited JSON default from the help of `sandrun mcp`.
- 2179eb8: On Windows, when both the replacement of a file and the removal of its temporary file fail, the error message no longer shows the path of the temporary file.
- 11ebe3b: Reject an explicitly empty `--credentials-file` on `sandrun integration create` and an explicitly empty `--api-key-file` on `sandrun ownsand link` with a usage error, instead of reading standard input.
- cb4a313: Treat a stored credential record with no values as no stored credential in `sandrun mcp`, so an unknown `transfer_status` returns the sign-in guidance instead of `not_found`.
- c149d71: Reject an explicitly empty `--org` with a usage error instead of falling back to `SANDRUN_ORG` or the saved organization.
- 505894f: Reject directory downloads in which a later entry resolves to the same local name as a hard link to a symbolic link, instead of silently replacing that link.
- 9c8f3fc: Reject an unsupported `--output` value even when a later occurrence is valid, so help and version no longer succeed after an earlier invalid value.
- 610ed55: Fail a cleartext request of the default SandRun client at once when the proxy settings select a proxy, so the client never sends HTTP/1.1 for an `http://` origin.
- 78ffaac: Reject an attached value on the help flag of `sandrun help` and `sandrun version` with a usage error, instead of printing help.
- aad8958: Release the sync lock when a sync fails before it sends the final chunk of its manifest, pending update list or created-file record, so that the next sync does not need `force`.
- e23ce54: Exit with status 1 when `sandrun github install-url` cannot write the browser sign-in instruction or the expiry to standard error in text mode.
- 6e726a5: `sandrun org use` now reports the organization it saved as the default. When `SANDRUN_ORG` selects a different organization, it also names the organization that commands without `--org` use.
- c5267b6: An interrupt during the sign-in token lookup of `sandrun session exec` now reports that the command did not start, instead of suggesting `sandrun session attach` for an exec that was never sent. The exit status stays 130.
- 4b2e366: Report an existing guest path that is neither a file nor a directory, such as a FIFO, as an unsupported file type in a download on Linux and macOS guests, not as a missing path.
- 4364eec: Make the MCP `transfer_status` tool report a canceled or expired caller instead of the stored error of a failed transfer. A later poll still returns the stored error.
- 563b808: Wait up to 10 seconds at a graceful `sandrun mcp` shutdown for a refreshed Logto credential that is still being stored, so a rotation that the issuer already accepted is no longer lost when the credential store is briefly locked.
- 26606b0: Show the required operands of every command in its help and usage errors.
- 2915bf7: State in the `sandrun profile update` help for `--template` that Windows guest profiles cannot currently be saved, even with a template.
- 00e59a1: `sandrun mcp` no longer continues to send a large response after it abandons the blocked write. If the client reads again before the process exits, only the part that was already being written can still arrive.
- 4312e80: `wait_session` and the other session waits no longer send a new status lookup after the wait deadline has passed, and they end by that deadline.
- 7554066: Windows sync now creates directory links for a chain of symbolic links to a directory. It reports and retries a link whose chain has a link that the guest could not create.
- 83a5644: Print the cleanup warning when `sandrun org delete` or `sandrun member leave` succeeds but the saved organization settings cannot be read or parsed.

## 0.0.2

### Patch Changes

- 2eb03c0: Redact the whitespace-trimmed form of the API key in SDK errors, as well as the form the caller gave, because Go's HTTP/1.1 transport trims whitespace at the end of a header value that a server or proxy may echo.
- 2eb03c0: Enforce the caller deadline during device token polling. A due caller deadline now returns `context.DeadlineExceeded` before another request, a late token or `ErrExpired` can win, even while the context has not published the deadline yet.
- 2eb03c0: Return the HTTP status or OAuth error of a 3xx response when the caller redirect policy returns `http.ErrUseLastResponse`, instead of a redirect policy diagnostic.
- 2eb03c0: Keep polling for a device token after a proxy dial timeout. The timeout inside the `proxyconnect` error is now found in the whole error chain, so the poller doubles its interval instead of ending the login.
- d4ccd37: Reject an explicitly empty `--credentials-file` on `sandrun integration update` with a usage error before any request.
- 2f480ae: Return the caller deadline, not a lock timeout, when a credential store lock retry succeeds at or after a deadline that the caller shares.
- 2eb03c0: Accept download archives with a confined Unix symbolic link whose target uses `..` after another link, such as `shortcut/../../notes.txt`. The final link check resolves every staged link in filesystem order.
- 2eb03c0: Count the acknowledged inspect-list bytes in the sync `BytesSent` result and progress values. A retry of an unverified created file whose incoming digest is not in the record now fails with `failed_precondition` before it applies anything, instead of overwriting guest content.
- 2eb03c0: Accept a download archive that holds a hard link to a symbolic link staged earlier in the same archive, as GNU tar writes it. The extractor links the symbolic link itself and still checks its target text.
- 1e414ab: End `sandrun mcp` and cancel its active transfers when standard input closes while a response write stays blocked on a standard output that the client keeps open without reading.
- 2eb03c0: Reserve the destination of a download before it creates missing parent or staging directories, and keep the reservation through installation, rollback and staging cleanup, so a concurrent download of an ancestor cannot rename the tree under it and fail with `ENOENT`.
- 096ca66: Honor cancellation and the deadline of the invocation during the first read of the stored Logto credentials in command setup. On Windows, a store lock that another process holds no longer keeps a command pending for up to 30 seconds after an interrupt; setup returns the context error before it sends any request.
- 783ea8b: Exit with status 130 and a resume command after one interrupt while a write of exec or attach output to a full standard output pipe is blocked.
- 2eb03c0: Keep legacy manifest entries with an ambiguous path (U+FFFD) unvalidated when a sync carries them below a skipped directory, so a later sync warns and keeps the guest file instead of planning its deletion.
- 2eb03c0: Keep the sync lock and the created-file evidence after a write whose outcome is unknown. A final chunk that was lost, retried and rejected before admission, or a journal write with an unknown outcome, no longer releases the lock, and a case-only rename of a recovered file on a case-insensitive guest keeps evidence for the new spelling.
- 2eb03c0: Omit the truncation ellipsis from a guest failure diagnostic when the 64 KiB stderr limit only cut a multi-byte Unicode whitespace character in two.
- 032c2fb: Return the completed result of an MCP tool call, such as the session ID of `create_session`, when the tool deadline expires, whichever select branch runs first. A result that completes at or after an earlier caller deadline, or after caller cancellation, still returns the caller's error, and a pending call returns at the deadline.
- 2eb03c0: Compare stale pending sync paths with the manifest, local tree and skipped directories by the guest path key. A retry of an interrupted sync on a case-insensitive macOS or Windows guest no longer deletes a tracked file such as `Readme.txt` because a pending path spelled `readme.txt` names it.
- 2eb03c0: Recognize a Unicode whitespace character that the guest stderr capture discarded in two parts, so the failure message no longer gets a truncation ellipsis for it.
- 2eb03c0: Redact the API key from the error that a stream response close reports, as for send and receive errors.
- 2eb03c0: Reject download archive entries whose spellings, such as `dir//file` and `dir/./file`, reach one staged file, instead of silently replacing the earlier staged file.
- 2eb03c0: Reject a sync created-file record whose path is not valid UTF-8 with `failed_precondition`, as for other invalid records.
- 2eb03c0: Treat a local sync manifest that is not valid UTF-8 as unreadable, so invalid bytes can no longer turn two different paths into one.
- a1a9d48: Make `wait_session` with `wait_seconds` 0 return a `deadline_exceeded` error when its single lookup is handled at or after the effective deadline, even if the context timer has not run yet, instead of returning the stale session or lookup error.
- d27ceea: Reject OwnSand API key input on standard input that exceeds 1 MiB instead of truncating it and sending the truncated key.
- 2eb03c0: Remove the guest download archive right after the SDK has read it completely and before local extraction, so a concurrent download of the workspace parent cannot pack the leftover archive.
- 2eb03c0: Skip the files below a nested Git repository or linked worktree that the outer Git index tracks, and report the nested root once as skipped, instead of hashing and uploading the nested working tree.
- 2eb03c0: List sync files from the requested directory when the process inherits Git repository selectors such as `GIT_DIR` and `GIT_WORK_TREE`, for example from a Git hook that syncs another directory. Global Git configuration and discovery policy variables are kept.
- 2eb03c0: Report the real error when the guest archive extraction fails after a sync pruned stale directories, such as `No space left on device`, instead of misleading retained-data guidance. Created-file recovery also no longer deletes a file at or below a skipped root or counts it as deleted.
- 0cb74b1: State in the profile help and the Windows base image error that Windows guest profiles cannot currently be saved, including with a template.
- 6d80b85: Make the Go SDK honor the caller's absolute deadline before the context reports it. Exec and attach discard an event that arrives at or after the deadline instead of returning it as a result, and the queue watch starts no event or gap callback after the deadline.
- 710974e: End a command that is blocked on credential input when the second interrupt arrives after the first interrupt cancels the command and before the CLI hands off to the restored SIGINT disposition. The CLI no longer drops that interrupt. It ends by SIGINT, or exits with `130` when it inherited SIGINT as ignored.
- 4a6ccf2: Reject exec and attach input that is not valid UTF-8 in the Go SDK before it acquires a credential or sends a request, instead of retrying the marshaling failure until the recovery window ends.

## 0.0.1

### Patch Changes

- 3fc1e9d: Align `sandrun` text table columns for emoji sequences (skin tones and emoji presentation selectors) and decomposed Hangul syllables, so the next column starts at the same display cell as for their single-character equivalents. A zero-width joiner is escaped as the visible text `\u200d` before measuring, so a cell with one, such as a family emoji, is measured as that escape text and the next column is padded after the emitted width.
- ee42127: Align `sandrun` text table columns for fully qualified keycaps (a digit, `#` or `*` with U+FE0F and U+20E3) and for the copyright and registered signs with U+FE0F, so each occupies two display cells and the next column starts at the same cell as for an equivalent two-cell ASCII value.
- 86215ba: Bound credential setup for unknown MCP transfer IDs so it returns within the tool deadline even when a credential read is blocked.
- 93308ab: Include client setup in the MCP `wait_session` deadline. If setup outlasts the deadline, return a deadline error without sending a session lookup.
- bf36834: Build Go binaries with Go 1.26.11 to include the latest Go 1.26 standard library security fixes.
- e1791bd: Clear the saved organization of `sandrun org use` after a successful `sandrun org delete` or `sandrun member leave` of that organization. The cleanup runs under the credential store lock, so a concurrent `sandrun org use` of a different organization stays saved.
- 7342085: Count the device code lifetime of `login` from the device authorization response, so a login whose sign-in prompt write blocks past the lifetime ends with the expiry error without sending a token request.
- af51b77: Discard a zero-wait wait_session lookup that finishes after the wait deadline or caller cancellation and return the context error.
- ce091d2: Wait up to 10 seconds for canceled sync and download workers when `sandrun mcp` shuts down, so a canceled sync releases its guest lock and a canceled download removes its staging directory before the process exits. The server starts no transfer after shutdown begins.
- 1487830: Keep a tracked file when a stale created-file record spells it with different letter case or Unicode normalization on a macOS or Windows guest.
- 2ba773a: End a blocked command on the second interrupt when the process inherited SIGINT as ignored.
- 75a5ac7: End `sandrun mcp` normally instead of with SIGPIPE when the reader of standard output disconnects.
- abde63f: Enforce the 30-second credential lock deadline in OwnSand and SandRun. After contention, a retry that acquires the lock at or after the deadline releases it and reports a timeout before the command can change credentials.
- 6abc5c1: Escape control characters in the verification URL and user code of the device sign-in prompt so provider values cannot split or distort the instructions.
- 0a4d674: Escape control characters and line breaks in the destination shown by the text download summary so it stays on one line. JSON output keeps the original path.
- e2be02d: Preserve exact byte offsets in the MCP `exec_output` tool and reject fractional, negative, or out-of-range values.
- 8e5a19c: Stop warning that the next sync may upload files again when the Windows guest clean-up finds the pending update list or the created-file record already gone because their parent directory is missing.
- 1dc4c6c: Keep exact byte offsets and ranges above 2^53 in the structured content and text of MCP tool results.
- b4d5ecb: Return an exec stream error that wraps the caller cancellation when a final status of the initial exec request arrives after the caller context ended and before any event.
- d3df958: Keep the last valid `--no-color` setting when a `--no-color` value is invalid, so usage errors stay plain. Show the operands in the help of `sandrun session exec` and `sandrun session download`.
- b5159f7: Keep guest files below a directory that becomes a nested repository or submodule. Sync no longer deletes them, and the published manifest carries their entries over.
- 68998c2: Keep the sync lock and the recovery records when the final manifest write has an unknown outcome, such as a canceled caller after the server admitted the write. A later sync reports the sync lock until a forced sync, so the late write cannot replace a newer manifest.
- 58e739a: Return the last queued or starting state when a `wait_session` wait ends at its own deadline, including when the service reports `deadline_exceeded` up to one millisecond early or the deadline passes before the local timer runs. An earlier caller deadline or an unrelated service error still returns an error.
- a8a7d6c: Reject Logto device authorization lifetimes and polling intervals that exceed the supported range before showing sign-in instructions or polling for a token.
- aa91951: Reject a Logto device poll result if login was canceled, its deadline passed, or its device code expired while the response was being processed.
- aa91951: Restrict redirects during Logto device authorization, token polling, and refresh to the configured tenant origin.
- 9959869: Mark guest command stderr excerpts with `...` when the raw capture dropped earlier bytes, even if the remaining diagnostic is short.
- f1343d2: Mark guest command error excerpts with an ellipsis whenever the 64 KiB stderr capture dropped diagnostic text, and no longer mark captures that dropped only whitespace.
- 22c1918: `login` backs off when the connection to the Logto token endpoint times out (after 10 seconds for the default HTTP client) while the device code is still valid. The poll interval doubles for every such timeout and stays longer for the later polls, instead of ending the login with the transport error. A refused connection, a response timeout and other transport failures still end the login.
- 1ba5af8: Return the caller's cancellation or deadline from a sync scan when it ended before a local file lookup, open or readlink failed. Sync no longer reports the file error in that case.
- c723c86: Report a failed non-ASCII symbolic link on a Windows guest as UTF-8 bytes whatever code page the guest console uses, so sync excludes the link from its counts and manifest and retries it on the next sync.
- e75c1a3: Keep the last on-time dev session state when a wait ends at its deadline. A poll reply that completes at or after the deadline no longer replaces that state or makes the wait succeed.
- 622277f: Download a hidden file from a Windows dev session instead of failing the size probe.
- 49da1d8: Remove a file that a failed sync created in the guest when the next sync no longer selects it and the guest still holds the content that the failed sync uploaded.
- f5a5ae0: Report a failed Logto redirect without the redirect destination or request data. Sign-in diagnostics now name only the reason: a redirect limit, an invalid Location header, a rejected redirect or a foreign origin.
- cad3fbb: Reject Logto tenant URLs with a query or fragment before either CLI sends a device authorization request.
- 96592b6: Reject directory downloads when an archive directory and a regular file, symbolic link or hard link with a different archive name, such as `Logs` and `logs`, resolve to the same local entry, in either entry order. The error reports both archive names and preserves the destination.
- 22f825e: `sandrun org use ""` now exits with code 2 and a usage error instead of accepting an empty organization ID.
- 687cf37: Reject an empty destination in `sandrun session download` before resolving the local path or contacting the server.
- 97e0c54: Reject Logto tenant URLs that lack a hostname before attempting device authorization.
- 67c1598: Reject directory downloads on Windows when a regular file and a symbolic link have different archive names, such as `x\y` and `x/y`, that resolve to the same local entry. The error reports both archive names and preserves the destination.
- 0654d28: Reject a negative `--stdout-offset` or `--stderr-offset` in `sandrun session attach` as a usage error (exit `2`) before the CLI sends any request, instead of exiting `255` with a stream failure.
- 1115aaf: Reject a credential file that holds the JSON value `null` as an invalid file. The CLI now tells the user to run `logout` and `login` instead of treating the file as empty credentials.
- 5e6cff5: Reject Logto tenant ports above 65535 before sending a login request.
- 06f71f6: Reject Logto resource token lifetimes that would overflow during login or refresh. Report a fixed `expires_in` error and preserve any existing credentials.
- bc746ad: Reject Logto response bodies larger than 1 MiB before decoding them. For oversized OAuth error replies, report the HTTP status.
- d2a3a33: Stop advertising Windows base images in `sandrun profile create` and `update`, and reject them locally with a diagnostic that names `--template`.
- 422796f: Reject `sandrun profile create --os windows` with a Linux or macOS base image unless `--template` is set, before any create request.
- f58a722: End `sandrun mcp` on the first interrupt when the client keeps standard output open but stops reading it. The blocked response write no longer prevents the exit.
- ccf17c4: Rename the tide project to SandRun. The server, console, CLI, SDKs and Connect RPC package (`delino.sandrun.v1`) use the `sandrun` name, the `SANDRUN_` environment variable prefix, the `sandrun_` API key prefix and the `sandrun.delino.io` and `sandrun.api.delino.io` origins.
- b55bfd8: Keep credential locks usable under restrictive umasks on Linux and macOS. The CLIs restore an existing lock's owner permissions in place so login, token refresh, and logout can use it again.
- e69ce05: Report a failure to remove the local download staging directory. A successful download adds a warning with the stage path and the removal error. A failed download keeps its original error and adds the stage path and the removal error.
- 8bd262c: Report a missing or unreadable token file from a token source as a terminal credential error, and stop retrying it as a network failure.
- ad55ca2: Resolve drive-relative Windows transfer paths such as `C:checkout` under the working directory when they name its drive, and against that drive's current directory otherwise.
- b42b92c: Resolve a Windows sync source or download destination that has a root but no drive, such as `\checkout` or `/out.txt`, against the root of the working directory's drive in the `sandrun` CLI and MCP server, instead of joining it below the working directory.
- c35122b: On Windows, `sandrun` now stops waiting for the credential store lock when the command's deadline or cancellation ends while it reloads credentials for a token refresh. Before, a held lock could keep `session wait` pending past its `--timeout` for up to 30 seconds. A lock that releases in time still lets the refresh succeed.
- 9366aeb: Restore a deleted symbolic link when retrying a sync after a failed manifest write.
- 2de36a5: Restore reverted files and symbolic links when retrying a sync after a failed manifest write.
- 9366aeb: Restore a file that a failed sync replaced with a directory when the local tree reverts, and report a conflict when the guest holds other data in that directory.
- 99d76ff: Restore directory symbolic links on Windows for downloaded forward link chains in any entry order and beyond eight links.
- e61ffe9: Retry credential reads that a transient Windows sharing violation blocks.
- eafeec2: On Windows, `logout` now retries the deletion of the credential file for up to 2 seconds while another program holds it open and the deletion fails with access denied or a sharing violation. After that time it exits with an error and keeps the credentials. Linux and macOS delete the file with a single attempt, as before.
- 0767c37: Return the caller's deadline error when the wait for the credential store lock ends at the same instant as the caller deadline. The wait no longer reports a lock timeout in that case.
- 47edea5: Return `canceled` or `deadline_exceeded` from `transfer_status` for a known transfer when the caller cancels or its deadline ends, instead of a progress snapshot. The transfer stays pollable.
- ccf17c4: Reuse Logto tokens that another SandRun process refreshed. Protect the newer credentials when the CLI and MCP server refresh at the same time.
- 5b6f9dc: Align text table columns when headers or values contain wide Unicode characters.
- 48bd527: Generate guest file upload IDs after the first chunk is ready so slow local reads do not expire the ID before the upload starts.
- 6074cb5: Reject invalid `--expires-in` values when creating a personal API key. Omit the flag to create a key without an expiry.
- a3e6121: Report an unknown outcome when an exec attach returns `not_found` before receiving a start event.
- e461ca2: Bound exec reconnects when SandRun cannot deliver new command state or output. Preserve the exec ID and offsets so the command can be attached again.
- 6b59abc: Stop waiting on Windows credential reads when the caller cancels or the refresh adoption window expires.
- ccf17c4: Stop scanning local files when the caller interrupts SandRun sync.
- a74f3c2: Cancel SandRun MCP transfers and release their tool waits on the first Ctrl-C, even when the client keeps standard input open.
- c6239c1: Keep local sync reads inside the selected directory. Retry sync if a file is replaced before upload, even when the replacement has identical contents.
- c28b065: Remove temporary guest archives after canceled directory download probes finish.
- ccf17c4: Report local output write failures from `sandrun session exec` and `sandrun session attach` with exit status 1 and the original error.
- d93ab7d: Print `max_dev_sessions_per_user: none` or `{}` when the API reply omits the organization settings, and return an error when the reply omits the organization, instead of panicking.
- ccf17c4: Keep explicit organization, API origin and output options in the resume command printed after interrupting `sandrun session exec` or `sandrun session attach`.
- 18fa203: Return exit status 1 when a closed output pipe prevents SandRun from writing help, version, a GitHub installation URL, or session exec or attach output on Linux and macOS. Report the write error when standard error is writable.
- 3fd277e: Report whether the command start was confirmed when an interrupt detaches SandRun from the exec stream. Keep the attach command so users can check the outcome or continue reading output.
- ccf17c4: Return terminal Go SDK token source errors immediately in SandRun CLI and MCP operations.
- ec91e20: Honor `--no-color` on usage errors after the CLI accepts the flag, including flag errors and unsupported output formats.
- 41a8f52: Keep the last accepted dev session state when a poll completes after the wait is canceled or its deadline expires.
- ccf17c4: Report a successful SandRun download when the new contents are in place and cleanup of the previous destination fails. The result includes a warning with the backup path and cleanup error.
- ccf17c4: Reject directory downloads when two archive paths differ only in case and resolve to the same local directory entry. SandRun reports both paths and preserves the destination.
- 0d3945f: Preserve Unix filesystem resolution of local download destinations in the SandRun CLI and MCP server.
- 05bdd2c: Reject directory downloads when different guest directory names resolve to one directory on the destination filesystem. Report both paths and preserve the destination.
- ccf17c4: Allow SandRun downloads to replace local files and directories whose names reach the filesystem's filename limit. If replacement fails and SandRun cannot restore the previous destination, the error reports where to recover it.
- 01f7356: Reject directory downloads when a hard-link path collides with a differently cased file or hard-link path on the destination filesystem. SandRun reports both paths and preserves the destination.
- ccf17c4: Count hard-link fallback copies toward SandRun download limits and the reported byte count.
- 78298be: Preserve Windows UNC paths with mixed leading separators in SandRun downloads.
- 87baa1f: Reject SandRun directory downloads when distinct regular file paths resolve to one local entry because of case or Windows path separators. Also reject case collisions between a regular file and a symbolic link before replacing the destination.
- 4a19ea6: Report verified transfer sizes in MCP download progress. Keep the total unknown while download data is streaming.
- 636bbe2: Report both download limits when a guest file or directory archive grows past its limit during transfer. For a directory archive, report the observed transfer size and omit the temporary guest archive path.
- 7e318dd: Reject directory downloads when two symbolic link names resolve to the same local entry. The error reports both archive names and preserves the destination.
- aec9a5f: Reject directory downloads when canonically equivalent archive paths resolve to the same local entry. The error shows both spellings, and the existing destination stays intact.
- 63d8fcf: Reject directory downloads when Windows path separators map distinct guest directories to the same local directory. Report both archive spellings and preserve the destination.
- 9b03ce8: Escape control characters and other nonprintable text in SandRun CLI error and warning messages.
- d4814b1: Escape control characters and other nonprintable text in CLI records and tables. Keep printable Unicode and preserve JSON values and raw command output.
- ccf17c4: Preserve UTF-8 characters split across output chunks in `sandrun session exec` and `sandrun session attach` JSON output. Preserve pending bytes when resuming after an interrupt.
- eca3d12: Preserve token-provider errors when SandRun cannot obtain credentials before starting a command. Return the original cause without trying to attach.
- ccf17c4: Exit when Ctrl-C is pressed again while SandRun is waiting for credential input.
- df79d19: Stop stalled SandRun uploads and downloads when the file transfer retry budget expires.
- 319b4e8: Check the credential store once more when a successful refresh poll finishes at or after the adoption deadline. This check can pick up a new token or detect sign-out.
- 4902313: Explain how to sign in to the SandRun console before opening a GitHub App installation URL.
- 50230d0: Report a failed GitHub installation URL write and exit with status 1.
- fdf15f5: Discard exec stream events that arrive after the caller context ends. Preserve the last acknowledged output offsets so the caller can attach again.
- 7f89964: Discard exec events received at or after the Go SDK's recovery deadline. Preserve the last acknowledged output offsets and the retryable error so callers can attach again.
- c8cb189: Return the caller's context error if cancellation or a deadline ends a SandRun Go SDK queue watch during reconnect logging. Skip the gap callback and preserve errors from callbacks that already started.
- d27eee7: Report a failed help or version output write and exit with status 1.
- f550cae: Honor the root flag terminator in commands and subcommands. Treat the remaining tokens as operands and preserve the guest arguments in `sandrun session exec`.
- f9f1cb9: Print an empty array in JSON output when a SandRun CLI list has no items.
- 7420ecb: Keep JSON exec and attach output consistent across chunk boundaries by replacing each run of malformed UTF-8 bytes once. Report the byte offset of the first character represented in each output event.
- 2d25c85: Keep the last known dev session when a successful wait poll omits the session. If the wait reaches its deadline, the MCP tool can still report the last known state.
- 588822b: Keep guest stderr excerpts valid UTF-8 in sync and download errors when a byte limit cuts through a character.
- 9641154: Report a sync error when the guest manifest or the new manifest exceeds 256 MiB. Preserve the guest workspace and its previous manifest on a size error.
- ccf17c4: Stop `sandrun login` before token polling if the CLI cannot write the sign-in instructions.
- ccf17c4: Mark the selected organization in `sandrun org list` text output regardless of UUID letter case.
- 16e4b05: Count client setup, operation waits, and exec confirmation grace within one MCP tool deadline.
- ccf17c4: Return a deadline error with retry offsets when SandRun MCP cannot confirm an `exec_output` attach within its wait limit.
- bd15ac6: Preserve an earlier caller deadline error in MCP exec tools, including when it falls within one millisecond of the tool deadline.
- 2890822: Return the exec or transfer result of an ended MCP tool wait, not a plain deadline error, when the tool deadline expires before the server sees the end of the wait.
- ac55cdf: Include the exec ID in MCP `exec` stream errors that carry a Connect status. Report when the command outcome is unknown and explain how to recover retained output from the original exec.
- 71b01ee: Return SandRun MCP `exec` and `exec_output` results within the tool wait limit even when stream cleanup takes longer.
- b551ba0: Reject MCP exec timeouts above 9223372036 seconds before starting the command.
- ccf17c4: Let a running `sandrun mcp` server use credentials saved by `sandrun login` after startup.
- ccf17c4: Correct the omitted byte ranges in SandRun MCP exec output when the guest reports missing bytes.
- cc1599a: Return the exec outcome of an ended MCP tool wait, not the server's plain `deadline_exceeded` error, when the server ends the stream with its copy of the tool deadline just before the local deadline timer runs.
- db7e337: Keep SandRun MCP session waits within their deadline while refreshed credentials are saved.
- 7191152: Load the current Logto session for new MCP tool calls so they can recover after sign-in in the same server process.
- ccf17c4: Enforce one 50-second deadline for each SandRun MCP profile list and session management call. The deadline includes all pages and the profile lookup before session creation. Earlier caller deadlines and cancellation still apply.
- a8dacc4: Keep every active MCP transfer and the 64 most recent sync and download outcomes. Explain the retention limit when a transfer ID is unavailable.
- d7529fb: Show sign-in guidance when SandRun MCP receives a status request for an unknown transfer and has no credentials.
- c8e4b73: Omit an unset `--pass-env` variable from MCP exec requests even when the tool supplies a value for it.
- ccf17c4: Keep the SandRun MCP `wait_session` lookup within its deadline. Return the last observed state when a positive wait expires, or report `deadline_exceeded` if no state was read. A zero wait makes one bounded lookup.
- 1691885: Preserve configured MCP environment values when a tool supplies a different spelling of the same variable for a Windows guest.
- 182782c: Require a positive duration for `session create --wait` and `session wait --timeout`.
- 3b26eeb: Report the guest diagnostic when a download cannot read the size of a file or directory archive.
- 887a07a: Preserve Git symbolic links when syncing a checkout that stores link targets as text.
- 1c8694a: Preserve existing guest directory permissions when SandRun sync applies file updates with GNU tar.
- 3db94cd: Preserve guest stdout and stderr in text mode when `sandrun session exec` or `sandrun session attach` returns guest exit status 2.
- 5fc1d70: Decode contiguous byte ranges separately in MCP exec previews so missing output cannot join bytes into a UTF-8 character.
- ce0eeba: Resolve relative sync sources in the filesystem on Unix. The CLI and MCP server now report missing path components and follow symbolic links before resolving `..`.
- 29a86ac: Preserve leading U+FEFF characters in Windows workspace sync paths during deletion, replacement, directory pruning and symbolic-link creation.
- ccf17c4: Print the latest dev session when `sandrun session create --wait` fails. If polling read no session, print the created session so the user has its ID.
- a8cb1e4: Fix sync when a file replaces a tracked directory with a case-only name change on Windows or a canonically equivalent name on macOS. Sync preserves guest-only files that block the replacement.
- 7ad5aae: When a sync loses the lock command's result, SandRun checks whether the command acquired the lock. If it confirms acquisition, it releases the lock so an ordinary retry can proceed. The interrupted sync returns its original error and leaves the workspace and manifest intact.
- cf93881: Reject organization and dev session identifiers that are not valid UTF-8 in the Go SDK watch and wait helpers instead of retrying them until the context ends.
- 379ff08: Reject API keys and tokens that contain invalid HTTP header characters before sending a request. Report the credential source and formatting problem without exposing the credential or retrying an exec.
- 0152491: Report a missing guest exit status as an error. Sync stops before it uploads files when lock acquisition lacks a status, and skips the manifest write when apply lacks a status.
- 91d3d82: Report API origin ports above 65535 as a usage error before sending a request.
- a5c9823: Reject integration credentials over 1 MiB on standard input before sending a create or update request.
- 04281da: Give a completed sync up to 30 seconds to release its guest lock and remove temporary files after the caller cancels or its deadline expires.
- 26ec2bb: Restore a deleted guest workspace during sync and allow downloads from outside a deleted workspace.
- ccf17c4: Preserve the resume offset when the SandRun Go SDK output callback rejects a stdout or stderr chunk, so an attach can replay the retained bytes.
- ccf17c4: Preserve both resume offsets when the SandRun Go SDK callback rejects a truncation notice, so an attach can report the missing output again.
- 6752e07: Fix macOS workspace sync retries after a file becomes a directory whose name differs only in case. A retry restores synced files and preserves guest-created files in the directory.
- b020ed2: Fix macOS workspace sync retries after a file becomes a directory with a canonically equivalent Unicode name. A retry restores synced files and preserves guest-created files when both spellings resolve to the same directory.
- 31e83e0: An ordinary sync retry restores tracked files whose local bytes reverted after a failed sync manifest write.
- c9c2e18: Preserve omitted runner profile resources during partial updates. Deploy the API with support for individual resource paths before publishing the CLI that sends them.
- 116809e: Prevent a failed download from restoring an old file over a concurrent download to the same destination.
- ce8b1de: Keep the final guest diagnostics in sync and download errors when a command writes more than 64 KiB to stderr.
- 9881492: Show queued work and runner counts in `sandrun status` when an OwnSand link is missing or inactive. The Devices section explains how to restore access, and JSON output includes `ownsand_link_required`.
- 516755b: Stop copying archive entries when a directory download is canceled. Keep the previous destination and clean up the temporary download files.
- ccf17c4: Keep the guest sync lock and temporary files until SandRun confirms that an interrupted apply command has stopped.
- bbbd36c: Fix sync when a local file replaces a nested directory whose name differs only in case on a macOS guest.
- ccf17c4: Report temporary file removal failures after `sandrun session sync` and MCP sync on Linux and macOS guests. Cleanup still attempts to remove the remaining files and release the sync lock.
- ccf17c4: Allow `sandrun session sync` and the MCP sync tool to retry a file-to-directory change on Linux and macOS after the previous sync applied the change but failed to write its manifest. The retry preserves files created by the guest in the new directory.
- 03fbe4b: SandRun sync rejects symbolic link targets with invalid UTF-8 before it takes the sync lock on Windows guests. The error names the link so users can correct its target and sync again.

  On Linux and macOS guests, sync preserves the original bytes of symbolic link targets with invalid UTF-8, including when the guest uses bsdtar.

- ccf17c4: SandRun sync rejects file names with invalid UTF-8 before it takes the sync lock. It also preserves guest files when an older sync manifest cannot establish which file to delete.
- 228970a: Reject paths that collide after Unicode normalization when syncing to a macOS guest. The error identifies the original spellings before the guest changes.
- c861a24: Restore a synced file when a manifest write fails after guest deletion and the caller restores the original local file before retrying.
- 2c00077: Report acknowledged archive bytes during sync uploads and omit the unknown total from MCP progress.
- ccf17c4: When an unstaged symbolic link replaces a directory, SandRun sync deletes the previously synced files under the old directory. It preserves the replacement as a link when Git selects it.
- 90abae0: Sync a file that replaces a directory in the local working tree without requiring the user to stage the replacement. Sync removes the previously synced files under that directory and preserves any guest-created files that block the replacement.
- 5c5a3ab: Fix sync retries to a Windows guest after a file becomes a directory and manifest publication fails. Preserve guest-created files inside the replacement directory.
- ccf17c4: Check the guest sync lock before reporting that a SandRun CLI or MCP sync has no changes. A forced sync can clear a stale lock even when the files match.
- 37deec2: Report invalid arguments to `sandrun help` as usage errors.
- 375d27c: Reject `--pool-name` outside Cursor integrations and `--outpost-name` outside Devin integrations when creating or updating an integration.
- 4c5032a: Report invalid MCP tool arguments with the `invalid_argument` code and reject fractional or out-of-range durations before starting work.
- 3d0f2b0: Validate arguments to `sandrun version` and show command help for `-h` and `--help`.
- 506c6ab: Report an error when a SandRun sync receives a missing or inconsistent file write acknowledgement.
- 9417885: Print only the version and a trailing newline when running `sandrun version`.
- ebf37af: Recover Windows sync retries after a case-only file-to-directory change while preserving guest-created files in the replacement directory.
- 4022e06: Report temporary file removal failures on Windows dev sessions. Sync still attempts every removal and warns if clean-up fails after the manifest is saved. Directory download logs a clean-up failure and keeps the downloaded files.
- 4a6b34e: Limit the final component of a dev session workspace path to 191 UTF-8 bytes, so that the sync file names next to it fit the 255-byte file name limit of the guest. Sync and download of an older profile with a longer component now fail early with a clear error.
- 3b297dd: Report the caller context error, not an unrelated writer error, when a download write fails after the caller context or transfer window ended.
- 5cb27b7: Report fixed Logto sign-in and refresh errors so that tenant response text stays out of CLI output.
- d7061a1: Make downloads to different spellings of one destination, such as `Report.txt` and `report.txt` on a case-insensitive volume, take turns to publish, so they cannot overlap the backup, publication or restore of one entry.
- c80228b: Make downloads that publish to nested destinations take turns, so replacing a directory no longer deletes the backup of a download below it.
- 043a994: Share one atomic file replacement across the agent state, the guest write records, the credential file and the `sandrun` settings file. The `sandrun` settings file is now synced before the rename and retries a blocked rename on Windows for up to 2 seconds. The agent retries a blocked Windows rename until a 1-second deadline.
- 3884213: Stop retrying a blocked Windows credential file replace or delete once the two-second budget is used up. A retry no longer starts at or after the deadline, and each wait is capped at the time that remains.
- e4681dd: Treat `--help` and `-h` after the root flag terminator as command operands, so `sandrun -- --help` reports an unknown command instead of printing root help.
- b4e7917: Use google/uuid to generate UUID v7 identifiers. Within a process, new identifiers still sort in generation order.
- 5f7a381: Report an invalid output format or an extra operand for `sandrun help` and `sandrun version` even when a help flag follows.
- 675a923: Validate every argument of `sandrun help` and `sandrun version` before they print usage, so an extra operand, an unknown flag, a missing flag value or an invalid `--output` value after `-h` or `--help` exits with status 2. Stop offering `json` in the `--output` help of `sandrun mcp`, and name `--output json` in the usage error that it already returns.
- ddd00cf: On Windows, coordinate credential reads with saves and sign-outs so concurrent CLI readers cannot block file replacement or removal.
