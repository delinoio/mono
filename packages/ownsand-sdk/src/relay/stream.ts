// SPDX-License-Identifier: Apache-2.0
import { ACTIVITY_HEADER, RELAY_GRANT_HEADER } from "../connection.ts";
import { Code } from "@connectrpc/connect";
import {
  DataPathError,
  OwnSandError,
  RelayStreamCompletedError,
} from "../errors.ts";
import { type OperationContext, Timing } from "./context.ts";
import type { RecoveryWindow } from "./recovery.ts";

/**
 * A relay stream that received no byte of its response body for the idle
 * limit. The SDK cancels it and treats it as a transport interruption.
 */
export class StreamIdleError extends OwnSandError {
  override name = "StreamIdleError";
}

/**
 * A recovery continuation that the agent did not accept before the recovery
 * window ended. The SDK cancels the stream; it is a `DataPathError` with the
 * Connect code `unavailable`, like an `AuthorizeRelay` call that gets no
 * response within the window. The window has no time left, so the operation
 * ends with it.
 */
export class AcceptanceDeadlineError extends DataPathError {
  override name = "AcceptanceDeadlineError";

  constructor(message: string, options: { cause?: unknown } = {}) {
    super(message, { code: Code.Unavailable, cause: options.cause });
  }
}

/**
 * Marks a relay stream's terminal event (for example `exited`, `failed`,
 * `sandboxEnded` or the end of a file read). A consumer that returns after
 * it has the stream's outcome, so the SDK logs the call as completed (`ok`)
 * and not as cancelled.
 */
export type TerminalEvent<T> = (value: T) => boolean;

/**
 * Bounds a recovery continuation by the time left in its recovery window
 * until the agent accepts the stream. Frames before `accepted` (for example a
 * relay `keepalive`) do not extend the bound.
 */
export interface AcceptanceBound<T> {
  window: RecoveryWindow;
  /** Reports whether the response is the `accepted` event. */
  isAccepted: (value: T) => boolean;
}

/** A WriteFile attempt that passed its SDK-side deadline. */
export class AttemptDeadlineError extends OwnSandError {
  override name = "AttemptDeadlineError";
}

export interface CallOptions {
  signal: AbortSignal;
  headers: Record<string, string>;
}

/**
 * Creates a controller that aborts with the caller signal's reason. The
 * caller must call `dispose` when the call ends; otherwise the abort listener
 * stays on a long-lived caller signal for every call.
 */
export function linkedController(signal: AbortSignal | undefined): {
  controller: AbortController;
  dispose: () => void;
} {
  const controller = new AbortController();
  if (!signal) {
    return { controller, dispose: () => {} };
  }
  if (signal.aborted) {
    controller.abort(signal.reason);
    return { controller, dispose: () => {} };
  }
  const onAbort = () => controller.abort(signal.reason);
  signal.addEventListener("abort", onAbort, { once: true });
  return {
    controller,
    dispose: () => signal.removeEventListener("abort", onAbort),
  };
}

/**
 * Tells a relay stream that its consumer no longer holds an event. A consumer
 * that leaves its iteration early (`break`, `return` or an exception in the
 * loop body) releases the hold, so the idle limit starts again for the
 * suspended stream instead of treating the last event as held forever. The
 * release is forward-only: a released hold never becomes active again.
 */
export class ConsumerHold {
  #released = false;
  #claimed: boolean;
  readonly #listeners = new Set<() => void>();
  readonly #claimListeners = new Set<() => void>();

  /**
   * A hold starts claimed. An exec handle that starts its stream before the
   * caller iterates creates an unclaimed hold: the event that the stream
   * yielded ahead of any reader is not held by anyone, so the idle limit
   * still applies to it until the first reader claims it.
   */
  constructor(options: { claimed?: boolean } = {}) {
    this.#claimed = options.claimed ?? true;
  }

  get released(): boolean {
    return this.#released;
  }

  /** Whether a consumer holds the current event, so the idle clock pauses. */
  get active(): boolean {
    return this.#claimed && !this.#released;
  }

  /**
   * The first reader takes the event that the stream yielded ahead of it.
   * The claim listeners run after the hold is active, once per claim, so the
   * stream can still end an attempt whose idle limit passed while nobody held
   * the event.
   */
  claim(): void {
    if (this.#claimed) {
      return;
    }
    this.#claimed = true;
    for (const listener of [...this.#claimListeners]) {
      listener();
    }
  }

  release(): void {
    if (this.#released) {
      return;
    }
    this.#released = true;
    for (const listener of [...this.#listeners]) {
      listener();
    }
  }

  /** Registers a claim listener and returns the function that removes it. */
  onClaim(listener: () => void): () => void {
    this.#claimListeners.add(listener);
    return () => {
      this.#claimListeners.delete(listener);
    };
  }

  /** Registers a release listener and returns the function that removes it. */
  onRelease(listener: () => void): () => void {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }
}

/**
 * Runs one relay server stream with the grant header, byte activity
 * tracking and the idle limit. The idle clock runs only while the SDK waits
 * for the stream, not while the caller holds an event. While the recovery
 * window of `bound` is active, the stream also ends when the window's
 * remaining time passes before the agent accepts it. When the consumer
 * releases `hold` (it left its iteration early), the held event no longer
 * pauses the idle clock: the call is aborted after the idle limit and the
 * stream's timers and listeners are released even if nobody resumes the
 * generator. A caller abort releases them the same way while an event is
 * held. The first claim of an unclaimed `hold` at or after the idle cutoff
 * ends the attempt with the idle error instead of pausing the clock. After the
 * idle limit cancelled the call, the stream delivers no further frame and does
 * not report a clean end as normal, unless a terminal event was already
 * delivered: it throws `StreamIdleError`.
 */
export async function* watchedRelayStream<T>(
  ctx: OperationContext,
  grantId: string,
  callerSignal: AbortSignal | undefined,
  open: (options: CallOptions) => AsyncIterable<T>,
  bound?: AcceptanceBound<T>,
  hold?: ConsumerHold,
  isTerminal?: TerminalEvent<T>,
): AsyncGenerator<T> {
  const clock = ctx.clock;
  const { controller: call, dispose: unlink } = linkedController(callerSignal);
  const stopWatch = new AbortController();
  let lastActivity = clock.now();
  let holding = false;
  let idleFired = false;
  // The last event that the stream yielded was a terminal event.
  let terminalYielded = false;
  // The consumer received a terminal event and resumed the stream.
  let terminalDelivered = false;
  // The idle clock is paused while the consumer holds an event.
  const isHeld = () => holding && (hold === undefined || hold.active);
  // Ends the attempt with the idle error. Both the watcher and the activity
  // callback use it, and it is safe to call more than once.
  const expireIdle = () => {
    idleFired = true;
    call.abort(new StreamIdleError("relay stream idle limit reached"));
    if (holding) {
      // The consumer abandoned the iteration, so the generator stays
      // suspended at its `yield` and its `finally` does not run until
      // someone resumes it. Release what the stream holds now; the
      // later `finally` repeats both calls harmlessly.
      registration.dispose();
      unlink();
    }
  };
  const registration = ctx.activity.register(() => {
    // Bytes that arrive at or after the cutoff, before the watcher's overdue
    // timer callback has run, must not extend the stream: the attempt already
    // reached its idle limit. Activity before the cutoff still extends it.
    if (
      !idleFired &&
      !isHeld() &&
      clock.now() >= lastActivity + Timing.streamIdleMs
    ) {
      expireIdle();
      return;
    }
    lastActivity = clock.now();
  });
  // The first reader of an unclaimed hold takes an event that nobody held, so
  // the idle limit ran while it waited. A claim at or after the cutoff,
  // before the watcher's overdue timer callback has run, must not pause the
  // clock: the claim would make the watcher sleep another full idle period
  // and the silent attempt would outlive its limit. The attempt ends now and
  // the reader continues through the relay recovery path.
  const offClaim = hold?.onClaim(() => {
    if (
      holding &&
      !idleFired &&
      clock.now() >= lastActivity + Timing.streamIdleMs
    ) {
      expireIdle();
    }
  });
  // A release wakes the watcher's sleep so that it recomputes its wait.
  let wake = new AbortController();
  const offRelease = hold?.onRelease(() => {
    lastActivity = clock.now();
    wake.abort();
  });
  const watcher = (async () => {
    for (;;) {
      const wait = isHeld()
        ? Timing.streamIdleMs
        : lastActivity + Timing.streamIdleMs - clock.now();
      if (wait <= 0) {
        expireIdle();
        return;
      }
      try {
        await clock.sleep(
          wait,
          AbortSignal.any([stopWatch.signal, call.signal, wake.signal]),
        );
      } catch {
        if (stopWatch.signal.aborted || call.signal.aborted) {
          if (holding && !stopWatch.signal.aborted) {
            // The caller cancelled the call while the consumer holds or has
            // abandoned an event, so the generator is suspended at its
            // `yield` and its `finally` does not run until someone resumes
            // it. Release the registration and the caller-signal listener
            // now; the later `finally` repeats both calls harmlessly.
            registration.dispose();
            unlink();
          }
          return;
        }
        // A release woke the sleep: arm a new wake signal and look again.
        wake = new AbortController();
      }
    }
  })().catch(() => {});
  // The acceptance bound applies only to a continuation in recovery, and ends
  // when the agent accepts it, the window ends (delivered data) or the stream
  // closes. The timer re-reads the window, so a clock that pauses or an
  // ended window never aborts an accepted or recovered stream.
  const acceptanceBound = bound?.window.active === true ? bound : undefined;
  const stopDeadline = new AbortController();
  const acceptanceDeadlineMessage =
    "relay continuation not accepted within the recovery window";
  const deadline = acceptanceBound
    ? (async () => {
        for (;;) {
          const left = acceptanceBound.window.remainingMs();
          if (!Number.isFinite(left)) {
            return;
          }
          if (left <= 0) {
            call.abort(new AcceptanceDeadlineError(acceptanceDeadlineMessage));
            return;
          }
          await clock.sleep(left, stopDeadline.signal);
        }
      })().catch(() => {})
    : undefined;
  // True when the acceptance window is spent while the continuation is still
  // unaccepted, the stream is not already stopped and the caller has not
  // cancelled (caller cancellation keeps precedence).
  const acceptanceExpired = (): boolean =>
    acceptanceBound !== undefined &&
    !stopDeadline.signal.aborted &&
    !callerSignal?.aborted &&
    acceptanceBound.window.remainingMs() <= 0;
  try {
    const iterator = open({
      signal: call.signal,
      headers: {
        [RELAY_GRANT_HEADER]: grantId,
        [ACTIVITY_HEADER]: registration.id,
      },
    })[Symbol.asyncIterator]();
    for (;;) {
      let result: IteratorResult<T>;
      try {
        result = await iterator.next();
      } catch (error) {
        if (
          !callerSignal?.aborted &&
          call.signal.reason instanceof AcceptanceDeadlineError
        ) {
          throw new AcceptanceDeadlineError(call.signal.reason.message, {
            cause: error,
          });
        }
        // The rejection can settle at or after the cutoff before the timer
        // callback has run; the unaccepted continuation is still late.
        if (acceptanceExpired()) {
          const expired = new AcceptanceDeadlineError(
            acceptanceDeadlineMessage,
            { cause: error },
          );
          call.abort(expired);
          throw expired;
        }
        if (idleFired && !callerSignal?.aborted) {
          throw new StreamIdleError("relay stream idle limit reached", {
            cause: error,
          });
        }
        throw error;
      }
      if (result.done) {
        // A clean end at or after the cutoff, before the timer callback ran,
        // is not an accepted continuation either.
        if (acceptanceExpired()) {
          const expired = new AcceptanceDeadlineError(
            acceptanceDeadlineMessage,
          );
          call.abort(expired);
          throw expired;
        }
        // A receive that was already in progress when the idle limit cancelled
        // the call can still end cleanly. That end is not a rotation. A caller
        // that already has the terminal event lost nothing.
        if (idleFired && !terminalDelivered && !callerSignal?.aborted) {
          throw new StreamIdleError("relay stream idle limit reached");
        }
        return;
      }
      // A frame that arrives after the caller cancelled is discarded for
      // every stream, not only one bounded by a recovery window. The
      // `finally` below still cleans up the response iterator.
      callerSignal?.throwIfAborted();
      lastActivity = clock.now();
      if (acceptanceBound && !stopDeadline.signal.aborted) {
        const reason = call.signal.reason;
        if (reason instanceof AcceptanceDeadlineError) {
          throw reason;
        }
        // A frame can reach this handler before the deadline timer fires.
        if (acceptanceBound.window.remainingMs() <= 0) {
          const error = new AcceptanceDeadlineError(acceptanceDeadlineMessage);
          call.abort(error);
          throw error;
        }
      }
      // The receive can also resolve with a frame after the idle limit
      // cancelled the call. The attempt has ended, so the frame is discarded,
      // also a terminal event: recovery continues from the delivered offsets.
      if (idleFired) {
        throw new StreamIdleError("relay stream idle limit reached");
      }
      if (acceptanceBound && !stopDeadline.signal.aborted) {
        if (acceptanceBound.isAccepted(result.value)) {
          // Pause the recovery clock at the check that proved acceptance was
          // timely. The consumer's own `pause()` runs after an unknown
          // scheduling delay and is a no-op once the clock is paused here.
          acceptanceBound.window.pause();
          stopDeadline.abort();
        }
      }
      holding = true;
      terminalYielded = isTerminal?.(result.value) === true;
      yield result.value;
      terminalDelivered ||= terminalYielded;
      terminalYielded = false;
      holding = false;
      // A consumer that released the hold already restarted the idle clock at
      // the release. Resuming later (for example `wait()` after an early
      // loop exit) must not restart it again without new response bytes; the
      // activity registration still extends the clock when bytes arrive. An
      // attempt that already reached its idle limit has no clock to restart.
      if (!hold?.released && !idleFired) {
        lastActivity = clock.now();
      }
    }
  } finally {
    stopWatch.abort();
    offRelease?.();
    offClaim?.();
    stopDeadline.abort();
    registration.dispose();
    // A consumer that returns right after the terminal event has the outcome
    // of the call: the stream is complete, not abandoned. The distinct reason
    // lets the RPC logger record `ok`. A call that already ended for another
    // reason (a caller abort, the idle limit) keeps that reason.
    call.abort(
      terminalYielded && !call.signal.aborted
        ? new RelayStreamCompletedError(
            "relay stream closed after its terminal event",
          )
        : new OwnSandError("relay stream closed"),
    );
    await watcher;
    await deadline;
    unlink();
  }
}

/** Runs one unary relay call with the grant header and a deadline. */
export function relayCallWithDeadline<T>(
  ctx: OperationContext,
  grantId: string,
  callerSignal: AbortSignal | undefined,
  deadlineMs: number,
  call: (options: CallOptions) => Promise<T>,
): Promise<T> {
  return writeAttemptWithDeadline(ctx, callerSignal, deadlineMs, (signal) =>
    call({ signal, headers: { [RELAY_GRANT_HEADER]: grantId } }),
  );
}

/**
 * Runs one WriteFile attempt, on either transport, with a deadline on the
 * monotonic clock. The signal that `attempt` receives aborts with the caller
 * signal's reason or, at the deadline, with `AttemptDeadlineError`. A response
 * that is handled at or after the deadline is discarded, also when the timer
 * has not run yet, and the caller's cancellation takes precedence.
 */
export async function writeAttemptWithDeadline<T>(
  ctx: OperationContext,
  callerSignal: AbortSignal | undefined,
  deadlineMs: number,
  attempt: (signal: AbortSignal) => Promise<T>,
): Promise<T> {
  const { controller, dispose: unlink } = linkedController(callerSignal);
  const stopTimer = new AbortController();
  const deadline = ctx.clock.now() + deadlineMs;
  const deadlineError = new AttemptDeadlineError("WriteFile attempt deadline");
  const timer = ctx.clock
    .sleep(deadlineMs, stopTimer.signal)
    .then(() => controller.abort(deadlineError))
    .catch(() => {});
  let response: T;
  try {
    try {
      response = await attempt(controller.signal);
    } catch (error) {
      if (
        !callerSignal?.aborted &&
        controller.signal.reason === deadlineError
      ) {
        throw new AttemptDeadlineError(deadlineError.message, { cause: error });
      }
      throw error;
    }
    callerSignal?.throwIfAborted();
    // A response can reach this handler before an overdue timer callback.
    if (
      controller.signal.reason === deadlineError ||
      ctx.clock.now() >= deadline
    ) {
      controller.abort(deadlineError);
      throw deadlineError;
    }
  } finally {
    stopTimer.abort();
    await timer;
    unlink();
  }
  // Waiting for the timer to stop yields to other tasks, so the caller can
  // cancel after the check above. A response consumed after that cancellation
  // would let the operation succeed although the caller gave up.
  callerSignal?.throwIfAborted();
  return response;
}
