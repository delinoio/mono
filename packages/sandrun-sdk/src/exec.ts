// SPDX-License-Identifier: Apache-2.0
import { type MessageInitShape, protoInt64 } from "@bufbuild/protobuf";
import { Code, type CallOptions, ConnectError } from "@connectrpc/connect";
import type { ExecFailureReason } from "@delino/sandrun-protos/v1/common_pb";
import type {
  AttachDevSessionExecRequestSchema,
  AttachDevSessionExecResponse,
  DevSessionExecEvent,
  ExecDevSessionRequestSchema,
  ExecDevSessionResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { backoffMs } from "./backoff.ts";
import { type Clock, systemClock } from "./clock.ts";
import { isRetryableStreamError, SandRunError } from "./errors.ts";
import {
  type StreamCancellation,
  withStreamCancellation,
} from "./stream-cancellation.ts";
import { UuidV7Generator } from "./uuidv7.ts";

const HEALTHY_IDLE_STREAM_MS = 120_000;

/** The output stream of an exec. */
export enum OutputStream {
  Stdout = "stdout",
  Stderr = "stderr",
}

/** Kinds of the events of `execDevSession`. */
export enum ExecEventKind {
  /** The command started. Sent at most once. */
  Started = "started",
  /** A chunk of standard output, in order and without overlap. */
  Stdout = "stdout",
  /** A chunk of standard error, in order and without overlap. */
  Stderr = "stderr",
  /**
   * Output that the helper never received: the server no longer kept it
   * (`output_truncated`) or a stream skipped it.
   */
  OutputLost = "output_lost",
  /**
   * The previous stream ended without a result and the helper continues
   * with `AttachDevSessionExec` from the next offsets.
   */
  Reattached = "reattached",
  /** The command ended. The last event. */
  Exited = "exited",
  /** The command could not start. The last event. */
  Failed = "failed",
  /** The sandbox ended before the result could be delivered. The last event. */
  SandboxEnded = "sandbox_ended",
}

/** A byte range `[start, end)` of one output stream. */
export interface LostRange {
  stream: OutputStream;
  start: bigint;
  end: bigint;
}

export type ExecEvent =
  | { kind: ExecEventKind.Started; execId: string }
  | { kind: ExecEventKind.Stdout; offset: bigint; data: Uint8Array }
  | { kind: ExecEventKind.Stderr; offset: bigint; data: Uint8Array }
  | { kind: ExecEventKind.OutputLost; range: LostRange }
  | {
      kind: ExecEventKind.Reattached;
      stdoutOffset: bigint;
      stderrOffset: bigint;
      /** The error that ended the previous stream; undefined for a clean end. */
      cause: unknown;
    }
  | {
      kind: ExecEventKind.Exited;
      /** Set when the command exited normally. */
      exitCode: bigint | undefined;
      /** Set when a signal ended the command. */
      signal: number | undefined;
      timedOut: boolean;
    }
  | { kind: ExecEventKind.Failed; reason: ExecFailureReason; message: string }
  | { kind: ExecEventKind.SandboxEnded; reason: string };

/** The part of the `DevSessionService` client that the exec helper uses. */
export interface ExecCaller {
  execDevSession(
    request: MessageInitShape<typeof ExecDevSessionRequestSchema>,
    options?: CallOptions,
  ): AsyncIterable<ExecDevSessionResponse>;
  attachDevSessionExec(
    request: MessageInitShape<typeof AttachDevSessionExecRequestSchema>,
    options?: CallOptions,
  ): AsyncIterable<AttachDevSessionExecResponse>;
}

export interface ExecInput {
  organizationId: string;
  devSessionId: string;
  /** Argument array; the first element is the program. */
  command: readonly string[];
  /** Environment of the command. The server neither stores nor logs it. */
  env?: Readonly<Record<string, string>>;
  /** An absolute guest path, or a path relative to the workspace path. */
  workingDirectory?: string;
  /**
   * Stops the command after this many milliseconds, rounded to the nearest
   * nanosecond with halves rounded up. Absent means no timeout.
   */
  timeoutMs?: number;
  /** A UUID v7 that identifies the exec. Default: a new one. */
  execId?: string;
  /** Stops following the exec. The command keeps running in the guest. */
  signal?: AbortSignal;
}

export interface ExecHelperOptions {
  clock?: Clock;
  ids?: UuidV7Generator;
}

/**
 * Runs a command in a running dev session and streams its events.
 *
 * - It generates the `exec_id` (UUID v7) unless the input has one, and
 *   calls `ExecDevSession` at most once, so it never runs a command twice.
 * - The server ends each stream before 14 minutes with an OK status and no
 *   final event. After such an end, and after a retryable failure, the
 *   helper continues with `AttachDevSessionExec` from the next stdout and
 *   stderr offsets. A clean end resets the backoff and continues at once
 *   if the stream made command progress or stayed open for at least two
 *   minutes after its first keepalive or replayed start. Other clean ends
 *   and retryable failures wait with exponential backoff from 1 second to
 *   30 seconds. The first start event resets the backoff and yields Started.
 *   New output and truncation that advances either offset also reset it.
 * - It yields output in order and without duplicates, and reports output
 *   that it never received as `OutputLost`.
 * - After it delivers a terminal event, it closes the active stream. If
 *   closing rejects on `next()` or `return()`, iteration still ends normally.
 * - Calling `return()` or breaking out of the loop before a terminal event
 *   closes the active stream, including during a pending read. If closing
 *   fails and the caller's signal has not aborted, the iterator rejects with
 *   that error and ends without reattaching.
 *   The command keeps running in the guest.
 * - If the caller invokes `throw(value)` at a yielded event, the iterator
 *   closes and rejects with that value.
 * - Cancellation ends the iterator and stops following the command. The
 *   command keeps running in the guest.
 * - A status that is the server's answer ends the iteration with that
 *   `ConnectError`. If `ExecDevSession` fails and neither stream delivers
 *   a command event before `AttachDevSessionExec` answers `not_found`,
 *   the iteration ends with the error of `ExecDevSession`.
 */
export function execDevSession(
  devSessions: ExecCaller,
  input: ExecInput,
  options: ExecHelperOptions = {},
): AsyncGenerator<ExecEvent, void, undefined> {
  // The generator body runs lazily and reconnects later, so read the scope
  // now: a caller that edits or reuses `input` afterwards must not redirect
  // an attach of this exec to another session.
  const scope: ExecScope = {
    organizationId: input.organizationId,
    devSessionId: input.devSessionId,
  };
  // Capture the signal for the same reason: the cancellation wrapper and the
  // cleanup check must both follow the signal that the iterator started with.
  const callerSignal = input.signal;
  return withStreamCancellation(callerSignal, (cancellation) =>
    execEvents(devSessions, input, scope, callerSignal, options, cancellation),
  );
}

interface ExecScope {
  readonly organizationId: string;
  readonly devSessionId: string;
}

async function* execEvents(
  devSessions: ExecCaller,
  input: ExecInput,
  scope: ExecScope,
  callerSignal: AbortSignal | undefined,
  options: ExecHelperOptions,
  { signal, read, wait }: StreamCancellation,
): AsyncGenerator<ExecEvent, void, undefined> {
  if (signal.aborted) {
    return;
  }
  const clock = options.clock ?? systemClock;
  const monotonicNow = () => clock.monotonicNow?.() ?? clock.now();
  const ids = options.ids ?? new UuidV7Generator(() => clock.now());
  const execId = input.execId ?? ids.next();
  let stdoutOffset = 0n;
  let stderrOffset = 0n;
  let started = false;
  let anyEvent = false;
  let terminalDelivered = false;
  let execFailure: { cause: unknown } | undefined;
  let failures = 0;
  const consumerThrow = Symbol("consumer throw");
  let consumerError: unknown;

  function* handle(
    event: DevSessionExecEvent["event"],
  ): Generator<ExecEvent, void, undefined> {
    let outcome: ExecOutcome;
    switch (event.case) {
      case "started":
        if (!started) {
          started = true;
          yield { kind: ExecEventKind.Started, execId };
        }
        return;
      case "outputTruncated": {
        const first = event.value;
        if (first.stdoutOffset > stdoutOffset) {
          yield lost(OutputStream.Stdout, stdoutOffset, first.stdoutOffset);
          if (signal.aborted) {
            return;
          }
          stdoutOffset = first.stdoutOffset;
        }
        if (first.stderrOffset > stderrOffset) {
          yield lost(OutputStream.Stderr, stderrOffset, first.stderrOffset);
          stderrOffset = first.stderrOffset;
        }
        return;
      }
      case "stdout":
      case "stderr": {
        const stream =
          event.case === "stdout" ? OutputStream.Stdout : OutputStream.Stderr;
        const expected =
          stream === OutputStream.Stdout ? stdoutOffset : stderrOffset;
        const { offset, data } = event.value;
        const end = offset + BigInt(data.length);
        if (end <= expected) {
          // A chunk that an earlier stream already delivered.
          return;
        }
        if (offset > expected) {
          yield lost(stream, expected, offset);
          if (signal.aborted) {
            return;
          }
        }
        const from = offset < expected ? expected : offset;
        const chunk = data.subarray(Number(from - offset));
        if (stream === OutputStream.Stdout) {
          stdoutOffset = end;
          yield { kind: ExecEventKind.Stdout, offset: from, data: chunk };
        } else {
          stderrOffset = end;
          yield { kind: ExecEventKind.Stderr, offset: from, data: chunk };
        }
        return;
      }
      case "exited": {
        const status = event.value.status;
        outcome = {
          kind: ExecEventKind.Exited,
          exitCode: status.case === "exitCode" ? status.value : undefined,
          signal: status.case === "signal" ? status.value : undefined,
          timedOut: event.value.timedOut,
        };
        break;
      }
      case "failed":
        outcome = {
          kind: ExecEventKind.Failed,
          reason: event.value.reason,
          message: event.value.message,
        };
        break;
      case "sandboxEnded":
        outcome = {
          kind: ExecEventKind.SandboxEnded,
          reason: event.value.reason,
        };
        break;
      default:
        // Events of a newer schema carry no state the helper can report.
        return;
    }
    // The caller can close this generator while it is yielding the outcome.
    terminalDelivered = true;
    yield outcome;
  }

  for (let attempt = 0; !signal.aborted; attempt++) {
    const initialRequest =
      attempt === 0
        ? {
            organizationId: scope.organizationId,
            devSessionId: scope.devSessionId,
            execId,
            command: [...input.command],
            env: { ...input.env },
            workingDirectory: input.workingDirectory ?? "",
            timeout:
              input.timeoutMs === undefined
                ? undefined
                : execTimeoutFromMs(input.timeoutMs),
          }
        : undefined;
    let failure: { cause: unknown } | undefined;
    let progressed = false;
    let idleSince: number | undefined;
    try {
      const stream: AsyncIterable<
        ExecDevSessionResponse | AttachDevSessionExecResponse
      > =
        initialRequest !== undefined
          ? devSessions.execDevSession(initialRequest, { signal })
          : devSessions.attachDevSessionExec(
              {
                organizationId: scope.organizationId,
                devSessionId: scope.devSessionId,
                execId,
                stdoutOffset,
                stderrOffset,
              },
              { signal },
            );
      for await (const message of read(
        stream,
        () => terminalDelivered || callerSignal?.aborted === true,
      )) {
        if (signal.aborted) {
          return;
        }
        const event = message.event?.event;
        if (
          !progressed &&
          idleSince === undefined &&
          (event?.case === "keepalive" ||
            (event?.case === "started" && started))
        ) {
          idleSince = monotonicNow();
        }
        if (event?.case === undefined || event.case === "keepalive") {
          continue;
        }
        anyEvent = true;
        const wasStarted: boolean = started;
        const previousStdoutOffset = stdoutOffset;
        const previousStderrOffset = stderrOffset;
        for (const output of handle(event)) {
          try {
            yield output;
          } catch (error) {
            // Mark only throws injected by the caller at the yield.
            consumerError = error;
            throw consumerThrow;
          }
        }
        progressed ||=
          terminalDelivered ||
          started !== wasStarted ||
          stdoutOffset !== previousStdoutOffset ||
          stderrOffset !== previousStderrOffset;
        if (terminalDelivered || signal.aborted) {
          return;
        }
      }
    } catch (error) {
      if (error === consumerThrow) {
        throw consumerError;
      }
      // After the terminal event, the only upstream operation left is close.
      if (terminalDelivered || signal.aborted) {
        return;
      }
      if (
        attempt > 0 &&
        !anyEvent &&
        execFailure !== undefined &&
        error instanceof ConnectError &&
        error.code === Code.NotFound
      ) {
        throw execFailure.cause;
      }
      if (!isRetryableStreamError(error)) {
        throw error;
      }
      failure = { cause: error };
      if (attempt === 0 && !anyEvent) {
        execFailure = failure;
      }
    }
    if (signal.aborted) {
      return;
    }
    if (
      failure === undefined &&
      (progressed ||
        (idleSince !== undefined &&
          monotonicNow() - idleSince >= HEALTHY_IDLE_STREAM_MS))
    ) {
      failures = 0;
    } else {
      failures = progressed ? 1 : failures + 1;
      try {
        await wait(() => clock.sleep(backoffMs(failures - 1), signal));
      } catch (error) {
        if (signal.aborted) {
          return;
        }
        throw error;
      }
      if (signal.aborted) {
        return;
      }
    }
    yield {
      kind: ExecEventKind.Reattached,
      stdoutOffset,
      stderrOffset,
      cause: failure?.cause,
    };
  }
}

function execTimeoutFromMs(ms: number): { seconds: bigint; nanos: number } {
  const whole = Math.trunc(ms);
  const fraction = ms - whole;
  // Convert separately to keep large whole-millisecond values exact.
  const nanos =
    BigInt(whole) * 1_000_000n + BigInt(Math.round(fraction * 1_000_000));
  return {
    seconds: protoInt64.parse(nanos / 1_000_000_000n),
    nanos: Number(nanos % 1_000_000_000n),
  };
}

function lost(stream: OutputStream, start: bigint, end: bigint): ExecEvent {
  return { kind: ExecEventKind.OutputLost, range: { stream, start, end } };
}

/** How an exec ended. */
export type ExecOutcome =
  | Extract<ExecEvent, { kind: ExecEventKind.Exited }>
  | Extract<ExecEvent, { kind: ExecEventKind.Failed }>
  | Extract<ExecEvent, { kind: ExecEventKind.SandboxEnded }>;

export interface ExecResult {
  execId: string;
  stdout: Uint8Array;
  stderr: Uint8Array;
  /** Output that the helper never received. */
  lost: LostRange[];
  outcome: ExecOutcome;
}

/**
 * Runs a command with `execDevSession` and collects its output and outcome.
 * Output is kept in memory; use `execDevSession` for large output. It
 * fails with the `ConnectError` of the server, or with the abort reason
 * when the signal aborts before the helper delivers a terminal event.
 */
export async function runDevSessionExec(
  devSessions: ExecCaller,
  input: ExecInput,
  options: ExecHelperOptions = {},
): Promise<ExecResult> {
  // Capture the signal once: the caller can clear or replace `input.signal`
  // while the exec runs, and the end-of-stream check must report the abort of
  // the signal that the iterator follows.
  const signal = input.signal;
  signal?.throwIfAborted();
  const clock = options.clock ?? systemClock;
  const ids = options.ids ?? new UuidV7Generator(() => clock.now());
  const execId = input.execId ?? ids.next();
  const stdout: Uint8Array[] = [];
  const stderr: Uint8Array[] = [];
  const lostRanges: LostRange[] = [];
  let outcome: ExecOutcome | undefined;
  for await (const event of execDevSession(
    devSessions,
    { ...input, execId, signal },
    { clock, ids },
  )) {
    switch (event.kind) {
      case ExecEventKind.Stdout:
        stdout.push(event.data);
        break;
      case ExecEventKind.Stderr:
        stderr.push(event.data);
        break;
      case ExecEventKind.OutputLost:
        lostRanges.push(event.range);
        break;
      case ExecEventKind.Exited:
      case ExecEventKind.Failed:
      case ExecEventKind.SandboxEnded:
        outcome = event;
        break;
      default:
        break;
    }
  }
  if (outcome === undefined) {
    signal?.throwIfAborted();
    throw new SandRunError("the exec ended without a result");
  }
  return {
    execId,
    stdout: concat(stdout),
    stderr: concat(stderr),
    lost: lostRanges,
    outcome,
  };
}

function concat(chunks: readonly Uint8Array[]): Uint8Array {
  let size = 0;
  for (const chunk of chunks) size += chunk.length;
  const out = new Uint8Array(size);
  let at = 0;
  for (const chunk of chunks) {
    out.set(chunk, at);
    at += chunk.length;
  }
  return out;
}
