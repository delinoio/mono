# sandrun-sdk

## 0.3.2

### Patch Changes

- Updated dependencies [40a5f81]
  - @delino/sandrun-protos@0.4.2

## 0.3.1

### Patch Changes

- Updated dependencies [0127e51]
  - @delino/sandrun-protos@0.4.1

## 0.3.0

### Minor Changes

- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

### Patch Changes

- Updated dependencies [832bdf5]
  - @delino/sandrun-protos@0.4.0

## 0.2.3

### Patch Changes

- f1bf2ce: Accept an optional UUID v7 when creating a SandRun dev session. Retries with the same owner, organization, profile and label return the existing session. SandCrew and SandFlow send stable IDs. The CLI and MCP tool accept caller-supplied IDs.
- Updated dependencies [21ebf72]
- Updated dependencies [f1bf2ce]
  - @delino/sandrun-protos@0.3.0

## 0.2.2

### Patch Changes

- Updated dependencies [268535e]
  - @delino/sandrun-protos@0.2.3

## 0.2.1

### Patch Changes

- Updated dependencies [db3ea64]
  - @delino/sandrun-protos@0.2.2

## 0.2.0

### Minor Changes

- 356f10a: Remove vendor-initiated agent sessions from the console, CLI and SDKs. Use SandCrew for coding agents. GitHub Actions runners, dev sessions and the MCP server remain available.

### Patch Changes

- Updated dependencies [633a42e]
  - @delino/sandrun-protos@0.2.1

## 0.1.1

### Patch Changes

- 888ac73: Fix `client.watchQueue` with an options object that has accessor properties. It threw a `TypeError` for a getter backed by a private field and opened no stream.

## 0.1.0

### Minor Changes

- 41d6959: Pause and resume a dev session. The session owner calls `PauseDevSession` and `ResumeDevSession`, runs `sandrun session pause` and `sandrun session resume`, or uses the console. A paused session keeps its files and its running commands, and a resume waits in the queue for free capacity on the device that holds the session. When the maximum queue wait of the resume ends, the session is paused again. `GetDevSession` and `ListDevSessions` report `paused_at`, `resume_queued_at` and the state of the device. Paused sessions count toward the per-user dev session limit. A session whose saved state a device cannot restore ends with `RESTORE_FAILED`.

### Patch Changes

- Updated dependencies [41d6959]
  - @delino/sandrun-protos@0.2.0

## 0.0.4

### Patch Changes

- Updated dependencies [01d5dd4]
  - @delino/sandrun-protos@0.1.0

## 0.0.3

### Patch Changes

- 5b98856: Give each pagination page its own copy of the captured list request, so writes by the page callback or a client interceptor do not change later pages.
- d44fd2b: Keep the transport diagnostic of a failed call when the name of the error cannot be read.
- 2c1cc1a: Open a raw server stream at its first read. A stream that the caller returns before the first read now sends no request, so it no longer leaves an open HTTP call.
- 98b1a94: Unlock a custom fetch response body as soon as a call is aborted or its body is canceled, without waiting for the source cancellation to finish.
- 54f357d: Decide whether to report an exec stream cleanup failure by the abort signal that the call started with, even if the caller clears or replaces `input.signal` later.
- Updated dependencies [c1896b7]
- Updated dependencies [27e1756]
  - @delino/sandrun-protos@0.0.3

## 0.0.2

### Patch Changes

- 06e0e82: Read the organization of `SandRunClient.watchQueue` when the first stream opens, like the standalone `watchQueue`.
- 889c67b: Finish a stream read that an external abort interrupted even when the upstream read settles during the abort and the upstream cleanup stalls.
- 00a4e38: Report the abort reason of the signal that the exec collector followed, even when the caller clears or replaces the `signal` property of the input while the exec runs.
- 9623c82: Keep request fields that an inherited getter provides, such as a class `pageSize` getter, on every page of a pagination iterator.
- Updated dependencies [cb314a3]
  - @delino/sandrun-protos@0.0.2

## 0.0.1

### Patch Changes

- 0c3b942: Keep the organization and dev session that an exec started with for every reconnect. Editing or reusing the input object during a running exec no longer sends the attach to another session.
- 496d159: End `watchQueue`, `execDevSession` and `runDevSessionExec` as soon as the caller's signal aborts a pending read, instead of waiting for upstream cleanup that a native async generator queues behind that read.
- 9dc0c73: Keep the original organization across `watchQueue` reconnects when the caller edits its options object during the watch.
- c04e902: Observe the opening rejection of a raw server stream before its first read, so an abandoned stream raises no unhandled rejection. A later read still rejects with the original error.
- 65071e2: Keep the Connect status and sanitized message of a transport error when its `cause` cannot be read, instead of replacing the error with the failure of the cause getter.
- d85bde6: Read the Connect code through `cause` links of errors from other JavaScript realms in `connectCodeOf`.
- 3fddcfc: Recheck the call signal right before the guarded fetch invokes the custom fetch, so a call canceled between the entry check and the queued call rejects with the abort reason and sends no request.
- 5831727: Reject a written API origin with an empty port, such as `https://api.example.test:` or `https://[::1]:/`, with `SandRunConfigError` before any request.
- ccf17c4: Rename the tide project to SandRun. The server, console, CLI, SDKs and Connect RPC package (`delino.sandrun.v1`) use the `sandrun` name, the `SANDRUN_` environment variable prefix, the `sandrun_` API key prefix and the `sandrun.delino.io` and `sandrun.api.delino.io` origins.
- bd2a39b: Keep an aggregate error and its readable entries in redacted diagnostics when one entry cannot be inspected.
- 112c2ae: Stop delivering buffered exec events after cancellation. Preserve an exec result if the collector received its terminal event before cancellation.
- 57398c2: Apply backoff after short clean exec stream ends without command progress. Continue immediately after a clean end if the stream made progress or stayed open for at least two minutes after its first keepalive or replayed start.
- ccf17c4: Stop delivering buffered SandRun queue events and reconnecting after the watch is canceled.
- ccf17c4: Increase the retry delay when a SandRun exec stream fails after replaying its start event. The first start and new output still reset the delay.
- b6d7148: Close exec streams and queue watches during a pending read. Discard later events and skip reconnecting when the consumer closes the iterator.
- 97671fb: Honor canceled exec calls before generating IDs. Return local request errors before retrying. Round fractional exec timeouts to nanosecond precision.
- b6d7148: Measure exec stream idle time with a monotonic clock. Apply retry backoff and preserve the original error when an exec stream rejects with `undefined`.
- 0fcaae8: Skip unknown exec stream events so they do not hide the original startup error or reset the retry delay.
- b324c70: Capture the list request at the first `next()` of a pagination iterator so later edits to the request do not change the fields of later pages.
- 56de8b3: Preserve exec retry backoff after fully replayed output or truncation events that advance neither output offset.
- 16b766d: Preserve native DOM exceptions and read-only error names when redacting credentials. Keep the original Connect error code so terminal stream failures stop without retrying.
- a15b419: Close the exec iterator and propagate the exact value passed to `throw()`, even if the active stream fails to close.
- 6e6e1c2: Close the queue watch and propagate the exact value passed to `throw()`, even if the active stream fails to close.
- 7cd831b: Redact tokens from aggregate errors in unary and streaming calls. Preserve checked diagnostics and omit branches that exceed traversal limits.
- e823be3: Redact tokens from standard errors and aggregate errors created in another JavaScript realm.
- a0a7f8d: Normalize the bearer token before sending it and redact both its original and normalized forms from unary and streaming error messages.
- e6db4fc: Reject tokens that contain only whitespace before sending an RPC.
- 4ee7ee8: Reject tabs, line feeds and carriage returns in SandRun API origin authorities before sending any request.
- 654231e: Skip fetch when an RPC is canceled after the token provider resolves.
- e7b01dc: Propagate stream close errors when a caller stops exec iteration early with `return()` or a `for await` break. End iteration without retrying.
- c3c90e0: Propagate upstream queue close errors when a caller ends the watch with `return()` or breaks out of a `for await` loop. End the watch without reconnecting.
- b1ba757: Close the SandRun queue watch without starting another stream read when the caller resumes after cancellation.
- 99fc6ae: Stop reconnecting queue watches and reattaching dev-session exec streams after a terminal server status. Preserve the Connect code and keep credentials out of the error message.
- 3983024: Keep generated UUID v7 identifiers in order when the clock returns readings before the Unix epoch or when the generator recovers from a non-finite reading.
- f61aacc: A canceled exec or queue watch stream now settles at once when a custom `fetch` has not yet returned the response headers. Before, the cancellation waited until the custom `fetch` settled. The SDK now rejects the opening request with the abort reason, cancels the body of a late response and ignores a late rejection. It sends no second request.
- Updated dependencies [293ff22]
- Updated dependencies [ccf17c4]
- Updated dependencies [5b70223]
- Updated dependencies [87a21ff]
  - @delino/sandrun-protos@0.0.1
