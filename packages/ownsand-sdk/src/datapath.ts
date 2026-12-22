// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import {
  DataPathError,
  OwnSandConfigError,
  OwnSandHandleClosedError,
} from "./errors.ts";
import { DataPathTransport } from "@delino/ownsand-protos/v1/common_pb";
import { LogEvent, safeLog } from "./logger.ts";
import {
  PeerSendStalledError,
  PeerSession,
  PeerUnavailableError,
  SessionNotOpenError,
} from "./p2p/session.ts";
import type { PeerConnectionConstructor } from "./p2p/webrtc.ts";
import type { OperationContext } from "./relay/context.ts";

/** One shared peer session setup and the callers that wait for it. */
interface SessionSetup {
  /** Aborts the setup when the last waiting caller aborted. */
  readonly controller: AbortController;
  readonly promise: Promise<PeerSession | undefined>;
  /** Callers that still wait for the setup. */
  waiters: number;
}

/**
 * Rejects a forced `PEER_TO_PEER` transport without a WebRTC implementation
 * with an `OwnSandConfigError`. The client runs it before `CreateSandbox`, so
 * a create that can never produce a usable handle does not start a billable
 * sandbox; the selector runs it again when it is built.
 */
export function assertTransportAvailable(
  forced: DataPathTransport | undefined,
  Peer: PeerConnectionConstructor | undefined,
): void {
  if (forced === DataPathTransport.PEER_TO_PEER && Peer === undefined) {
    throw new OwnSandConfigError(
      "PEER_TO_PEER transport needs a WebRTC implementation",
    );
  }
}

/**
 * Selects the data path of one sandbox handle. With WebRTC available and no
 * forced transport, it opens one peer-to-peer session per handle and moves
 * the handle to the relay after peer setup or channel failure. An
 * `OpenSession` `failed_precondition` (a sandbox that is not `RUNNING`) uses
 * the relay for that attempt only. A relay-only handle never calls
 * `OpenSession`.
 */
export class DataPathSelector {
  readonly #ctx: OperationContext;
  readonly #Peer: PeerConnectionConstructor | undefined;
  readonly #forced: DataPathTransport | undefined;
  #session: PeerSession | undefined;
  #setup: SessionSetup | undefined;
  #onRelay: boolean;
  readonly #peerClose = new AbortController();

  constructor(
    ctx: OperationContext,
    Peer: PeerConnectionConstructor | undefined,
    forced: DataPathTransport | undefined,
  ) {
    this.#ctx = ctx;
    this.#Peer = Peer;
    this.#forced = forced;
    assertTransportAvailable(forced, Peer);
    this.#onRelay = forced === DataPathTransport.RELAY || Peer === undefined;
  }

  /** The transport that the handle uses now. */
  get transport(): DataPathTransport {
    return this.#onRelay
      ? DataPathTransport.RELAY
      : DataPathTransport.PEER_TO_PEER;
  }

  /** Ends work on any peer session of this handle, even a retired one. */
  get peerCloseSignal(): AbortSignal {
    return this.#peerClose.signal;
  }

  /** Cancels a peer attempt on caller abort or handle closure. */
  peerAttemptSignal(signal: AbortSignal | undefined): AbortSignal {
    return signal === undefined
      ? this.peerCloseSignal
      : AbortSignal.any([signal, this.peerCloseSignal]);
  }

  /** Observes handle closure while the handle still uses peer-to-peer. */
  watchPeerClose(onClose: (reason: unknown) => void): (() => void) | undefined {
    if (this.#onRelay) return;
    const signal = this.peerCloseSignal;
    if (signal.aborted) {
      onClose(signal.reason);
      return;
    }
    const onAbort = () => {
      // Another operation may have moved the handle to relay since this watch
      // began. The peer close signal still aborts to stop retired sessions.
      if (!this.#onRelay) onClose(signal.reason);
    };
    signal.addEventListener("abort", onAbort, { once: true });
    return () => signal.removeEventListener("abort", onAbort);
  }

  /**
   * Returns the peer session to use, or undefined for the relay. Concurrent
   * callers share one session setup. The setup has its own abort signal, so
   * the first caller's signal does not decide the outcome for the others: it
   * is cancelled only when every caller that waits for it has aborted. Each
   * caller still ends promptly with its own abort reason. A closed handle
   * rejects with `OwnSandHandleClosedError` before it starts a setup; the
   * relay path keeps serving.
   */
  async select(
    signal: AbortSignal | undefined,
  ): Promise<PeerSession | undefined> {
    if (this.#onRelay) {
      return undefined;
    }
    this.peerCloseSignal.throwIfAborted();
    const session = this.#session;
    const terminalError = session?.terminalError;
    if (session !== undefined && terminalError === undefined) {
      return session;
    }
    signal?.throwIfAborted();
    // A partial send can stall after every affected operation has canceled.
    // Only live operations on that session report the stall as a peer failure.
    if (
      terminalError instanceof PeerUnavailableError &&
      !(terminalError instanceof PeerSendStalledError) &&
      this.#forced !== DataPathTransport.PEER_TO_PEER
    ) {
      this.peerFailed(terminalError, session);
      return undefined;
    }
    let setup = this.#setup;
    let run: (() => void) | undefined;
    if (setup === undefined) {
      ({ setup, run } = this.#createSetup());
      this.#setup = setup;
    }
    // Register the caller before the setup runs: the setup calls user code (an
    // access token callback) synchronously, and that code can abort the caller
    // or close the handle before this method regains control. Both must find
    // the published setup and the waiting caller.
    const joined = this.#join(setup, signal);
    run?.();
    return joined;
  }

  /**
   * Creates a setup that does not run yet. The caller publishes it, joins it
   * and then calls `run`; the setup clears itself from `#setup` when it
   * settles.
   */
  #createSetup(): { setup: SessionSetup; run: () => void } {
    const controller = new AbortController();
    const { promise, resolve, reject } = Promise.withResolvers<
      PeerSession | undefined
    >();
    const setup: SessionSetup = { controller, waiters: 0, promise };
    const clear = () => {
      if (this.#setup === setup) {
        this.#setup = undefined;
      }
    };
    const run = () => {
      this.#open(controller.signal).then(
        (session) => {
          const { signal } = controller;
          if (session !== undefined && !signal.aborted && !this.#onRelay) {
            // The logger can cancel the last waiter or close the handle.
            // Keep the session private until the callback returns.
            this.#log(DataPathTransport.PEER_TO_PEER);
          }
          // A cancelled setup never fulfills, also without a session: the
          // logger of the relay selection runs inside the setup and can close
          // the handle before the waiters learn that they use the relay.
          if (signal.aborted) {
            clear();
            session?.close();
            reject(signal.reason);
            return;
          }
          if (session !== undefined) {
            if (this.#onRelay) {
              // A late failure of an old session committed the relay while
              // this setup was opening. Installing the session would give the
              // waiters a peer while every later operation uses the relay, so
              // close the unused session and let the waiters use the relay.
              clear();
              session.close();
              resolve(undefined);
              return;
            }
            this.#session = session;
          }
          clear();
          resolve(session);
        },
        (error: unknown) => {
          clear();
          reject(error);
        },
      );
    };
    return { setup, run };
  }

  /** Waits for a shared setup until it settles or the caller aborts. */
  #join(
    setup: SessionSetup,
    signal: AbortSignal | undefined,
  ): Promise<PeerSession | undefined> {
    setup.waiters++;
    if (signal === undefined) {
      // A caller without a signal never aborts, so the setup is never
      // cancelled while it waits.
      return setup.promise;
    }
    return new Promise<PeerSession | undefined>((resolve, reject) => {
      const onAbort = () => {
        if (--setup.waiters === 0) {
          // No caller waits any more: cancel the setup, and let the next
          // caller start a fresh one even while this one winds down.
          if (this.#setup === setup) {
            this.#setup = undefined;
          }
          setup.controller.abort(signal.reason);
        }
        reject(signal.reason);
      };
      signal.addEventListener("abort", onAbort, { once: true });
      setup.promise.then(
        (session) => {
          signal.removeEventListener("abort", onAbort);
          resolve(session);
        },
        (error: unknown) => {
          signal.removeEventListener("abort", onAbort);
          reject(error);
        },
      );
    });
  }

  async #open(signal: AbortSignal): Promise<PeerSession | undefined> {
    try {
      return await PeerSession.open(this.#ctx, this.#Peer!, signal);
    } catch (error) {
      if (signal.aborted) {
        // Every caller aborted, or the handle closed. The cancelled setup is
        // not a peer failure, so the handle stays on peer-to-peer. A close
        // ends every waiter with the closed error, also when a transport
        // reported the abort as another error such as Canceled.
        throw signal.reason instanceof OwnSandHandleClosedError
          ? signal.reason
          : error;
      }
      if (error instanceof SessionNotOpenError) {
        // The sandbox is not RUNNING (for example PAUSED, where an AttachExec
        // still works on the relay). Use the relay for this attempt only: the
        // handle stays on peer-to-peer, so the next operation calls
        // OpenSession again. A forced PEER_TO_PEER transport returns the
        // failed_precondition error.
        if (this.#forced === DataPathTransport.PEER_TO_PEER) {
          throw error.cause;
        }
        return undefined;
      }
      if (error instanceof PeerUnavailableError) {
        this.peerFailed(error);
        return undefined;
      }
      throw error;
    }
  }

  /**
   * The peer path failed; the handle moves to the relay. A closed handle is
   * the exception: closing the session ends its streams with the same
   * `PeerUnavailableError` as a channel failure, but the close is not a peer
   * failure. An operation in flight at the close therefore ends with
   * `OwnSandHandleClosedError` (also on a forced `PEER_TO_PEER` transport),
   * and the handle stays on peer-to-peer so later operations reject with the
   * same error.
   *
   * `session` is the session that the failing operation used; the setup of a
   * session that failed to open passes none. A failure of a session that the
   * handle has already replaced is late news: it retires nothing, so the
   * healthy replacement stays installed for other operations. A forced
   * `PEER_TO_PEER` transport still returns the failure to the caller of the
   * old session, and an automatic handle still moves to the relay.
   */
  peerFailed(cause: unknown, session?: PeerSession): void {
    this.peerCloseSignal.throwIfAborted();
    if (session === undefined || this.#session === session) {
      this.#session?.close();
      this.#session = undefined;
    }
    if (this.#forced === DataPathTransport.PEER_TO_PEER) {
      throw new DataPathError("peer-to-peer data path failed", {
        code: Code.Unavailable,
        cause,
      });
    }
    if (!this.#onRelay) {
      this.#onRelay = true;
      this.#log(DataPathTransport.RELAY);
    }
  }

  /**
   * The agent ended `session`; the next operation opens a new one. A late end
   * of a session that the handle already replaced keeps the replacement.
   */
  sessionEnded(session: PeerSession): void {
    if (this.#session === session) {
      this.#session = undefined;
    }
  }

  /**
   * Closes the handle: it closes the session, if any, and cancels the setup
   * in flight. Every caller that waits for that setup ends with
   * `OwnSandHandleClosedError`, and a session that the setup still opens is
   * closed and never installed. Later peer-to-peer calls of `select` reject
   * with the same error. It is idempotent and also works with no session.
   */
  close(): void {
    if (this.peerCloseSignal.aborted) return;
    const reason = new OwnSandHandleClosedError();
    this.#peerClose.abort(reason);
    const setup = this.#setup;
    this.#setup = undefined;
    setup?.controller.abort(reason);
    this.#session?.close();
    this.#session = undefined;
  }

  #log(transport: DataPathTransport): void {
    safeLog(this.#ctx.logger, {
      event: LogEvent.TransportSelected,
      sandboxId: this.#ctx.sandboxId,
      transport: DataPathTransport[transport],
    });
  }
}
