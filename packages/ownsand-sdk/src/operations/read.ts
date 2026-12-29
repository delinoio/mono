// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import type { DataPathSelector } from "../datapath.ts";
import { newBindingSalt, readFileBinding, requestDigest } from "../digest.ts";
import { DataPathError, OwnSandError } from "../errors.ts";
import { RelayOperationKind } from "@delino/ownsand-protos/v1/common_pb";
import {
  type FileReadEvent,
  type ReadFileRequest,
  ReadFileRequestSchema,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import { PeerUnavailableError, SessionEndedError } from "../p2p/session.ts";
import type { OperationContext } from "../relay/context.ts";
import { GrantKeeper, RelayCallKind } from "../relay/grant.ts";
import { RecoveryWindow } from "../relay/recovery.ts";
import { watchedRelayStream } from "../relay/stream.ts";
import {
  checkedChunkEnd,
  isExpiredRead,
  isNotFound,
  recoverOrThrow,
} from "./common.ts";

/** A relay stream that ended with OK before `accepted`: not a rotation. */
class UnacceptedStreamEnd extends OwnSandError {
  override name = "UnacceptedStreamEnd";
}

/**
 * Reads a guest file in chunks. It generates the `read_id` and salt after
 * transport selection succeeds, right before the first request is sent: the
 * agent admits an operation ID only while its UUID v7 timestamp is less than
 * 15 minutes old, and peer setup can take longer. Once a request is sent, it
 * continues every interrupted or rotated stream from the next undelivered
 * offset with the same `read_id`, and never delivers a byte twice. A `read_id`
 * that expired and a path that does not exist are visible `not_found` errors
 * with their own messages.
 */
export async function* runReadFile(
  ctx: OperationContext,
  selector: DataPathSelector,
  path: string,
  startOffset: bigint,
  signal: AbortSignal | undefined,
): AsyncGenerator<Uint8Array, bigint> {
  let next = startOffset;
  // The identity of the read. It is minted again after each transport
  // selection until the first request is sent, and it never changes after.
  let readId = "";
  let salt = newBindingSalt();
  let grants: GrantKeeper | undefined;
  let requestSent = false;
  const base = (): ReadFileRequest =>
    create(ReadFileRequestSchema, {
      organizationId: ctx.organizationId,
      sandboxId: ctx.sandboxId,
      readId,
      path,
      bindingSalt: salt,
      offset: next,
    });
  const mintIdentity = (): GrantKeeper => {
    readId = ctx.ids.next();
    salt = newBindingSalt();
    return new GrantKeeper(
      ctx,
      RelayOperationKind.READ_FILE,
      readId,
      requestDigest(readFileBinding(base())),
    );
  };
  const window = new RecoveryWindow(ctx.clock);

  for (;;) {
    signal?.throwIfAborted();
    const session = await selector.select(signal);
    // Peer setup can outlast the agent's 15-minute admission window for an
    // operation ID, so a read that has sent no request takes a fresh identity
    // now that the transport is ready.
    if (grants === undefined || !requestSent) grants = mintIdentity();
    const onRelay = session === undefined;
    const peerClose = onRelay ? undefined : selector.peerCloseSignal;
    const attemptSignal = onRelay ? signal : selector.peerAttemptSignal(signal);
    const checkPeer = () => {
      if (peerClose === undefined) return;
      signal?.throwIfAborted();
      peerClose.throwIfAborted();
    };
    let events: AsyncIterable<FileReadEvent | undefined>;
    if (onRelay) {
      const grant = await grants.acquire(
        RelayCallKind.ServerStream,
        signal,
        window.active ? window : undefined,
      );
      const relay = ctx.relayFor(grant.origin);
      grants.streamStarted();
      requestSent = true;
      const request = base();
      events = (async function* () {
        for await (const response of watchedRelayStream(
          ctx,
          grant.id,
          signal,
          (options) => relay.readFile(request, options),
          {
            window,
            isAccepted: (response) =>
              response.event?.event?.case === "accepted",
          },
          undefined,
          (response) => response.event?.event?.case === "end",
        )) {
          yield response.event;
        }
      })();
    } else {
      requestSent = true;
      events = session.readFile(base(), attemptSignal);
    }

    let accepted = false;
    let yieldingChunk = false;
    let peerEnded = false;
    let failure: unknown;
    try {
      eventsLoop: for await (const event of events) {
        checkPeer();
        const e = event?.event;
        switch (e?.case) {
          case "accepted":
            accepted = true;
            window.pause();
            break;
          case "chunk": {
            const { offset, data } = e.value;
            const end = checkedChunkEnd(offset, data.length, "file read");
            if (offset > next) {
              throw new DataPathError(
                "file chunk skips bytes that were not delivered",
                { code: Code.DataLoss },
              );
            }
            if (end > next) {
              const fresh = data.subarray(Number(next - offset));
              next = end;
              window.end();
              yieldingChunk = true;
              yield fresh;
              yieldingChunk = false;
            }
            break;
          }
          case "end":
            if (e.value.sizeBytes !== next) {
              throw new DataPathError(
                "file read ended at a size that differs from the delivered bytes",
                { code: Code.DataLoss },
              );
            }
            window.end();
            if (onRelay) {
              grants.streamEnded();
              return next;
            }
            peerEnded = true;
            break eventsLoop;
          default:
            // `keepalive` and cases of a newer schema.
            break;
        }
      }
      if (peerEnded) {
        // Leaving the event loop awaits stream cleanup. Check again before
        // returning completion to the reader.
        checkPeer();
        return next;
      }
      if (onRelay) grants.streamEnded();
      if (onRelay && accepted) {
        window.end();
        continue;
      }
      failure = new UnacceptedStreamEnd(
        "read stream ended before the agent accepted it",
      );
    } catch (error) {
      if (onRelay) grants.streamEnded();
      // An iterator.throw() at the chunk yield closes the event stream before
      // reaching this catch. Propagate the caller's value before classifying it.
      if (yieldingChunk) throw error;
      checkPeer();
      if (error instanceof DataPathError) throw error;
      failure = error;
    }

    signal?.throwIfAborted();
    if (failure instanceof SessionEndedError) {
      if (session !== undefined) selector.sessionEnded(session);
      continue;
    }
    if (failure instanceof PeerUnavailableError) {
      selector.peerFailed(failure, session);
      window.fail();
      continue;
    }
    if (isExpiredRead(failure)) {
      throw new DataPathError("the file read expired", {
        code: Code.NotFound,
        cause: failure,
      });
    }
    if (isNotFound(failure)) {
      // A missing path: keep the guest's message ("file does not exist") and
      // the original error as the cause.
      throw new DataPathError(failure.rawMessage, {
        code: Code.NotFound,
        cause: failure,
      });
    }
    if (onRelay) grants.discardFor(failure);
    await recoverOrThrow(ctx, window, failure, attemptSignal).catch((error) => {
      checkPeer();
      throw error;
    });
  }
}
