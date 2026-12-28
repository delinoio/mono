// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { DataPathSelector } from "./datapath.ts";
import { newBindingSalt } from "./digest.ts";
import {
  DataPathTransport,
  SandboxState,
} from "@delino/ownsand-protos/v1/common_pb";
import { ExecRequestSchema } from "@delino/ownsand-protos/v1/data_frame_pb";
import type { Sandbox as SandboxMessage } from "@delino/ownsand-protos/v1/sandbox_pb";
import type { Snapshot } from "@delino/ownsand-protos/v1/snapshot_pb";
import type { Client } from "@connectrpc/connect";
import type { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { ConsumerHold } from "./relay/stream.ts";
import { abortable } from "./operations/common.ts";
import {
  ExecHandle,
  type ExecResult,
  ExecEventType,
  runExec,
} from "./operations/exec.ts";
import { runReadFile } from "./operations/read.ts";
import {
  DEFAULT_FILE_MODE,
  runWriteFile,
  type WriteFileResult,
  type WriteSource,
} from "./operations/write.ts";
import type { PeerConnectionConstructor } from "./p2p/webrtc.ts";
import type { OperationContext } from "./relay/context.ts";
import {
  durationFromMs,
  validateExec,
  validateFileMode,
  validateExecId,
  validateGuestPath,
  validateOffset,
  validatePollMs,
} from "./validate.ts";
import {
  classifyFailure,
  FailureClass,
  MissingSandboxError,
  OwnSandError,
} from "./errors.ts";

/**
 * The iterator of a `Sandbox.readFile` stream. `throw` and `return` are
 * always present, unlike the optional methods of a plain `AsyncIterator`, so
 * the documented `throw(value)` call needs no non-null assertion.
 */
export interface FileReadIterator extends AsyncIterator<
  Uint8Array,
  bigint,
  undefined
> {
  /** Closes the active read and rejects with `error`. */
  throw(error?: unknown): Promise<IteratorResult<Uint8Array, bigint>>;
  /** Closes the active read and reports completion. */
  return(
    value?: bigint | PromiseLike<bigint>,
  ): Promise<IteratorResult<Uint8Array, bigint>>;
}

/** The iterable that `Sandbox.readFile` returns. */
export interface FileReadStream extends AsyncIterable<Uint8Array> {
  [Symbol.asyncIterator](): FileReadIterator;
}

/** Options of one exec. */
export interface ExecOptions {
  /** Argument array; the first element is the program. No shell runs unless passed. */
  command: readonly string[];
  env?: Readonly<Record<string, string>>;
  workingDirectory?: string;
  /** The guest helper stops the command after this many milliseconds. */
  timeoutMs?: number;
  signal?: AbortSignal;
}

/** Output and result of `run`. */
export interface RunResult {
  stdout: Uint8Array;
  stderr: Uint8Array;
  result: ExecResult;
}

/** States after which a sandbox does not change by itself. */
const STABLE_STATES: ReadonlySet<SandboxState> = new Set([
  SandboxState.RUNNING,
  SandboxState.PAUSED,
  SandboxState.DELETED,
  SandboxState.FAILED,
]);

/**
 * A handle for one sandbox. It opens at most one peer-to-peer session, only
 * while an operation is open, and uses the relay otherwise.
 */
export class Sandbox {
  readonly sandboxId: string;
  readonly organizationId: string;
  /** The sandbox as the last RPC of this handle returned it. */
  info: SandboxMessage | undefined;
  readonly #ctx: OperationContext;
  readonly #snapshots: Client<typeof SnapshotService>;
  readonly #selector: DataPathSelector;

  constructor(
    ctx: OperationContext,
    snapshots: Client<typeof SnapshotService>,
    Peer: PeerConnectionConstructor | undefined,
    forced: DataPathTransport | undefined,
    info: SandboxMessage | undefined,
  ) {
    this.#ctx = ctx;
    this.#snapshots = snapshots;
    this.sandboxId = ctx.sandboxId;
    this.organizationId = ctx.organizationId;
    this.info = info;
    this.#selector = new DataPathSelector(ctx, Peer, forced);
  }

  /** The data path transport in use. */
  get transport(): DataPathTransport {
    return this.#selector.transport;
  }

  #ids() {
    return { organizationId: this.organizationId, sandboxId: this.sandboxId };
  }

  async get(signal?: AbortSignal): Promise<SandboxMessage> {
    const res = await this.#ctx.sandboxes.getSandbox(this.#ids(), { signal });
    // A reply can arrive after the caller canceled: a custom fetch may ignore
    // the signal, and the signal can abort while the reply is decoded. Reject
    // with the cancellation instead of caching a reply that the caller no
    // longer waits for. This also stops a `waitUntilStable()` poll. The other
    // lifecycle methods check their replies in the same way.
    signal?.throwIfAborted();
    return this.#keep(res.sandbox);
  }

  async delete(signal?: AbortSignal): Promise<SandboxMessage> {
    const res = await this.#ctx.sandboxes.deleteSandbox(this.#ids(), {
      signal,
    });
    // Close only after the delete succeeded: a failed delete leaves the
    // sandbox and its handle usable. An acknowledged delete closes the handle
    // even when the caller canceled, because the server deletes the sandbox.
    this.#selector.close();
    signal?.throwIfAborted();
    return this.#keep(res.sandbox);
  }

  async pause(signal?: AbortSignal): Promise<SandboxMessage> {
    const res = await this.#ctx.sandboxes.pauseSandbox(this.#ids(), {
      signal,
    });
    signal?.throwIfAborted();
    return this.#keep(res.sandbox);
  }

  async resume(signal?: AbortSignal): Promise<SandboxMessage> {
    const res = await this.#ctx.sandboxes.resumeSandbox(this.#ids(), {
      signal,
    });
    signal?.throwIfAborted();
    return this.#keep(res.sandbox);
  }

  /** Takes a snapshot. It returns at once with the snapshot in `CREATING`. */
  async snapshot(signal?: AbortSignal): Promise<Snapshot> {
    const res = await this.#snapshots.createSnapshot(this.#ids(), { signal });
    signal?.throwIfAborted();
    if (res.snapshot === undefined) {
      throw new OwnSandError("CreateSnapshot returned no snapshot");
    }
    return res.snapshot;
  }

  /**
   * Polls `GetSandbox` until the sandbox is `RUNNING`, `PAUSED`, `DELETED`
   * or `FAILED`. Retries transient errors at the poll interval. A terminal
   * error or caller cancellation ends the wait. There is no default timeout.
   */
  async waitUntilStable(
    options: { pollMs?: number; signal?: AbortSignal } = {},
  ): Promise<SandboxMessage> {
    // Reject an unusable interval before the first request, not after it.
    const pollMs = options.pollMs ?? 1000;
    validatePollMs(pollMs);
    // Keep the signal that the call received: a caller that changes
    // `options.signal` while the poll runs does not replace the cancellation
    // that this wait honors.
    const signal = options.signal;
    for (;;) {
      signal?.throwIfAborted();
      let sandbox: SandboxMessage | undefined;
      try {
        sandbox = await abortable(this.get(signal), signal);
      } catch (error) {
        signal?.throwIfAborted();
        if (classifyFailure(error) === FailureClass.Terminal) {
          throw error;
        }
      }
      if (sandbox !== undefined && STABLE_STATES.has(sandbox.state)) {
        return sandbox;
      }
      await this.#ctx.clock.sleep(pollMs, signal);
    }
  }

  /** Starts an exec. Iterate the handle for output; `wait()` returns the result. */
  exec(options: ExecOptions): ExecHandle {
    validateExec(options);
    const execId = this.#ctx.ids.next();
    const request = create(ExecRequestSchema, {
      organizationId: this.organizationId,
      sandboxId: this.sandboxId,
      execId,
      command: [...options.command],
      env: { ...options.env },
      workingDirectory: options.workingDirectory ?? "",
      timeout:
        options.timeoutMs === undefined
          ? undefined
          : durationFromMs(options.timeoutMs),
      bindingSalt: newBindingSalt(),
    });
    // The exec starts now: the exec ID is minted here and the agent admits an
    // unknown ID only for 15 minutes, so the first request must not wait for
    // the first read of the handle. Nobody holds the event that the stream
    // yields ahead of a reader, so the hold starts unclaimed.
    const hold = new ConsumerHold({ claimed: false });
    return new ExecHandle(
      execId,
      runExec(
        this.#ctx,
        this.#selector,
        { execId, request, stdoutOffset: 0n, stderrOffset: 0n },
        options.signal,
        hold,
      ),
      this.#selector,
      hold,
      true,
      options.signal,
    );
  }

  /**
   * Attaches to an exec that this handle did not start, with an
   * `ATTACH_EXEC` grant that carries only the exec ID.
   */
  attachExec(
    execId: string,
    options: {
      stdoutOffset?: bigint;
      stderrOffset?: bigint;
      signal?: AbortSignal;
    } = {},
  ): ExecHandle {
    // Check before any request, in the order of the Go validator, so a bad
    // exec ID or offset throws here and not as an error of the first event.
    const stdoutOffset = options.stdoutOffset ?? 0n;
    const stderrOffset = options.stderrOffset ?? 0n;
    validateExecId("exec_id", execId);
    validateOffset("stdout_offset", stdoutOffset);
    validateOffset("stderr_offset", stderrOffset);
    const hold = new ConsumerHold();
    return new ExecHandle(
      execId,
      runExec(
        this.#ctx,
        this.#selector,
        {
          execId,
          request: undefined,
          stdoutOffset,
          stderrOffset,
        },
        options.signal,
        hold,
      ),
      this.#selector,
      hold,
      false,
      options.signal,
    );
  }

  /** Runs a command and collects its output. */
  async run(options: ExecOptions): Promise<RunResult> {
    const handle = this.exec(options);
    const stdout: Uint8Array[] = [];
    const stderr: Uint8Array[] = [];
    for await (const event of handle) {
      if (event.type === ExecEventType.Stdout) stdout.push(event.data);
      if (event.type === ExecEventType.Stderr) stderr.push(event.data);
    }
    return {
      stdout: concat(stdout),
      stderr: concat(stderr),
      result: await handle.wait(),
    };
  }

  /**
   * Streams a guest file in chunks, from `offset`. Calling `throw(value)`
   * on the iterator after a chunk closes the read and rejects with `value`.
   */
  readFile(
    path: string,
    options: { offset?: bigint; signal?: AbortSignal } = {},
  ): FileReadStream {
    validateGuestPath("path", path);
    const offset = options.offset ?? 0n;
    validateOffset("offset", offset);
    // Capture the signal with the path and offset: the iterable keeps the
    // signal it was created with even if the caller later replaces
    // `options.signal`.
    const signal = options.signal;
    const ctx = this.#ctx;
    const selector = this.#selector;
    return {
      [Symbol.asyncIterator]: () =>
        runReadFile(ctx, selector, path, offset, signal),
    };
  }

  /**
   * Reads a guest file into memory, from `offset` (default `0n`) to the end of
   * the file. A negative or oversized `offset` rejects with
   * `OwnSandValidationError` before any request.
   */
  async readFileBytes(
    path: string,
    options: { offset?: bigint; signal?: AbortSignal } = {},
  ): Promise<Uint8Array> {
    const chunks: Uint8Array[] = [];
    for await (const chunk of this.readFile(path, options)) {
      chunks.push(chunk);
    }
    return concat(chunks);
  }

  /** Writes a guest file from a buffer, string, iterable or stream. */
  async writeFile(
    path: string,
    source: WriteSource,
    options: { mode?: number; signal?: AbortSignal } = {},
  ): Promise<WriteFileResult> {
    validateGuestPath("path", path);
    const mode = options.mode ?? DEFAULT_FILE_MODE;
    validateFileMode(mode);
    return runWriteFile(
      this.#ctx,
      this.#selector,
      path,
      source,
      mode,
      options.signal,
    );
  }

  /** Closes the peer-to-peer session of the handle, if any. */
  close(): void {
    this.#selector.close();
  }

  #keep(sandbox: SandboxMessage | undefined): SandboxMessage {
    if (sandbox === undefined) {
      throw new MissingSandboxError();
    }
    this.info = sandbox;
    return sandbox;
  }
}

function concat(chunks: readonly Uint8Array[]): Uint8Array {
  const total = chunks.reduce((n, c) => n + c.length, 0);
  const out = new Uint8Array(total);
  let at = 0;
  for (const chunk of chunks) {
    out.set(chunk, at);
    at += chunk.length;
  }
  return out;
}
