// SPDX-License-Identifier: Apache-2.0
//
// Helpers of the end-to-end test (src/e2e.test.ts) that keep it bounded and
// keep its cleanup running. They are separate from the test file so that
// unit tests can cover them without a control plane (the end-to-end test is
// skipped unless the OwnSand end-to-end suite starts it).
import { Code, ConnectError } from "@connectrpc/connect";
import { type Clock, systemClock } from "../clock.ts";
import { abortable } from "../operations/common.ts";
import { linkedController } from "../relay/stream.ts";
import {
  SandboxState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";

interface SandboxStateReader {
  get(signal: AbortSignal): Promise<{ state: SandboxState }>;
}

interface FixtureBody {
  signal: AbortSignal;
  checkDeadline(): void;
}

interface SandboxWaitOptions {
  timeoutMs?: number;
  clock?: Clock;
  body?: FixtureBody;
}

/** Waits for a new sandbox to reach RUNNING. */
export function waitForSandboxStartup(
  sandbox: SandboxStateReader,
  options?: SandboxWaitOptions,
): Promise<void> {
  return waitForSandboxState(sandbox, SandboxState.RUNNING, options);
}

/** Applies a billing status and waits for its sandbox state on one deadline. */
export function transitionBilling(
  sandbox: SandboxStateReader,
  billingUrl: string,
  status: BillingControlStatus,
  options?: SandboxWaitOptions,
): Promise<void> {
  const target =
    status === BillingControlStatus.Suspended
      ? SandboxState.PAUSED
      : SandboxState.RUNNING;
  return waitForSandboxState(sandbox, target, options, { billingUrl, status });
}

async function waitForSandboxState(
  sandbox: SandboxStateReader,
  target: SandboxState,
  { timeoutMs = 60_000, clock = systemClock, body }: SandboxWaitOptions = {},
  billing?: { billingUrl: string; status: BillingControlStatus },
): Promise<void> {
  const deadline = clock.now() + timeoutMs;
  const { controller: stop, dispose } = linkedController(body?.signal);
  const stage = billing === undefined ? "sandbox startup" : "sandbox";
  let pendingBilling = billing;
  let lastState: SandboxState | undefined;
  const expire = () =>
    stop.abort(
      new Error(
        pendingBilling === undefined
          ? `${stage} did not reach ${SandboxState[target]} within ${timeoutMs} ms: last state ${
              lastState === undefined ? "unknown" : SandboxState[lastState]
            }`
          : `billing control ${pendingBilling.status} timed out after ${timeoutMs} ms`,
      ),
    );
  const checkDeadline = () => {
    body?.checkDeadline();
    // A request or poll delay can settle before the timer callback runs.
    if (clock.now() >= deadline && !stop.signal.aborted) expire();
    stop.signal.throwIfAborted();
  };
  const poll = async () => {
    try {
      if (billing !== undefined) {
        checkDeadline();
        await setBilling(
          billing.billingUrl,
          billing.status,
          stop.signal,
          checkDeadline,
        );
        checkDeadline();
        pendingBilling = undefined;
      }
      for (;;) {
        checkDeadline();
        const { state } = await sandbox.get(stop.signal);
        checkDeadline();
        lastState = state;
        if (state === target) return;
        if (
          billing === undefined &&
          (state === SandboxState.PAUSED ||
            state === SandboxState.DELETED ||
            state === SandboxState.FAILED)
        ) {
          throw new Error(
            `sandbox startup reached ${SandboxState[state]} while waiting for RUNNING`,
          );
        }
        await clock.sleep(200, stop.signal);
      }
    } catch (error) {
      checkDeadline();
      throw error;
    }
  };

  clock
    .sleep(Math.ceil(deadline - clock.now()), stop.signal)
    .then(expire, () => {});
  try {
    // A request that ignores abort must still let cleanup start.
    await abortable(poll(), stop.signal);
  } finally {
    dispose();
    stop.abort();
  }
}

/** The part of a snapshot message that the poll reads. */
export interface SnapshotStatus {
  state: SnapshotState;
}

export interface WaitForSnapshotReadyOptions {
  /** The snapshot phase gives up after this long, measured on `clock`. */
  timeoutMs: number;
  /** The pause between two polls. */
  pollMs: number;
  /** Time source; defaults to the system clock. */
  clock?: Clock;
  /** Cancels the wait; the call rejects with the signal's reason. */
  signal?: AbortSignal;
  /** Creates the snapshot and records its ID before polling. */
  creation?: {
    request(signal: AbortSignal): Promise<{ snapshotId: string }>;
    recordId(snapshotId: string): void;
  };
}

/**
 * Optionally creates the snapshot, then polls until it is `READY`. Both use
 * the same deadline. The wait ends with an error when the
 * snapshot is `FAILED`, when `timeoutMs` has passed, or when the caller's
 * signal aborts. The signal passed to each request aborts at the deadline.
 * The wait ends even if a request ignores that signal.
 */
export async function waitForSnapshotReady(
  getSnapshot: (signal: AbortSignal) => Promise<SnapshotStatus>,
  options: WaitForSnapshotReadyOptions,
): Promise<void> {
  options.signal?.throwIfAborted();
  const { creation } = options;
  const clock = options.clock ?? systemClock;
  const deadline = clock.now() + options.timeoutMs;
  const stop = new AbortController();
  const onCallerAbort = () => stop.abort(options.signal?.reason);
  options.signal?.addEventListener("abort", onCallerAbort, { once: true });
  let creating = creation !== undefined;
  let lastState: SnapshotState | undefined;
  const expire = () =>
    stop.abort(
      new Error(
        creating
          ? `snapshot creation timed out after ${options.timeoutMs} ms`
          : `snapshot did not become READY within ${options.timeoutMs} ms: last state ${
              lastState === undefined ? "unknown" : SnapshotState[lastState]
            }`,
      ),
    );
  const checkDeadline = () => {
    // The timer callback can run after a poll delay or RPC has settled.
    if (clock.now() >= deadline && !stop.signal.aborted) expire();
    stop.signal.throwIfAborted();
  };
  const run = async () => {
    try {
      if (creation !== undefined) {
        checkDeadline();
        const { snapshotId } = await creation.request(stop.signal);
        stop.signal.throwIfAborted();
        // Keep the ID for cleanup if the deadline passed before the timer ran.
        creation.recordId(snapshotId);
        checkDeadline();
        creating = false;
      }
      for (;;) {
        checkDeadline();
        const snapshot = await getSnapshot(stop.signal);
        checkDeadline();
        lastState = snapshot.state;
        if (lastState === SnapshotState.READY) return;
        if (lastState === SnapshotState.FAILED) {
          throw new Error("snapshot reached FAILED");
        }
        await clock.sleep(options.pollMs, stop.signal);
      }
    } catch (error) {
      checkDeadline();
      throw error;
    }
  };

  const aborted = new Promise<never>((_, reject) => {
    stop.signal.addEventListener("abort", () => reject(stop.signal.reason), {
      once: true,
    });
  });
  clock
    .sleep(Math.ceil(deadline - clock.now()), stop.signal)
    .then(expire, () => {});
  try {
    // Race the whole phase so that an RPC that ignores abort cannot block cleanup.
    await Promise.race([aborted, run()]);
  } finally {
    options.signal?.removeEventListener("abort", onCallerAbort);
    stop.abort();
  }
}

/** One cleanup action; the signal aborts when the step times out. */
export type CleanupStep = (signal: AbortSignal) => unknown;

export interface RunCleanupOptions {
  /** Each step is given this long before it is abandoned. */
  stepTimeoutMs: number;
  clock?: Clock;
}

/**
 * Runs every step in order, whatever an earlier step did, and returns the
 * errors of the steps that failed or timed out, in step order. It never
 * throws.
 */
export async function runCleanup(
  steps: readonly CleanupStep[],
  options: RunCleanupOptions,
): Promise<unknown[]> {
  const { clock = systemClock, stepTimeoutMs } = options;
  const errors: unknown[] = [];
  for (const step of steps) {
    const deadline = clock.now() + stepTimeoutMs;
    const stop = new AbortController();
    const timeoutError = new Error(
      `cleanup step timed out after ${stepTimeoutMs} ms`,
    );
    const expire = () => stop.abort(timeoutError);
    const aborted = new Promise<never>((_, reject) => {
      stop.signal.addEventListener("abort", () => reject(stop.signal.reason), {
        once: true,
      });
    });
    clock
      .sleep(Math.ceil(deadline - clock.now()), stop.signal)
      .then(expire, () => {});
    const run = async () => {
      try {
        await step(stop.signal);
      } finally {
        // A step can settle at or after the deadline before the timer fires.
        if (clock.now() >= deadline) expire();
        stop.signal.throwIfAborted();
      }
    };
    try {
      await Promise.race([aborted, run()]);
    } catch (error) {
      errors.push(error);
    } finally {
      // Ends the timer of a step that finished in time.
      stop.abort();
    }
  }
  return errors;
}

export interface WithCleanupOptions extends RunCleanupOptions {
  /** The deadline of the body on the same monotonic clock as cleanup. */
  bodyDeadline?: number;
  /**
   * Called with each cleanup error when the body failed, because the body's
   * error is the one that is rethrown. Cleanup errors of a passing body are
   * thrown instead.
   */
  onCleanupError?: (error: unknown) => void;
}

/**
 * Runs `body`, then every cleanup step, and settles with the body's outcome.
 * The steps run also when the body throws or its deadline expires. A body
 * failure is rethrown as it is, and cleanup errors never replace it: they go
 * to `onCleanupError`. When the body passes and a step fails, the call
 * throws that error (an `AggregateError` for several).
 */
export async function withCleanup<T>(
  body: (context: FixtureBody) => Promise<T>,
  steps: readonly CleanupStep[],
  options: WithCleanupOptions,
): Promise<T> {
  let result: T | undefined;
  let failed = false;
  let failure: unknown;
  try {
    result = await runBody(body, options);
  } catch (error) {
    failed = true;
    failure = error;
  }
  const errors = await runCleanup(steps, options);
  if (failed) {
    for (const error of errors) {
      try {
        options.onCleanupError?.(error);
      } catch {
        // Preserve the body failure and report the remaining cleanup errors.
      }
    }
    throw failure;
  }
  if (errors.length === 1) throw errors[0];
  if (errors.length > 1) {
    throw new AggregateError(errors, "several cleanup steps failed");
  }
  return result as T;
}

async function runBody<T>(
  body: (context: FixtureBody) => Promise<T>,
  { bodyDeadline, clock = systemClock }: WithCleanupOptions,
): Promise<T> {
  const stop = new AbortController();
  const expire = () => stop.abort(new Error("fixture body deadline exceeded"));
  const checkDeadline = () => {
    if (bodyDeadline !== undefined && clock.now() >= bodyDeadline) expire();
    stop.signal.throwIfAborted();
  };
  try {
    checkDeadline();
    if (bodyDeadline !== undefined) {
      clock
        .sleep(Math.ceil(bodyDeadline - clock.now()), stop.signal)
        .then(expire, () => {});
    }
    const run = async () => {
      try {
        return await body({ signal: stop.signal, checkDeadline });
      } finally {
        checkDeadline();
      }
    };
    // A body operation can stay pending after its signal aborts.
    return await abortable(run(), stop.signal);
  } finally {
    stop.abort();
  }
}

export const CLEANUP_STEP_TIMEOUT_MS = 15_000;

/** Pause between two lookups of a sandbox whose create has not committed. */
const LOOKUP_RETRY_MS = 200;

/** Connect codes after which a create may still have committed. */
const UNCERTAIN_CREATE_CODES: ReadonlySet<Code> = new Set([
  Code.Canceled,
  Code.Unknown,
  Code.DeadlineExceeded,
  Code.Aborted,
  Code.Internal,
  Code.Unavailable,
]);

/** Whether a failed create may have left a sandbox behind. */
function isUncertainCreate(error: unknown): boolean {
  // A plain error is the fixture deadline or a transport failure.
  return (
    !(error instanceof ConnectError) || UNCERTAIN_CREATE_CODES.has(error.code)
  );
}

export interface CreateWithinBudgetOptions<S> {
  /**
   * Creates the sandbox. It must pass `signal` to the call and hand the
   * request it sends to `onRequest` before the call, so that cleanup can
   * look the sandbox up if the response is lost.
   */
  create(
    signal: AbortSignal,
    onRequest: (request: CreateSandboxRequest) => void,
  ): Promise<S>;
  /**
   * Reads the sandbox that the original create request committed. It rejects
   * with a `not_found` Connect error while the create has not committed.
   */
  lookup(
    request: CreateSandboxRequest,
    signal: AbortSignal,
  ): Promise<{ sandboxId: string }>;
  /** Deletes the sandbox that the lookup confirmed. */
  remove(sandboxId: string, signal: AbortSignal): Promise<unknown>;
  /** The deadline of the create on the clock of the fixture body. */
  bodyDeadline?: number;
  /** The lookup, including its `not_found` retries, ends after this long. */
  lookupBudgetMs: number;
  /** The delete of a confirmed sandbox ends after this long. */
  deleteBudgetMs: number;
  clock?: Clock;
  /** Receives the errors of the recovery; the create error is rethrown. */
  onCleanupError?: (error: unknown) => void;
}

/**
 * Creates a sandbox inside the fixture deadline. When the create fails and
 * its outcome is uncertain (the deadline passed, the response was lost or the
 * call ended with a transient error), it looks the sandbox up with the
 * original create request, retries a `not_found` until `lookupBudgetMs`
 * ends, and deletes only a sandbox that the lookup confirms. A lookup that
 * stays `not_found` is reported as an unresolved allocation. The original
 * create error is always the one that is thrown. A create that fails before
 * it sends a request, or with a definite rejection, runs no recovery.
 */
export async function createSandboxWithinBudget<S>(
  options: CreateWithinBudgetOptions<S>,
): Promise<S> {
  const { clock = systemClock } = options;
  let request: CreateSandboxRequest | undefined;
  try {
    return await runBody(
      ({ signal }) =>
        options.create(signal, (sent) => {
          request = sent;
        }),
      { bodyDeadline: options.bodyDeadline, clock, stepTimeoutMs: 0 },
    );
  } catch (failure) {
    const sent = request;
    if (sent !== undefined && isUncertainCreate(failure)) {
      const report = (error: unknown) => {
        try {
          options.onCleanupError?.(error);
        } catch {
          // The create failure stays the reported error.
        }
      };
      // The lookup and the delete each get their own step: a signal, a timer
      // and a full budget. A lookup that ends late never starts the delete,
      // and a prompt lookup does not shorten the delete window.
      let sandboxId: string | undefined;
      const [lookupError] = await runCleanup(
        [
          async (signal) => {
            const found = await lookUpCreatedSandbox(
              sent,
              options,
              clock,
              signal,
            );
            // A lookup that ignored the abort must not hand over its result.
            signal.throwIfAborted();
            sandboxId = found;
          },
        ],
        { clock, stepTimeoutMs: options.lookupBudgetMs },
      );
      if (lookupError !== undefined) {
        report(lookupError);
      } else if (sandboxId !== undefined) {
        const confirmed = sandboxId;
        const [deleteError] = await runCleanup(
          [
            (signal) =>
              abortable(
                Promise.resolve(options.remove(confirmed, signal)),
                signal,
              ),
          ],
          { clock, stepTimeoutMs: options.deleteBudgetMs },
        );
        if (deleteError !== undefined) report(deleteError);
      }
    }
    throw failure;
  }
}

/**
 * Looks the sandbox up with the original create request and retries a
 * `not_found` until the lookup budget ends. It never deletes.
 */
async function lookUpCreatedSandbox<S>(
  request: CreateSandboxRequest,
  options: CreateWithinBudgetOptions<S>,
  clock: Clock,
  signal: AbortSignal,
): Promise<string> {
  const lookupDeadline = clock.now() + options.lookupBudgetMs;
  for (;;) {
    try {
      const { sandboxId } = await abortable(
        Promise.resolve(options.lookup(request, signal)),
        signal,
      );
      return sandboxId;
    } catch (error) {
      signal.throwIfAborted();
      if (!(error instanceof ConnectError) || error.code !== Code.NotFound) {
        throw error;
      }
      if (clock.now() + LOOKUP_RETRY_MS >= lookupDeadline) {
        throw new Error(
          `sandbox allocation unresolved: the create request was not found within ${options.lookupBudgetMs} ms, so a sandbox may remain`,
          { cause: error },
        );
      }
      await clock.sleep(LOOKUP_RETRY_MS, signal);
    }
  }
}

/** Billing statuses match the path segments of the Go harness endpoint. */
export enum BillingControlStatus {
  Suspended = "suspended",
  Allowed = "allowed",
}

/** Applies a billing status to the organization at once. */
async function setBilling(
  billingUrl: string,
  status: BillingControlStatus,
  signal: AbortSignal,
  checkDeadline = () => signal.throwIfAborted(),
): Promise<void> {
  const res = await fetch(`${billingUrl}/billing/${status}`, {
    method: "POST",
    signal,
  });
  checkDeadline();
  if (!res.ok) {
    throw new Error(
      `billing control ${status}: ${res.status} ${await res.text()}`,
    );
  }
}

export function withBillingCleanup<T>(
  body: (context: FixtureBody) => Promise<T>,
  billingUrl: string,
  sandbox: { delete(signal: AbortSignal): Promise<unknown>; close(): void },
  options: WithCleanupOptions,
): Promise<T> {
  return withCleanup(
    body,
    [
      (signal) => setBilling(billingUrl, BillingControlStatus.Allowed, signal),
      (signal) => sandbox.delete(signal),
      () => sandbox.close(),
    ],
    options,
  );
}
