// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { isArrayBuffer, isUint8Array } from "../binary.ts";
import { MAX_FILE_CHUNK_SIZE } from "../codec.ts";
import type { DataPathSelector } from "../datapath.ts";
import { newBindingSalt, requestDigest, writeFileBinding } from "../digest.ts";
import { DataPathError } from "../errors.ts";
import {
  DataPathTransport,
  RelayOperationKind,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type WriteFileRequest,
  WriteFileRequestSchema,
  type WriteFileResponse,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import {
  type PeerSession,
  PeerUnavailableError,
  SessionEndedError,
} from "../p2p/session.ts";
import { type OperationContext, Timing } from "../relay/context.ts";
import { GrantKeeper, RelayCallKind } from "../relay/grant.ts";
import { RecoveryWindow } from "../relay/recovery.ts";
import {
  linkedController,
  relayCallWithDeadline,
  writeAttemptWithDeadline,
} from "../relay/stream.ts";
import { abortable, RecoveryDeadlineError, recoverOrThrow } from "./common.ts";

/** Contents that `writeFile` accepts. */
export type WriteSource =
  | Uint8Array
  | ArrayBuffer
  | string
  | Iterable<Uint8Array | ArrayBuffer>
  | AsyncIterable<Uint8Array | ArrayBuffer>
  | ReadableStream<Uint8Array | ArrayBuffer>;

/** Default mode of a written file. */
export const DEFAULT_FILE_MODE = 0o644;

/** Marks a transport selection that ended on the relay, to reuse it once. */
const RELAY_SELECTION = "relay" as const;

/** The result of a finished write. */
export interface WriteFileResult {
  writeId: string;
  sizeBytes: bigint;
}

/**
 * Splits a source into chunks of exactly `size` bytes, except the last one.
 * One byte after a full chunk establishes that the chunk is not the last.
 * An abort of `signal` ends the iteration with the signal's reason, even while
 * the source is idle.
 */
export async function* chunkSource(
  source: WriteSource,
  size: number = MAX_FILE_CHUNK_SIZE,
  signal?: AbortSignal,
): AsyncGenerator<{ data: Uint8Array; last: boolean }> {
  // Unconsumed pieces plus a read offset into the first one. Each piece and
  // each chunk is copied once, so the total copy volume is linear in the
  // input size. The caller's buffers are never aliased: an unacknowledged
  // chunk can be resent after a failure while the caller mutates its own
  // buffer.
  let pieces: (Uint8Array | undefined)[] = [];
  let head = 0;
  let offset = 0;
  let pendingLength = 0;
  const take = (n: number): Uint8Array => {
    const out = new Uint8Array(n);
    let filled = 0;
    while (filled < n) {
      const piece = pieces[head]!;
      const count = Math.min(n - filled, piece.length - offset);
      out.set(piece.subarray(offset, offset + count), filled);
      filled += count;
      offset += count;
      if (offset === piece.length) {
        pieces[head] = undefined;
        head++;
        offset = 0;
      }
    }
    if (head === pieces.length) {
      pieces.length = 0;
      head = 0;
    } else if (head >= pieces.length - head) {
      // Copy at most one unread reference per consumed entry.
      pieces = pieces.slice(head);
      head = 0;
    }
    pendingLength -= n;
    return out;
  };
  for await (const piece of iterateSource(source, signal)) {
    if (piece.length === 0) continue;
    // Own the piece before the loop asks the source for another one: a source
    // can reuse its buffer between yields, and the caller can change a buffer
    // while a chunk waits to be sent. Each byte is copied here once and in
    // `take` once, so the copy volume stays linear in the input size. The
    // constructor always copies: a Node.js `Buffer` overrides `slice` to
    // return a view over the same memory, so `piece.slice()` would alias it.
    pieces.push(new Uint8Array(piece));
    pendingLength += piece.length;
    while (pendingLength > size) {
      yield { data: take(size), last: false };
    }
  }
  yield { data: take(pendingLength), last: true };
}

function ignoreFailure(): void {}

/**
 * Reports whether `value` is a readable stream of any realm. `instanceof`
 * compares constructor identity, so it misses a stream from another realm (a
 * `node:vm` context, an iframe or a worker boundary) and a stream whose
 * prototype was replaced. Such a stream would fall through to the generic
 * iterator branch, where a pending `next()` queues `return()` behind it and
 * an abort leaves the stream locked. The check therefore looks for the
 * reader interface (`getReader`, `cancel` and a boolean `locked`) and not for
 * a constructor.
 */
function isReadableStream(
  value: unknown,
): value is ReadableStream<Uint8Array | ArrayBuffer> {
  if (typeof value !== "object" || value === null) return false;
  const candidate = value as {
    getReader?: unknown;
    cancel?: unknown;
    locked?: unknown;
  };
  return (
    typeof candidate.getReader === "function" &&
    typeof candidate.cancel === "function" &&
    typeof candidate.locked === "boolean"
  );
}

/**
 * Yields the pieces of a source. The signal is observed while the source is
 * idle: an abort rejects with the signal's reason at once, even when a pending
 * read or `next()` never settles, and the source is released without waiting
 * for it to cooperate.
 */
async function* iterateSource(
  source: WriteSource,
  signal: AbortSignal | undefined,
): AsyncGenerator<Uint8Array> {
  signal?.throwIfAborted();
  if (typeof source === "string") {
    yield new TextEncoder().encode(source);
  } else if (isUint8Array(source)) {
    yield source;
  } else if (isArrayBuffer(source)) {
    yield new Uint8Array(source);
  } else if (isReadableStream(source)) {
    const reader = source.getReader();
    let finished = false;
    try {
      for (;;) {
        signal?.throwIfAborted();
        const { done, value } = await abortable(reader.read(), signal);
        if (done) {
          finished = true;
          return;
        }
        // The stream type is not checked at run time. An ArrayBuffer has no
        // `length`, so it is wrapped before chunking. Any other chunk (a
        // number, a string or another typed array) would upload as an empty
        // file or as other bytes, so it is rejected.
        if (isUint8Array(value)) {
          yield value;
        } else if (isArrayBuffer(value)) {
          yield new Uint8Array(value);
        } else {
          throw new TypeError(
            "writeFile: every chunk of a readable stream source must be a Uint8Array or an ArrayBuffer",
          );
        }
      }
    } finally {
      if (!finished) {
        // Cancel first: it settles a pending read, which a lock release
        // alone does not on every runtime. The source's own cancel callback
        // may never return, so the outcome is not awaited.
        reader.cancel(signal?.reason).catch(ignoreFailure);
      }
      try {
        reader.releaseLock();
      } catch {
        // A runtime that refuses to release a lock with a pending read has
        // already had the stream canceled above.
      }
    }
  } else {
    const asyncIterator = (
      source as Partial<AsyncIterable<Uint8Array | ArrayBuffer>>
    )[Symbol.asyncIterator];
    const iterator =
      asyncIterator === undefined || asyncIterator === null
        ? (source as Iterable<Uint8Array | ArrayBuffer>)[Symbol.iterator]()
        : Reflect.apply(asyncIterator, source, []);
    let finished = false;
    try {
      for (;;) {
        signal?.throwIfAborted();
        const result = await abortable(
          Promise.resolve(iterator.next()),
          signal,
        );
        if (result.done) {
          finished = true;
          return;
        }
        const piece = await abortable(Promise.resolve(result.value), signal);
        // `new Uint8Array(65)` would allocate 65 zero bytes, so only byte
        // containers are accepted: a number, a string, a plain array or another
        // typed array is rejected instead of being uploaded as other bytes.
        if (isUint8Array(piece)) {
          yield piece;
        } else if (isArrayBuffer(piece)) {
          yield new Uint8Array(piece);
        } else {
          throw new TypeError(
            "writeFile: every piece of an iterable source must be a Uint8Array or an ArrayBuffer",
          );
        }
      }
    } finally {
      if (!finished) {
        // Request the iterator's cleanup but do not wait for it: an iterator
        // that is stuck in `next()` can never finish `return()` either.
        try {
          Promise.resolve(iterator.return?.()).catch(ignoreFailure);
        } catch {
          // A synchronous failure of the cleanup has no caller to report to.
        }
      }
    }
  }
}

/**
 * Writes a guest file in chunks of at most 1 MiB, one unacknowledged chunk
 * at a time. The first call carries the path and salt; the last sets
 * `finish`. After a failure or a session end, the SDK sends the exact
 * unacknowledged request again before it reads more input.
 */
export async function runWriteFile(
  ctx: OperationContext,
  selector: DataPathSelector,
  path: string,
  source: WriteSource,
  mode: number,
  signal: AbortSignal | undefined,
): Promise<WriteFileResult> {
  signal?.throwIfAborted();
  const { controller, dispose } = linkedController(signal);
  const unwatch = selector.watchPeerClose((reason) => controller.abort(reason));
  try {
    controller.signal.throwIfAborted();
    const salt = newBindingSalt();
    // The agent admits an operation ID only while its UUID v7 timestamp is
    // within 15 minutes, so the ID is allocated when the first request is
    // ready to send: not before the source is read, and not before the first
    // transport is selected. A source that needs that long for its first chunk
    // (or for the end of the stream after a full chunk), and a peer setup
    // (`GetIceServers`, `OpenSession`) that needs that long before it succeeds
    // or falls back to the relay, must not use up the admission window.
    let writeId: string | undefined;
    let firstSelection: typeof RELAY_SELECTION | undefined;
    let grants: GrantKeeper | undefined;
    let offset = 0n;
    let first = true;
    for await (const chunk of chunkSource(
      source,
      MAX_FILE_CHUNK_SIZE,
      controller.signal,
    )) {
      controller.signal.throwIfAborted();
      if (writeId === undefined) {
        // Wait for the first transport (a peer session, or the relay after a
        // failed or forced-relay setup) before the ID exists. `sendChunk`
        // selects again and gets the same live session or the relay at once,
        // so its retry rules are unchanged. The wait keeps the abort and
        // handle-closure behavior of the first selection in `sendChunk`, and
        // no request or relay authorization exists yet when it ends early.
        signal?.throwIfAborted();
        const selected = await selector.select(signal);
        signal?.throwIfAborted();
        controller.signal.throwIfAborted();
        writeId = ctx.ids.next();
        // A relay result is not cached for a `failed_precondition` setup (a
        // PAUSED sandbox): selecting again would call `OpenSession` once more
        // and could wait out the admission window of the ID that exists now.
        // The first send reuses this result instead.
        firstSelection = selected === undefined ? RELAY_SELECTION : undefined;
      }
      const request = create(WriteFileRequestSchema, {
        organizationId: ctx.organizationId,
        sandboxId: ctx.sandboxId,
        writeId,
        path: first ? path : "",
        bindingSalt: first ? salt : new Uint8Array(0),
        offset,
        data: chunk.data,
        finish: chunk.last
          ? { sizeBytes: offset + BigInt(chunk.data.length), mode }
          : undefined,
      });
      grants ??= new GrantKeeper(
        ctx,
        RelayOperationKind.WRITE_FILE,
        writeId,
        requestDigest(writeFileBinding(request)),
      );
      const { response, peerClose } = await sendChunk(
        ctx,
        selector,
        grants,
        request,
        signal,
        firstSelection,
      );
      firstSelection = undefined;
      // A caller abort that arrives before the acknowledgement is validated
      // rejects the write, for the relay path and the peer path alike.
      signal?.throwIfAborted();
      peerClose?.throwIfAborted();
      if (response.writeId !== request.writeId) {
        throw new DataPathError("the agent acknowledged a different write", {
          code: Code.Internal,
        });
      }
      if (
        response.offset !== request.offset ||
        response.length !== BigInt(request.data.length)
      ) {
        throw new DataPathError("the agent acknowledged a different range", {
          code: Code.Internal,
        });
      }
      if (request.finish === undefined && response.finished) {
        throw new DataPathError(
          "the agent reported a non-final chunk as finished",
          { code: Code.Internal },
        );
      }
      offset += BigInt(chunk.data.length);
      first = false;
      if (request.finish !== undefined) {
        if (!response.finished) {
          throw new DataPathError("the agent did not finish the write", {
            code: Code.Internal,
          });
        }
        if (response.sizeBytes !== request.finish.sizeBytes) {
          throw new DataPathError(
            "the agent reported a final size that differs from the requested size",
            { code: Code.Internal },
          );
        }
        return { writeId, sizeBytes: response.sizeBytes };
      }
    }
    throw new DataPathError("the write source ended without a last chunk", {
      code: Code.Internal,
    });
  } finally {
    unwatch?.();
    dispose();
  }
}

/**
 * Sends one request until the agent acknowledges it. One recovery budget of
 * 60 seconds applies to the request; an attempt that started in time may run
 * until its own deadline.
 */
async function sendChunk(
  ctx: OperationContext,
  selector: DataPathSelector,
  grants: GrantKeeper,
  request: WriteFileRequest,
  signal: AbortSignal | undefined,
  firstSelection?: typeof RELAY_SELECTION,
): Promise<{ response: WriteFileResponse; peerClose?: AbortSignal }> {
  const window = new RecoveryWindow(ctx.clock);
  // The relay result of the selection that preceded the ID, used for the
  // first attempt only. A retry selects again.
  let preselected = firstSelection;
  // The failure that started or last extended the recovery window. A retry
  // that finds the window used up after the back-off sleep, during or after
  // the transport selection, or after the grant acquisition ends with it
  // instead of sending.
  let lastFailure: unknown;
  const throwIfWindowUsedUp = (): void => {
    if (window.active && window.remainingMs() <= 0) {
      throw lastFailure;
    }
  };
  for (;;) {
    signal?.throwIfAborted();
    const session =
      preselected === RELAY_SELECTION
        ? undefined
        : await selectWithinWindow(ctx, selector, window, signal, lastFailure);
    preselected = undefined;
    let failure: unknown;
    if (session !== undefined) {
      const peerClose = selector.peerCloseSignal;
      const attemptSignal = selector.peerAttemptSignal(signal);
      signal?.throwIfAborted();
      peerClose.throwIfAborted();
      throwIfWindowUsedUp();
      try {
        // The deadline covers the send and the wait for the result. The
        // session drops a late result of an expired attempt, so the retry can
        // only be completed by its own acknowledgement.
        const response = await writeAttemptWithDeadline(
          ctx,
          attemptSignal,
          Timing.writeAttemptDeadlineMs,
          (deadlineSignal) => session.writeFile(request, deadlineSignal),
        );
        return { response, peerClose };
      } catch (error) {
        failure = error;
        lastFailure = error;
      }
      signal?.throwIfAborted();
      peerClose.throwIfAborted();
      if (failure instanceof SessionEndedError) {
        selector.sessionEnded(session);
        continue;
      }
      if (failure instanceof PeerUnavailableError) {
        selector.peerFailed(failure, session);
        window.fail();
        continue;
      }
      await recoverOrThrow(ctx, window, failure, attemptSignal).catch(
        (error) => {
          signal?.throwIfAborted();
          peerClose.throwIfAborted();
          throw error;
        },
      );
      continue;
    }
    const grant = await grants.acquire(
      RelayCallKind.WriteChunk,
      signal,
      window.active ? window : undefined,
    );
    // A kept grant is returned without consulting the budget, and a back-off
    // sleep can wake late: no WriteFile starts after the window ran out.
    throwIfWindowUsedUp();
    const relay = ctx.relayFor(grant.origin);
    grants.streamStarted();
    try {
      const response = await relayCallWithDeadline(
        ctx,
        grant.id,
        signal,
        Timing.writeAttemptDeadlineMs,
        (options) => relay.writeFile(request, options),
      );
      return { response };
    } catch (error) {
      failure = error;
      lastFailure = error;
    } finally {
      grants.streamEnded();
    }
    signal?.throwIfAborted();
    // The control plane's 5-minute call limit is retryable for a write,
    // which the write_id rules make safe. The grant decision and the
    // recovery rules must see the same (wrapped) failure.
    const retryable = asRetryableDeadline(failure);
    lastFailure = retryable;
    grants.discardFor(retryable);
    await recoverOrThrow(ctx, window, retryable, signal);
  }
}

/**
 * Selects the transport of the next attempt. An active recovery window bounds
 * a peer selection, which can wait for a replacement session setup. At expiry
 * the write leaves the shared setup through the selector's waiter cancellation,
 * so the setup stops only when no other operation waits for it. A selection
 * that is due or settles at or after expiry ends with `lastFailure`, also
 * when it settles before the deadline timer runs.
 */
async function selectWithinWindow(
  ctx: OperationContext,
  selector: DataPathSelector,
  window: RecoveryWindow,
  signal: AbortSignal | undefined,
  lastFailure: unknown,
): Promise<PeerSession | undefined> {
  // A relay handle has no setup to wait for; the relay grant recovery bounds
  // its retry.
  if (!window.active || selector.transport === DataPathTransport.RELAY) {
    return selector.select(signal);
  }
  const { controller, dispose } = linkedController(signal);
  const deadline = new RecoveryDeadlineError(
    "the peer-to-peer setup outlasted the recovery window",
  );
  const throwIfExpired = (): void => {
    if (controller.signal.reason !== deadline && window.remainingMs() > 0) {
      return;
    }
    signal?.throwIfAborted();
    // Handle closure ends only an operation that still uses peer-to-peer.
    if (selector.transport === DataPathTransport.PEER_TO_PEER) {
      selector.peerCloseSignal.throwIfAborted();
    }
    throw lastFailure;
  };
  const stop = new AbortController();
  try {
    throwIfExpired();
    ctx.clock.sleep(window.remainingMs(), stop.signal).then(
      () => controller.abort(deadline),
      () => {},
    );
    let session;
    try {
      session = await selector.select(controller.signal);
    } catch (error) {
      throwIfExpired();
      throw error;
    }
    throwIfExpired();
    return session;
  } finally {
    stop.abort();
    dispose();
  }
}

function asRetryableDeadline(error: unknown): unknown {
  if (
    error instanceof Error &&
    "code" in error &&
    (error as { code: unknown }).code === Code.DeadlineExceeded
  ) {
    return new DataPathError("WriteFile call limit reached", {
      code: Code.DeadlineExceeded,
      cause: error,
    });
  }
  return error;
}
