# ownsand-sdk

## 0.3.4

### Patch Changes

- Updated dependencies [1bc50ae]
  - @delino/ownsand-protos@0.5.3

## 0.3.3

### Patch Changes

- 25630e7: Relay `Exec`, `AttachExec` and `ReadFile` streams of the TypeScript SDK now recover when the response body ends inside a Connect envelope, instead of ending the operation with `invalid_argument`. A status that the server sent keeps its code.

## 0.3.2

### Patch Changes

- Updated dependencies [1d94d29]
  - @delino/ownsand-protos@0.5.2

## 0.3.1

### Patch Changes

- Updated dependencies [c2b47f0]
  - @delino/ownsand-protos@0.5.1

## 0.3.0

### Minor Changes

- 82a5c82: Remove organization creation, deletion, ownership transfer and membership management from OwnSand and SandRun. Use Delino Console to manage teams and invitations. Remove manual OwnSand link setup from SandRun scripts. SandRun uses the same organization without an OwnSand API key. The hosted APIs return `unimplemented` for retired RPCs.

### Patch Changes

- 832bdf5: Regenerate clients for the production v1 APIs. Use SandRun dev sessions and remove references to SandCrew's signed exit code and unused network eligibility value and the Accounts top-up payment URL. Use `ReplaceDeviceLimits`, the exact 64-bit vCPU counts and paged state reports in OwnSand. An empty `AgentEnvelope` can still open the channel, but it cannot interrupt a paged report. Remove checks for the optional TTL capability.
- Updated dependencies [5046ae2]
- Updated dependencies [832bdf5]
  - @delino/ownsand-protos@0.5.0

## 0.2.0

### Minor Changes

- 5ec6f70: OwnSand no longer accepts `UpdateDeviceLimits`. Use `ReplaceDeviceLimits` with explicit capacities, including zeros. In Go, use `DeviceService.ReplaceLimits`. In TypeScript, use `client.devices.replaceDeviceLimits`.

  Read `effective_vcpu_limit_count` and `allocation.vcpu_total_count` in device responses and CLI output. The server no longer fills the 32-bit fields. The console uses revisions to order limits and agent policy changes.

## 0.1.8

### Patch Changes

- c08c21b: Release queued peer frames immediately when a caller aborts after the peer stream fails.
- 522b5d1: Reject a finished acknowledgement for a non-final write chunk on relay and peer-to-peer connections.
- e55d130: Reject exec output and file read chunks with negative offsets or end offsets beyond the signed 64-bit range. The operation fails with `data_loss` before delivering bytes from the invalid chunk or retrying.
- b239809: Return `invalid_argument` immediately when a peer file request exceeds the frame size limit. Keep the session open for other requests.
- Updated dependencies [c6f6154]
  - @delino/ownsand-protos@0.4.4

## 0.1.7

### Patch Changes

- e126aa9: Keep waiting for a stable sandbox state after transient status and transport errors.
- cf4fcfe: Errors of the TypeScript SDK no longer carry the API key or access token in `ConnectError.metadata` when a server or proxy echoes it in a response header or trailer.
- Updated dependencies [ac26e4d]
- Updated dependencies [921956e]
  - @delino/ownsand-protos@0.4.3

## 0.1.6

### Patch Changes

- 439807e: Reject with the abort reason of the caller, and not with `OwnSandHandleClosedError`, when an `exec` handle that nobody has read cached the closure of the sandbox handle and the caller then aborts before the first `next()` or `wait()`.

## 0.1.5

### Patch Changes

- db3ea64: Reword unclear doc comments and an error message of the OwnSand and SandRun SDKs and schemas.
- b724868: Keep the caller's abort signal that `createSandbox` read when the call started while it waits for an asynchronous `onCreateRequest`. Replacing `signal` on the input in the callback no longer disconnects the create from its original signal.
- Updated dependencies [db3ea64]
  - @delino/ownsand-protos@0.4.2

## 0.1.4

### Patch Changes

- Updated dependencies [acbbff1]
  - @delino/ownsand-protos@0.4.1

## 0.1.3

### Patch Changes

- c89796e: Reject `Sandbox.pause()`, `resume()`, `delete()` and `snapshot()` with the caller's abort reason when the signal aborts before the SDK uses a successful reply, instead of returning the late result. A canceled call keeps the cached sandbox record. An acknowledged delete still closes the handle.
- 89a3fdb: Do not count an empty response chunk as relay byte activity, so a silent relay stream of a custom `fetch` ends at its 90-second idle limit.
- 177ef10: Start the retry back-off at 250 ms, as the SDK contract requires, instead of 500 ms.
- 60334c4: Do not wait for the source cancellation when a consumer cancels a response body.
- ce64eff: Redact the credential from the structured details of returned Connect errors, not only from the error message.
- Updated dependencies [c594c56]
  - @delino/ownsand-protos@0.4.0

## 0.1.2

### Patch Changes

- 0cbfbda: Delete or report the snapshot of the end-to-end lifecycle fixture when its creation reply is lost.
- 6b8ea6e: Reject a pending `exec` or `attachExec` `wait()` with the caller's abort reason when the caller cancels while the relay stream cleans up after its terminal event, instead of returning the exit result.

## 0.1.1

### Patch Changes

- 9062379: Generate the `write_id` of a TypeScript `writeFile` after its first transport is selected, so a peer setup that takes 15 minutes or more no longer sends the first request with an expired operation ID.
- d72a8ad: Generate the `read_id` of a TypeScript `readFile` after the transport selection succeeds, right before the first request. A peer setup that takes 15 minutes or more no longer makes the agent reject the first request as an expired read. After the first request, the read keeps its `read_id` and its next offset.
- 3652ed4: The in-memory control plane that the TypeScript SDK tests use now answers HTTP 405 with `Allow: POST` to a request with any method other than POST for a known RPC, before it reads the body or invokes a fixture handler, like the Connect handler of the real server. A test can no longer pass because the fake served a GET request that the real server rejects.
- 9bd8c12: Release the stream entry and the buffered frames of a peer-to-peer `readFile` as soon as the caller aborts it after a chunk, even when the caller never resumes the iterator. A resumed iterator still rejects with the caller's abort reason and yields no queued data. Other reads on the same peer session are not affected.
- Updated dependencies [ae8ea91]
  - @delino/ownsand-protos@0.3.0

## 0.1.0

### Minor Changes

- 2a3f37f: Create sandboxes without a maximum lifetime: omit `--max-ttl` in the CLI or `maxTtl` in the SDK. `--idle-ttl` and `idleTtl` stay required and are then at most 7 days. The CLI rejects an empty or zero `--max-ttl`.

### Patch Changes

- e6499ff: The Go SDK now removes a credential from the error text of a failed `TokenSource` call when the callback returns that credential together with its error. Unary and streaming calls both return the redacted text. `errors.Is` still reaches the original error, and the SDK still sends no request and starts no data path recovery for that failure.
- Updated dependencies [2a3f37f]
  - @delino/ownsand-protos@0.2.0

## 0.0.3

### Patch Changes

- c2e31be: Accept an explicitly `undefined` inactive selector in `SandboxSourceInput` under `exactOptionalPropertyTypes`. A source that defines two selectors still fails to compile and fails validation at runtime.
- 33be1d4: Accept `ArrayBuffer` pieces in iterable and `ReadableStream` sources of `writeFile`. The `WriteSource` type now includes them.
- bb4702c: Accept a standard DOM `RTCPeerConnection` constructor in the `webrtc` client option. The `send` signature of the data channel type now takes an `ArrayBuffer`-backed `Uint8Array`, and the session description type uses the W3C `RTCSdpType` values.
- a621f0d: `createSandbox` now waits for an asynchronous `onCreateRequest` callback before it sends the first request. A rejection of the callback, or a caller abort during the wait, fails the create before any request and leaves no unhandled rejection.
- 68fac10: End a `writeFile` retry at the end of its 60-second recovery window while a replacement peer-to-peer session is still being set up. The write now fails with the last recorded failure and sends nothing more, instead of waiting until signaling settles or the handle closes.
- 9bdeefb: Apply the 5-minute-30-second attempt deadline to peer-to-peer file writes, so a missing or late acknowledgement no longer keeps a write pending or completes an expired attempt.
- ee91d06: Export `OwnSandCredentialError` from the package root so that consumers can identify an access token failure by its class.
- 3094e55: Keep a pending exec sandbox state lookup live when its deadline timer wakes before the recovery window ends. The SDK now waits for the remaining time, so a timely `DELETED`, `FAILED` or `PAUSED` reply still reaches exec recovery. A lookup that outlasts the window is still canceled, and the caller's abort reason still wins.
- 21afdc5: Keep a relay exec attempt expired when the first `wait()` or iterator read of an unread handle claims its buffered first event at or after the 90-second idle cutoff, before the SDK's idle timer callback has run. The attempt ends with the idle error and continues with `AttachExec` for the same exec ID from the delivered offsets, instead of getting another 90-second idle interval. A first read before the cutoff still pauses the idle clock.
- ccecb50: Keep the last relay failure, with its Connect code and message, when a recovery back-off wakes at or after the end of the 60-second window. The SDK no longer replaces it with an `AuthorizeRelay got no response within the window` error and starts no further relay call. A caller cancellation at that point still returns the caller's abort reason.
- 4c5e5cc: A relay stream that the 90-second idle limit cancelled no longer delivers a late frame or reports a clean end as a normal rotation. The attempt ends with `StreamIdleError`, and recovery continues from the delivered offsets.
- 78bbb5a: Fail every operation that waits for the shared peer setup with `OwnSandHandleClosedError` when the relay selection logger closes the handle, instead of running it on the relay.
- 453c282: Pass the abort reason to the body of a create or relay response that arrives after the request was canceled.
- d38f27b: Read the first billing reason other than `UNSPECIFIED` among the error details of a `resource_exhausted` error, so a detail without a reason no longer hides a later one and the error is terminal instead of retried.
- 97c4848: `createSandbox` now rejects an `UNSPECIFIED` or unknown network mode, a device ID that is not a UUID v7, and an `UNSPECIFIED` placement host OS or architecture with an `OwnSandValidationError`, before it calls `onCreateRequest` or sends a request.
- 07f9276: Reject a non-`Uint8Array` chunk of a `ReadableStream` source in `writeFile` with a `TypeError` instead of writing an empty or converted file.
- 50ced2a: Reject a Windows root device path with no rooted suffix, such as `\??\foo`, as `invalid_argument` before a file read or write sends a request.
- e8709c3: End E2E sandbox recovery without a removal call when the lookup of the created sandbox rejects, including a rejection with `undefined`.
- 9c82a2d: Keep the abort signal of each `createSandbox` call for its whole run, so reusing and changing one input object no longer changes the cancellation of a create in progress.
- 1789dc3: Reject a system clock sleep with the signal's reason when its signal aborts, also when an earlier abort listener on the same signal stops the event propagation. The sleep previously waited for its timer and then fulfilled.
- cdb4b20: Reject a declared data channel frame length above the frame size limit before the decoder copies any body byte of that frame into its own buffer. The decoder now reads the length prefix first and no longer re-copies pending bytes on every message.
- Updated dependencies [ea7382b]
  - @delino/ownsand-protos@0.1.0

## 0.0.2

### Patch Changes

- 2eb03c0: Cancel the pending response body of an abandoned `CreateSandbox` attempt or relay stream once, and release its original body lock without waiting for `cancel()`.
- 2eb03c0: Discard a peer setup that finishes after a relay fallback was committed. The unused session is closed, so the waiting callers and later operations no longer use different data paths.
- 2eb03c0: Discard a `GetSandbox` reply that arrives after the caller aborted. `Sandbox.get()` and `waitUntilStable()` now reject with the abort reason and leave `sandbox.info` unchanged.
- 2eb03c0: End a relay stream with the idle error when bytes arrive at or after the 90-second idle cutoff and the consumer holds no event, instead of letting those bytes extend the stream.
- 1cf77e0: Fail an AuthorizeRelay error reply that arrives at or after the 60-second window cutoff with the documented deadline error, even when the deadline timer has not run yet.
- 2eb03c0: Keep the system clock sleep until its monotonic deadline. A timer that fires up to 1 ms early no longer ends the sandbox create retry window before its 60-second deadline.
- 2eb03c0: Keep the signal that `Sandbox.readFile()` was created with. Replacing `options.signal` afterwards no longer detaches the read, and an abort of the original signal rejects it with its exact reason.
- 57d065f: `Sandbox.waitUntilStable()` now keeps the cancellation signal that the call received. A change to `options.signal` while the poll waits no longer replaces it, so the abort rejects with its exact reason and the wait sends no extra poll.
- 2eb03c0: Reject a peer session that finishes opening after its ICE connection has failed, so the handle falls back to the relay instead of using a dead peer path.
- 2eb03c0: Reject a relay write that the caller aborted while the attempt timer was stopping, instead of resolving it when the final acknowledgement is consumed.
- 64f3614: Reject a sandbox creation response whose sandbox has an empty ID.
- 2eb03c0: Reject a bearer token that holds whitespace or a control character inside it with a redacted credential error before any request is sent.
- 0f3846b: A relay response body that wraps the body of a custom `fetch` now releases its lock on the original response body when the source ends or fails, and not only after an abort or a cancel. The original body is unlocked after its last byte, and a failed source read still reports the original error.
- 6002352: Keep the sandbox placement of the `createSandbox` call across retries, so a later change to the caller's placement does not change the retried request.
- 2eb03c0: Tolerate an error cause that cannot be read during billing detection. `isBillingError` now returns `false` instead of throwing the getter's exception and losing the original error.
- 3da71fb: `Sandbox.readFile` now returns the exported `FileReadStream` type, whose iterator is an async generator. The documented `iterator.throw(value)` and `iterator.return()` calls type-check without a non-null assertion. The runtime behavior is unchanged.

## 0.0.1

### Patch Changes

- 513d7df: The peer-to-peer data channel now accepts binary messages from another JavaScript realm. A cross-realm `ArrayBuffer` or `Uint8Array` (a view supplies only its own bytes) reaches the frame decoder, where before it ended the session as a non-binary message. Strings and `DataView` messages still end the session.
- 1e1e222: `exec` now accepts a `timeoutMs` inside the last second of the protobuf Duration maximum (for example `315576000000500`), as the Go validator does. Before, it rejected any value above exactly 315576000000 seconds. Timeouts of 315576000001 seconds or more are still rejected.
- 9fd2f30: `writeFile` now recognizes a `Uint8Array` or an `ArrayBuffer` source from another realm (for example a `node:vm` context) as binary data. Before, it did not match the local constructors and treated the value as a generic iterable.
- 9fd2f30: `writeFile` now generates the `write_id` when its first chunk is ready to send, not before it reads the source. Before, a source that needed 15 minutes or more for its first sendable chunk made the agent reject the upload with `not_found` because the operation ID had expired.
- e7e817f: The pre-start recovery of an `exec` now bounds its sandbox state lookup by the relay recovery window. Before, a `GetSandbox` call that stalled after `AttachExec` answered `not_found` could keep the operation pending beyond the 60-second deadline. The operation now ends at the deadline with the last relay failure and sends no further `ExecRequest`, and a caller abort still returns the caller's reason.
- 49fd0f1: Settle a sandbox creation retry at the 60-second limit or on earlier caller cancellation, even when a custom fetch ignores the abort signal.
- 58bf683: End an OwnSand exec with the caller's abort reason when a sandbox state lookup stays pending during pre-start recovery or while the sandbox is paused.
- 205d95e: A call whose `accessToken` function is still pending now ends when the caller cancels or when the 60-second `AuthorizeRelay` window ends, with the caller's abort reason or the existing `DataPathError` with the Connect code `unavailable`. A token that resolves after the abort starts no RPC.
- f733c35: End a relay `WriteFile` or `AuthorizeRelay` call at its deadline or on caller abort when a custom fetch returns response headers and a body that ignores the request signal.
- 5fd09ff: Closing a sandbox handle now cancels the peer session setup that is in flight, as the Go SDK does. The waiting operations fail with the new `OwnSandHandleClosedError` (`sandbox handle closed`), a session that opens after the close is closed and never installed, and a closed handle rejects later peer-to-peer operations. A relay-only handle keeps serving. `Sandbox.delete()` closes the handle only after `DeleteSandbox` succeeded, so a failed delete leaves the handle usable.
- c29c655: Show the billing banner of blocked and suspended organizations to every member, the linked billing account, balance and this month's usage to owners and admins, and let the owner link and unlink a billing account from the organization settings. The OwnSand CLI shows billing, the SDK stops retrying billing errors, and the sandrun API ships with them.
- 5f27e81: Use the default organization when an OwnSand SDK helper receives an empty organization ID. If the client option is empty, use `OWNSAND_ORG`.
- a9faf4a: Discard a relay frame that arrives after the caller cancelled the call. The call rejects with the caller's abort reason and yields no late frame.
- 5fc372d: Keep sandbox poll intervals above the Node timer limit instead of wrapping them to the minimum delay, and reject a non-finite or negative `pollMs` before the first poll.
- 17b85d9: Return the caller's abort reason if an exec handle is canceled before its first read, even if the relay has already returned a terminal result.
- f7a031b: A file read of a path that does not exist now fails with a `DataPathError` with the code `not_found` and the guest's message (for example `read: file does not exist`), with the original Connect error as `cause`, on the relay and on peer-to-peer. Only a read whose `read_id` expired keeps the message `the file read expired`.
- 513d7df: A peer-to-peer channel failure that an operation of an old session reports late no longer closes the healthy replacement session that another operation already opened. The operation of the old session still gets its failure (an unavailable data path error on a forced `PEER_TO_PEER` transport, relay fallback on an automatic handle); a failure of the installed session still retires it.
- e6487ab: Keep the virtual test clock monotonic when `advance` overlaps `run`.
- 40541b3: A peer-to-peer session now ends when the ICE connection fails, even while its data channel still reports `open`. The next automatic operation then uses the relay, and a forced peer-to-peer operation opens a new session. A `disconnected` ICE state does not end the session.
- 7693450: The logger of the SDK now records a relay `ReadFile`, `Exec` or `AttachExec` call that ran to its terminal event (the file `end` event, or `exited`, `failed` or `sandboxEnded`) as one `rpc` record with the code `ok`. Before, such a call was recorded as `Canceled`, because the SDK closed the stream right after the terminal event. A caller abort or a consumer that stops reading before the terminal event is still recorded as `Canceled`, and a server error is still recorded with its Connect code.
- c36fb08: Log the caller's Connect code when a relay stream is canceled or reaches its deadline before it opens, including while it waits for an access token.
- d56e318: Log the terminal outcome of a server-streaming RPC in the logger option: `ok` when the stream completes, the Connect code of the error that ends it, or `Canceled` when the consumer or caller ends it, instead of `ok` when the stream opens.
- fc69382: Reject a finished OwnSand write when the reported file size differs from the requested total. The SDK returns a data path error on either transport without retrying.
- 50d1418: Prevent unhandled rejections when a direct relay stream fails to open before its first read. The first read still reports the opening error.
- 141a480: Accept `bigint` as well as `number` for `memoryMib` and `diskGib` in `CreateSandboxInput` without a type cast.
- ad86610: Keep the original exec recovery error when a sandbox state reply arrives at or after the deadline. End a paused exec with a protocol error if its resume poll receives a response without a sandbox.
- 8bfc6ae: Report the caller's cancellation reason if the caller aborts an exec before reading its cached first event.
- 1ee1da9: End a peer-to-peer operation that is in flight when the sandbox handle closes with `OwnSandHandleClosedError` instead of moving the handle to the relay, so a closed handle keeps rejecting later operations and keeps its `PEER_TO_PEER` transport.
- 1460d71: Reject `createSandbox` with a configuration error before it sends `CreateSandbox` when the transport is forced to `PEER_TO_PEER` and no WebRTC implementation is available, so no billable sandbox starts that the client cannot open.
- 1460d71: `createSandbox` now retries a lost response within the 60-second window of the contract instead of four attempts: it retries `deadline_exceeded`, waits at least the `retry_after` of a `resource_exhausted` error that is not a billing error, cancels a retry that gets no response at the end of the window and then fails with the last failure of the window. A caller abort stays terminal and rejects with the caller's reason.
- 6c73c95: Treat a local access token failure as terminal, keep a malformed access token out of errors, and keep the retry classification of a redacted transport error.
- e69c689: End a call with a terminal credential error when an access token callback rejects or throws a value whose message cannot be read or formatted, instead of leaving the call pending with an unhandled rejection.
- a8fd5b1: An exec that fails with a terminal error now reports the same error to every reader of its `ExecHandle`. Before, only the reader that owned the failing read got the error: a queued iterator ended silently or `wait()` threw "the exec ended without a result", and a later `wait()` lost the error. The handle now records the first failure and rethrows it from the iterator and from every `wait()` call, including a non-`Error` abort reason.
- 642f070: A logger that returns a rejected promise no longer raises an unhandled rejection in the host process. The SDK ignores the rejection and does not wait for the logger, so RPC results and log records stay the same.
- 43b58e7: Switch automatic sandbox handles to relay when a peer data channel fails between operations. Later operations on the same handle skip peer setup. A normal session end and forced peer-to-peer mode still allow a new peer session.
- abd590e: Keep the TypeScript sandbox handle on peer-to-peer when the access token callback fails during session setup. Return the credential error to the caller and retry setup on the next operation.
- 57e5ebf: The SDK source lint now accepts an Apache-2.0 SPDX header line that ends in CRLF as well as LF, so a checkout with `core.autocrlf=true` passes `pnpm lint`. A missing, different or unterminated header still fails with "missing the Apache-2.0 SPDX header". `scripts/lint.mjs` also accepts an optional source root as its first argument; without it, it lints `src/` as before.
- 2b88d14: Log one `ok` record when a direct `client.relay` consumer closes a `ReadFile`, `Exec`, or `AttachExec` stream after receiving its terminal event. Caller cancellation and wire errors that the consumer reads retain their Connect codes.
- bb5ca9a: Store the sandbox ID of a handle in lowercase when it is a UUID v7 in either hex case, so relay request digests, relay requests and peer-to-peer frames use the canonical spelling.
- 305d31e: End a canceled peer-to-peer stream with the abort reason before it delivers more buffered frames, so a file read that its caller canceled while the consumer was paused yields no further chunks and a buffered final frame cannot turn the cancellation into a success. Transport failures keep delivering the frames that were queued before the failure.
- 305d31e: Retire a peer-to-peer session when a data channel send fails after the first message of a frame went out, so no later frame follows the partial one on the same byte stream. Calls that wait on the retired session see it ended and recover as they do for any other peer failure; a cancellation before the first message still keeps the session.
- 305d31e: Return the abort reason of a peer-to-peer request as soon as its caller cancels it while its frame waits behind another request's frame for the send turn, instead of waiting until the active sender releases the turn. The canceled frame still sends nothing, and the active frame and the session are unaffected.
- 53b8d20: Pause the relay recovery clock at the check that proves acceptance was timely, so scheduling delay before the consumer handles `accepted` no longer consumes recovery budget.
- e0bd277: Deliver completed peer-to-peer frames in order before closing the data channel on a later codec error in the same message.
- 9c1228f: Reject successful relay authorization responses with an empty grant ID in the Go and TypeScript SDKs.
- 08aa079: Reject relay continuation frames at or after the recovery deadline, even if the deadline timer has yet to fire.
- 7c04263: Reject relay authorization replies at or after the retry deadline.
- b170759: Reject lone UTF-16 surrogates in sandbox labels, exec command elements, environment entries, and working directories before sending a request.
- 141a480: Reject a NUL byte in a sandbox label key or value before `createSandbox` sends its request.
- 89988ab: `createSandbox` rejects a `diskGib` above 8589934591 before it sends a request.
- aa47671: Reject a `readFile` offset or an `attachExec` stdout or stderr offset above 9223372036854775807 (the largest signed 64-bit value) with a synchronous `OwnSandValidationError` before any request starts.
- 73c0d04: Relay calls now go to the relay origin of their grant: the `relay_origin` of each `AuthorizeRelayResponse`, or the configured API origin when that field is empty. A renewed grant uses the origin of its own response. The SDK accepts only an origin with a host and the scheme of the API origin, an optional port from 1 to 65535, at most a single `/` as the path and no user information, query or fragment; any other value ends the operation with an `internal` error and sends no relay call. The SDK reuses one relay client for each distinct canonical relay origin.
- 13b2da5: Apply the client organization (or `OWNSAND_ORG`) to `client.relay.exec`, `client.relay.attachExec` and `client.relay.readFile` when the request leaves `organizationId` empty or omits it. An explicit request organization is kept. When neither the client nor the request has an organization, consuming the call now fails locally with the Connect code `invalid_argument` before any request is sent. These calls stay server-streaming.
- d4b6d94: Release the activity registration and the caller-signal listener of a relay stream when the caller cancels the call while the consumer has abandoned its iteration, instead of keeping them until the suspended generator is resumed.
- 1fc9743: Sanitize diagnostic causes on authenticated unary and streaming RPC failures even when the outer message is clean. Preserve Connect codes, metadata, details and retry behavior.
- 2951f52: `createSandbox` no longer sends a retry after its 60-second retry window has ended. When the back-off wakes late (for example in a suspended process or a starved event loop) and no time remains in the window, the create now rejects with the last failure of the window and sends no further `CreateSandbox` request. A retry that starts with time left still reuses the same idempotency key and is still cancelled when the window ends, and a caller abort still rejects with the caller's reason.
- 52008fa: Treat a `resource_exhausted` error with a billing reason (`ACCOUNT_REQUIRED`, `BLOCKED` or `SUSPENDED`) as terminal: `classifyFailure` and `OpenSession` no longer retry it or fall back to the relay. Add the exports `billingReasonOf` and `isBillingError`, and a `client.billing` service client for `BillingService`.
- 4452cd0: An access token with leading or trailing whitespace now sends the same `Authorization` header as the bare token. Before, leading whitespace stayed in the header value, and a leading line break made the request fail. A token with a line break or NUL inside it still ends the call with a terminal credential error.
- 141a480: Reject a negative `readFile` offset, a negative `attachExec` offset and an empty, malformed or uppercase `attachExec` exec ID before any request is sent.
- 0f46e34: A Connect error whose optional `cause` accessor throws no longer replaces the original failure during credential redaction. The SDK now rebuilds such an error without the unreadable cause and keeps its code, redacted message, metadata and details, so a `PermissionDenied` error stays `PermissionDenied` instead of surfacing the accessor failure as `Unknown`. Readable causes, redaction and the retry policy are unchanged.
- 0e2d885: Keep the UUID v7 generator state unchanged when `UuidV7Generator.next()` throws. Before, a clock reading outside the 48-bit timestamp range left the out-of-range timestamp in the generator, so every later call on the same instance failed even after the clock recovered. The generator now also rejects a non-finite clock reading with a `RangeError` instead of encoding it as timestamp 0.
- 513d7df: The peer-to-peer session setup now registers its first waiter before it calls the access token callback. A callback that aborts the caller or closes the handle synchronously now ends the operation at once with the abort reason or the closed error, even if its token promise never settles. Before, that operation stayed pending.
- 816624c: Reject a `writeFile` iterable piece that is not a `Uint8Array` or an `ArrayBuffer` with a `TypeError` instead of uploading zero bytes for a number piece.
- 7fc09b0: Return the caller's abort reason when sandbox creation completes after cancellation. Return the last retry failure when a retry completes at or after the 60-second recovery deadline.
- f36e157: `new OwnSandClient` now rejects an API origin whose path only reads as the root after the URL parser removes dot segments, such as `https://example.test/subdir/..` or `https://example.test/.`. It throws `OwnSandConfigError` ("origin must not have a path, query or fragment") without echoing the supplied URL. Bare `http` and `https` origins, explicit ports, a single trailing slash and the default origin stay valid.
- 606dd0c: Reject whitespace-only credentials before the TypeScript SDK sends a request.
- a3274ff: A `for await` loop over an exec handle that ends early (`break`, `return` or an exception in the loop body) no longer keeps the relay stream alive. The idle limit of 90 seconds applies again to the abandoned stream: the SDK cancels the call, releases its timer and its listener on the caller's `AbortSignal`, and a Node.js process with no other work can exit. `wait()` after the early exit still resumes the same stream, or continues with `AttachExec` from the delivered offsets after the cancellation.
- 513d7df: A peer-to-peer session end (a session-end frame, a channel failure or closing the handle) now releases a sender that waits for the send buffer to drain, and the senders queued behind it, even if the closed channel emits neither `close` nor `bufferedamountlow`. Before, those writes could wait forever. The old channel sends no further fragment, and recoverable writes continue on a replacement session.
- 2404481: `writeFile` now reads a readable stream from another realm (for example one with a `node:vm` prototype) or with a replaced prototype through a stream reader. Before, such a stream did not match `instanceof ReadableStream` and was read as a generic async iterable, so an abort during a pending read left the stream locked and did not cancel its source. Now the abort rejects with the caller's reason, cancels the source with that reason and releases the lock, even when the source never yields or its cancel never settles.
- e7e817f: An `exec` whose resent `ExecRequest` fails with `failed_precondition` before it starts now reads the sandbox state. On `PAUSED` it waits for the sandbox to resume and resends the identical request with the original exec ID, and on a terminal state it returns the sandbox-ended result. Before, it ended with the `failed_precondition` error.
- 513d7df: A first message that fails to send on a closing or closed peer-to-peer data channel now retires the session as a channel failure, so an automatic handle falls back to the relay before the close event arrives. Before, the raw send error reached the caller and the dead session stayed installed. A first-message failure on a channel that is still open keeps the session as before.
- dd218d2: The peer-to-peer setup now handles a `RTCPeerConnection` constructor that throws. Before, the raw error ended the operation, so an automatic transport did not fall back to the relay and a forced `PEER_TO_PEER` transport did not return the data path error. The setup now treats the throw like any other peer setup failure: the handle moves to the relay, or a forced `PEER_TO_PEER` transport returns a `DataPathError` whose cause chain holds the original error. A caller abort still ends the operation with the abort reason.
- d0613d9: Send a full chunk as soon as a streaming `writeFile` source provides one more byte.
- eccc443: Reject an initial sandbox create with the caller's abort reason as soon as the caller cancels, even when a custom fetch or response body is still pending.
- 420e62b: `Sandbox.exec()` now starts the operation eagerly and returns the handle synchronously. The SDK sends the first `ExecRequest` asynchronously after selecting a transport and obtaining any required relay grant. The agent admits an unknown operation ID for 15 minutes after its timestamp. Dispatch proceeds independently of the first iteration or `wait()` call, so waiting to read the handle cannot cause the operation ID to expire before dispatch. Transport setup and agent admission have no timing guarantee. The handle keeps its `execId` and a retry is still deduplicated. Nobody holds the first event before the first read, so a handle that is never read lets the 90-second idle limit cancel its stream, and the first `wait()` or iteration after that continues with `AttachExec` without a second `ExecRequest`. `attachExec` is unchanged and still sends nothing before it is read.
- c8c184c: Closing a sandbox handle makes in-flight peer exec and attach reads fail with `OwnSandHandleClosedError`. The SDK discards buffered output and terminal results without requesting a relay grant.
- e38e4df: If the caller cancels after an exec stream reports an output gap, the next read and `wait()` reject with the caller's abort reason before the SDK delivers the retained output.
- daa9787: Stop starting a WriteFile retry after the 60 second chunk recovery window ran out and return the last failure instead.
- 197b43c: Peer-to-peer setup now responds to cancellation while WebRTC is still processing `createOffer`, `setLocalDescription` or `setRemoteDescription`. Previously, closing the sandbox handle could leave callers without an abort signal waiting indefinitely and the pending peer connection open.

  Each caller that aborts receives its own abort reason. Caller aborts cancel the shared setup only after the last waiter aborts. Closing the sandbox handle rejects every caller still waiting with `OwnSandHandleClosedError`, including callers without an abort signal. When either path cancels setup, the SDK closes the pending peer connection. A late WebRTC completion installs no peer.

- c3f5606: The peer-to-peer session now validates a session-end frame before it ends the session, as the Go SDK does. A session-end frame on stream 0 or without its payload no longer ends the whole session: it fails only its open stream, or is ignored when no stream is open.
- 3012441: `createSandbox` now rejects a fractional, `NaN`, infinite or out-of-range `vcpuCount`, `memoryMib` or `diskGib` with an `OwnSandValidationError` before it sends a request, and `exec` rejects a `timeoutMs` above the longest protobuf Duration. Before, such input failed late with a `RangeError` or an internal serialization error.
- 4122f85: Reject an unspecified or unknown base image and a snapshot or template ID that is not a canonical UUID v7 in `createSandbox` before the request, as the shared Go validation does.
- 8772427: `writeFile` now rejects a `mode` that is not an integer from 0 to `0o7777` with an `OwnSandValidationError` for `finish.mode` before it sends a request. Before, the agent rejected such a mode with `invalid_argument` after the whole upload.
- Updated dependencies [44d03d9]
- Updated dependencies [75c3fbb]
- Updated dependencies [07abef3]
- Updated dependencies [142a930]
- Updated dependencies [c42fe18]
- Updated dependencies [52008fa]
- Updated dependencies [24b35f9]
- Updated dependencies [5f7de2d]
  - @delino/ownsand-protos@0.0.1
