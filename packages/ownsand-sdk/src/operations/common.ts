// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  classifyFailure,
  DataPathError,
  FailureClass,
  MissingSandboxError,
  retryAfterMs,
} from "../errors.ts";
import {
  SandboxEndReason,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { LogEvent, safeLog } from "../logger.ts";
import type { OperationContext } from "../relay/context.ts";
import { Timing } from "../relay/context.ts";
import type { RecoveryWindow } from "../relay/recovery.ts";
import { linkedController } from "../relay/stream.ts";

const MAX_CHUNK_END = 2n ** 63n - 1n;

/** Checks a received chunk's byte range before the SDK uses its offset. */
export function checkedChunkEnd(
  offset: bigint,
  length: number,
  operation: "exec output" | "file read",
): bigint {
  const end = offset + BigInt(length);
  if (offset < 0n || end > MAX_CHUNK_END) {
    throw new DataPathError(`${operation} chunk has an invalid byte range`, {
      code: Code.DataLoss,
    });
  }
  return end;
}

/**
 * Settles with `promise`, or rejects with the signal's reason as soon as the
 * signal aborts, even if `promise` never settles. The late outcome of
 * `promise` is ignored (and never reported as an unhandled rejection).
 */
export function abortable<T>(
  promise: Promise<T>,
  signal: AbortSignal | undefined,
): Promise<T> {
  if (signal === undefined) return promise;
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(signal.reason);
    promise.then(
      (value) => {
        signal.removeEventListener("abort", onAbort);
        resolve(value);
      },
      (error) => {
        signal.removeEventListener("abort", onAbort);
        reject(error);
      },
    );
    if (signal.aborted) {
      onAbort();
    } else {
      signal.addEventListener("abort", onAbort, { once: true });
    }
  });
}

/** Reports whether the error is a Connect `not_found`. */
export function isNotFound(error: unknown): error is ConnectError {
  return error instanceof ConnectError && error.code === Code.NotFound;
}

/** Reports whether the error is a Connect `failed_precondition`. */
export function isFailedPrecondition(error: unknown): error is ConnectError {
  return (
    error instanceof ConnectError && error.code === Code.FailedPrecondition
  );
}

/**
 * Reports whether the error is the `not_found` that the guest helper or the
 * agent returns for a `read_id` that expired ("read expired", or "operation
 * expired, or the caller's clock may be behind" for the operation ID check).
 * The `ErrorDetail` has no structured expiry reason, so the message prefix is
 * the only way to tell an expired read from a missing file. A message that
 * the peers reword makes this return false, and the read then reports the
 * peer's own message as a missing-file error, which stays a `NotFound`
 * `DataPathError`. Replace the prefix match when the protocol adds a
 * structured expiry reason.
 */
export function isExpiredRead(error: unknown): error is ConnectError {
  return (
    isNotFound(error) &&
    ["read expired", "operation expired"].some((prefix) =>
      error.rawMessage.startsWith(prefix),
    )
  );
}

/**
 * Applies the relay recovery rules to a failure: a terminal failure is
 * thrown; a retryable one starts or resumes the recovery window and waits
 * the back-off. The last error is thrown when the window has no time left,
 * before the back-off and again when the back-off wakes at or after expiry:
 * the next grant renewal would then end with an authorization timeout that
 * replaces the failure, and no relay RPC may start after the window ended.
 * Caller cancellation takes precedence over that failure.
 */
export async function recoverOrThrow(
  ctx: OperationContext,
  window: RecoveryWindow,
  failure: unknown,
  signal: AbortSignal | undefined,
): Promise<void> {
  const failureClass = classifyFailure(failure);
  if (failureClass === FailureClass.Terminal) {
    throw failure;
  }
  window.fail();
  const delay = window.nextBackoffMs(
    failureClass === FailureClass.ResourceExhausted ? retryAfterMs(failure) : 0,
  );
  if (window.remainingMs() <= delay) {
    throw failure;
  }
  safeLog(ctx.logger, {
    event: LogEvent.RelayRecovery,
    sandboxId: ctx.sandboxId,
    reason: failureClass,
    code: failure instanceof ConnectError ? Code[failure.code] : undefined,
  });
  await ctx.clock.sleep(delay, signal);
  signal?.throwIfAborted();
  if (window.remainingMs() <= 0) {
    throw failure;
  }
}

/** The result of waiting for a paused sandbox. */
export type SandboxWaitResult =
  { resumed: true } | { resumed: false; reason: SandboxEndReason };

interface SandboxStatus {
  state: SandboxState;
  endReason: SandboxEndReason;
}

/** Reads the sandbox state and ends the wait on cancellation, even if the transport stays pending. */
async function readSandboxState(
  ctx: OperationContext,
  signal: AbortSignal | undefined,
): Promise<SandboxStatus | undefined> {
  signal?.throwIfAborted();
  const { sandbox } = await abortable(
    ctx.sandboxes.getSandbox(
      { organizationId: ctx.organizationId, sandboxId: ctx.sandboxId },
      { signal },
    ),
    signal,
  );
  if (sandbox === undefined) return undefined;
  return {
    state: sandbox.state,
    endReason: sandbox.endReason ?? SandboxEndReason.UNSPECIFIED,
  };
}

/**
 * The abort reason of a state lookup that the recovery window cut off. It is
 * private to this module's callers: `sandboxStateWithin` throws it, and the
 * caller replaces it with the last relay failure of the window.
 */
export class RecoveryDeadlineError extends Error {
  override name = "RecoveryDeadlineError";
}

/**
 * Reads the sandbox state once, bounded by the relay recovery window. While
 * the window is active, a lookup that is still pending when the window's
 * remaining time has passed is aborted and throws `RecoveryDeadlineError`,
 * even if the transport ignores abort.
 * Replies or errors at or after expiry produce the deadline error even if
 * the timer has not run.
 * The lookup does not run when the window has no time left. A caller abort
 * cancels the lookup and rejects with the caller's own reason. An inactive
 * window does not bound the lookup.
 */
export async function sandboxStateWithin(
  ctx: OperationContext,
  signal: AbortSignal | undefined,
  window: RecoveryWindow,
): Promise<SandboxStatus | undefined> {
  const remaining = window.active
    ? window.remainingMs()
    : Number.POSITIVE_INFINITY;
  if (!Number.isFinite(remaining)) {
    return readSandboxState(ctx, signal);
  }
  if (remaining <= 0) {
    signal?.throwIfAborted();
    throw new RecoveryDeadlineError("the recovery window has no time left");
  }
  const { controller, dispose } = linkedController(signal);
  const stop = new AbortController();
  const deadline = new RecoveryDeadlineError(
    "the sandbox state lookup outlasted the recovery window",
  );
  // A timer can wake early (an injected clock or a truncated delay), so each
  // wake re-reads the window and aborts the lookup only when no time is left.
  // Otherwise the same lookup stays live and the timer waits for the rest.
  void (async () => {
    let left = remaining;
    while (left > 0) {
      await ctx.clock.sleep(left, stop.signal);
      left = window.remainingMs();
      // A window that ended while the lookup was pending bounds nothing.
      if (!Number.isFinite(left)) return;
    }
    controller.abort(deadline);
  })().catch(() => {});
  let current;
  try {
    current = await readSandboxState(ctx, controller.signal);
  } catch (error) {
    // The caller's abort wins over the deadline.
    signal?.throwIfAborted();
    if (controller.signal.reason === deadline || window.remainingMs() <= 0) {
      throw deadline;
    }
    throw error;
  } finally {
    stop.abort();
    dispose();
  }
  signal?.throwIfAborted();
  if (controller.signal.reason === deadline || window.remainingMs() <= 0) {
    throw deadline;
  }
  return current;
}

/**
 * Watches a paused sandbox until it runs again or ends, or the caller
 * cancels. It keeps waiting while the sandbox is `UNREACHABLE` and while
 * `GetSandbox` fails with a retryable error.
 */
export async function waitForSandboxToResume(
  ctx: OperationContext,
  signal: AbortSignal | undefined,
): Promise<SandboxWaitResult> {
  let delay: number = Timing.pausedPollInitialMs;
  for (;;) {
    await ctx.clock.sleep(delay, signal);
    delay = Math.min(delay * 2, Timing.pausedPollMaxMs);
    let current;
    try {
      current = await readSandboxState(ctx, signal);
    } catch (error) {
      signal?.throwIfAborted();
      if (classifyFailure(error) === FailureClass.Terminal) {
        throw error;
      }
      continue;
    }
    signal?.throwIfAborted();
    if (current === undefined) {
      throw new MissingSandboxError();
    }
    switch (current.state) {
      case SandboxState.RUNNING:
        return { resumed: true };
      case SandboxState.DELETED:
      case SandboxState.FAILED:
        return { resumed: false, reason: current.endReason };
      default:
        continue;
    }
  }
}
