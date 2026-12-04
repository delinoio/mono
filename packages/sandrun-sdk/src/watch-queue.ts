// SPDX-License-Identifier: Apache-2.0
import type { CallOptions } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import type {
  Request,
  Runner,
  WatchQueueRequestSchema,
  WatchQueueResponse,
} from "@delino/sandrun-protos/v1/work_pb";
import { backoffMs } from "./backoff.ts";
import { type Clock, systemClock } from "./clock.ts";
import { isRetryableStreamError } from "./errors.ts";
import {
  type StreamCancellation,
  withStreamCancellation,
} from "./stream-cancellation.ts";

/** Kinds of the events of `watchQueue`. */
export enum WatchQueueEventKind {
  /** A request was in the snapshot, or was created or changed. */
  Request = "request",
  /** A runner was in the snapshot, or was created or changed. */
  Runner = "runner",
  /**
   * The stream sent every non-terminal request and runner. The items since
   * the last `Gap` (or since the start) are the complete current state.
   */
  SnapshotComplete = "snapshot_complete",
  /**
   * The stream ended and the helper opened a new one. Changes between the
   * two streams are lost: the new stream sends a new snapshot, so the
   * caller drops the state that it built and rebuilds it from the events
   * up to the next `SnapshotComplete`.
   */
  Gap = "gap",
}

export type WatchQueueEvent =
  | { kind: WatchQueueEventKind.Request; request: Request }
  | { kind: WatchQueueEventKind.Runner; runner: Runner }
  | { kind: WatchQueueEventKind.SnapshotComplete }
  | {
      kind: WatchQueueEventKind.Gap;
      /**
       * Consecutive streams that ended before their snapshot was complete,
       * including the last one; 0 after a stream that delivered it.
       */
      failures: number;
      /** The wait before the reconnect, in milliseconds. */
      delayMs: number;
      /** The error that ended the previous stream; undefined for a clean end. */
      cause: unknown;
    };

/** The part of the `WorkService` client that `watchQueue` uses. */
export interface WatchQueueCaller {
  watchQueue(
    request: MessageInitShape<typeof WatchQueueRequestSchema>,
    options?: CallOptions,
  ): AsyncIterable<WatchQueueResponse>;
}

export interface WatchQueueOptions {
  organizationId: string;
  /** Ends the iteration without an error. */
  signal?: AbortSignal;
  /** Time source. Default: the system clock. */
  clock?: Clock;
}

/**
 * Streams the queue of an organization and reconnects after each stream end.
 * The server ends every stream before 14 minutes, so a live view needs this.
 *
 * - After a clean stream end or a retryable failure, it waits with
 *   exponential backoff (1 second, doubled after each attempt that ended
 *   before its snapshot was complete, at most 30 seconds), yields a `Gap`
 *   event and opens a new stream. A stream that delivered its snapshot
 *   resets the backoff.
 * - Keepalive messages are not yielded.
 * - A status that is the server's answer (for example `permission_denied`
 *   or `not_found`) ends the iteration with that `ConnectError`.
 * - Calling `return()` or breaking out of the loop closes the active stream,
 *   including during a pending read. If closing fails, the iterator rejects
 *   with that error and ends.
 * - Calling `throw(value)` at a yielded event ends the iterator and rejects
 *   with that value, even if closing the stream fails.
 * - Aborting the signal closes the stream and ends the iteration without
 *   an error. The helper discards any buffered responses after abort.
 */
export function watchQueue(
  work: WatchQueueCaller,
  options: WatchQueueOptions,
): AsyncGenerator<WatchQueueEvent, void, undefined> {
  return withStreamCancellation(options.signal, (cancellation) =>
    queueEvents(work, options, cancellation),
  );
}

async function* queueEvents(
  work: WatchQueueCaller,
  options: WatchQueueOptions,
  { signal, read, wait }: StreamCancellation,
): AsyncGenerator<WatchQueueEvent, void, undefined> {
  const clock = options.clock ?? systemClock;
  // Read once: the caller can edit its options object while the watch runs,
  // and every reconnect must keep watching the original organization.
  const organizationId = options.organizationId;
  const consumerThrow = Symbol("consumer throw");
  let failures = 0;
  while (!signal.aborted) {
    let cause: unknown;
    let consumerError: unknown;
    let snapshotComplete = false;
    try {
      const stream = work.watchQueue({ organizationId }, { signal });
      for await (const message of read(stream)) {
        if (signal.aborted) {
          return;
        }
        const event = message.event;
        let output: WatchQueueEvent | undefined;
        switch (event.case) {
          case "request":
            output = {
              kind: WatchQueueEventKind.Request,
              request: event.value,
            };
            break;
          case "runner":
            output = { kind: WatchQueueEventKind.Runner, runner: event.value };
            break;
          case "snapshotComplete":
            snapshotComplete = true;
            failures = 0;
            output = { kind: WatchQueueEventKind.SnapshotComplete };
            break;
          default:
            // Keepalives and events of a newer schema carry no state.
            break;
        }
        if (output !== undefined) {
          try {
            yield output;
          } catch (error) {
            // Unwind the upstream iterator before propagating the caller's value.
            consumerError = error;
            throw consumerThrow;
          }
        }
        // The caller can abort while the generator is paused at a yield.
        if (signal.aborted) {
          return;
        }
      }
    } catch (error) {
      if (error === consumerThrow) {
        throw consumerError;
      }
      if (signal.aborted) {
        return;
      }
      if (!isRetryableStreamError(error)) {
        throw error;
      }
      cause = error;
    }
    if (signal.aborted) {
      return;
    }
    if (!snapshotComplete) {
      failures++;
    }
    const delayMs = backoffMs(failures - 1);
    try {
      await wait(() => clock.sleep(delayMs, signal));
    } catch (error) {
      if (signal.aborted) {
        return;
      }
      throw error;
    }
    if (signal.aborted) {
      return;
    }
    yield {
      kind: WatchQueueEventKind.Gap,
      failures,
      delayMs,
      cause,
    };
  }
}
