// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  encodeMessages,
  FrameCodecError,
  FrameDecoder,
  MAX_FRAME_SIZE,
  validateFrame,
} from "../codec.ts";
import {
  connectErrorFromDetail,
  InvalidFrameError,
  isBillingError,
  isLocalCredentialError,
  OwnSandError,
  PeerStreamOverrunError,
} from "../errors.ts";
import { SessionEndReason } from "@delino/ownsand-protos/v1/common_pb";
import {
  type AttachExecRequest,
  type DataFrame,
  DataFrameKind,
  DataFrameSchema,
  type ExecEvent,
  type ExecRequest,
  type FileReadEvent,
  type ReadFileRequest,
  type WriteFileRequest,
  type WriteFileResponse,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import { isArrayBuffer, isUint8Array } from "../binary.ts";
import { LogEvent, safeLog } from "../logger.ts";
import { type OperationContext, Timing } from "../relay/context.ts";
import { AsyncQueue } from "./queue.ts";
import {
  DATA_CHANNEL_LABEL,
  type DataChannelLike,
  type PeerConnectionConstructor,
  type PeerConnectionLike,
} from "./webrtc.ts";

/** The agent ended the session with a session-end frame. */
export class SessionEndedError extends OwnSandError {
  override name = "SessionEndedError";
  readonly reason: SessionEndReason;

  constructor(reason: SessionEndReason) {
    super(`data channel session ended: ${SessionEndReason[reason]}`);
    this.reason = reason;
  }
}

/**
 * A failure that makes the peer-to-peer path unusable. An operation reports
 * the failure to the handle's transport selector.
 */
export class PeerUnavailableError extends OwnSandError {
  override name = "PeerUnavailableError";
}

/** A partial send timed out. Only an operation on that session reports it. */
export class PeerSendStalledError extends PeerUnavailableError {
  override name = "PeerSendStalledError";
}

/**
 * `OpenSession` reported `failed_precondition`: the sandbox is not `RUNNING`
 * (for example `PAUSED`, where an `AttachExec` still works on the relay). The
 * operation uses the relay for this attempt and the handle stays on
 * peer-to-peer, so the next operation calls `OpenSession` again. This is
 * neither a `PeerUnavailableError` (that moves the handle to the relay for
 * good) nor an authorization error (that ends the operation). `cause` is the
 * `ConnectError` that a forced peer-to-peer transport returns to the caller.
 */
export class SessionNotOpenError extends OwnSandError {
  override name = "SessionNotOpenError";
  declare readonly cause: ConnectError;

  constructor(cause: ConnectError) {
    super("OpenSession reported a sandbox that is not running", { cause });
  }
}

/** Connect codes of an `OpenSession` failure that end the operation. */
const AUTHORIZATION_CODES: ReadonlySet<Code> = new Set([
  Code.Unauthenticated,
  Code.PermissionDenied,
  Code.NotFound,
  Code.InvalidArgument,
]);

/** Largest data channel send buffer before the session waits. */
const SEND_BUFFER_HIGH = 1 << 20;
const SEND_BUFFER_LOW = 256 << 10;
const SEND_STALL_MS = 90_000;

/**
 * Most frames that one stream queues for a consumer that is not ready, as in
 * the Go SDK.
 */
export const STREAM_QUEUE_MAX_FRAMES = 64;
/**
 * Most payload bytes (file chunk and exec output data) that one stream
 * queues. It is at least one maximum frame, so a single frame never fails a
 * stream whose consumer is caught up.
 */
export const STREAM_QUEUE_MAX_BYTES = 8 << 20;
if (STREAM_QUEUE_MAX_BYTES < MAX_FRAME_SIZE) {
  throw new Error("the stream queue byte limit is below one frame");
}

/** The bytes of file or output data that a frame adds to a stream queue. */
function queuedBytesOf(frame: DataFrame): number {
  switch (frame.payload.case) {
    case "fileReadEvent": {
      const event = frame.payload.value.event;
      return event.case === "chunk" ? event.value.data.length : 0;
    }
    case "execEvent": {
      const event = frame.payload.value.event;
      return event.case === "stdout" || event.case === "stderr"
        ? event.value.data.length
        : 0;
    }
    default:
      return 0;
  }
}

/**
 * One peer-to-peer data channel session with the device agent for one
 * sandbox. It carries several concurrent operations distinguished by
 * `stream_id`, which the SDK chooses.
 */
export class PeerSession {
  readonly #ctx: OperationContext;
  readonly #pc: PeerConnectionLike;
  readonly #channel: DataChannelLike;
  readonly #decoder = new FrameDecoder();
  readonly #streams = new Map<bigint, AsyncQueue<DataFrame>>();
  #nextStreamId = 1n;
  #ended: Error | undefined;
  /**
   * Wake-up callbacks of the senders that wait for the send buffer to drain.
   * The session end wakes them itself: a channel that the session closes
   * locally (or whose peer connection closes) is not guaranteed to emit
   * `close` or `bufferedamountlow`, and the senders would wait forever.
   */
  readonly #bufferWaiters = new Set<() => void>();
  /** Tail of the send queue; a frame sends after the previous one finished. */
  #sendTail: Promise<void> = Promise.resolve();

  private constructor(
    ctx: OperationContext,
    pc: PeerConnectionLike,
    channel: DataChannelLike,
  ) {
    this.#ctx = ctx;
    this.#pc = pc;
    this.#channel = channel;
    channel.addEventListener("message", (event) => this.#onMessage(event));
    channel.addEventListener("close", () =>
      this.#terminate(
        new PeerUnavailableError("data channel closed without a session end"),
      ),
    );
    channel.addEventListener("error", () =>
      this.#terminate(new PeerUnavailableError("data channel failed")),
    );
    // A failed ICE connection can leave the channel `open` with no close
    // event, so the session would stay selected while no frame can arrive.
    // Only `failed` ends the session: `disconnected` can recover.
    pc.addEventListener("iceconnectionstatechange", this.#onIceState);
  }

  readonly #onIceState = (): void => {
    if (this.#pc.iceConnectionState === "failed") {
      this.#terminate(new PeerUnavailableError("ICE connection failed"));
    }
  };

  /** The cause of termination, or undefined while the session is open. */
  get terminalError(): Error | undefined {
    return this.#ended;
  }

  /**
   * Opens a session: `GetIceServers`, a non-trickle offer with all candidates
   * (10 seconds at most),
   * `OpenSession`, and the data channel open within 10 seconds after the
   * answer is applied. `OpenSession` has no limit of its own here, so a slow
   * signaling call does not use up the time that the channel needs to open.
   */
  static async open(
    ctx: OperationContext,
    Peer: PeerConnectionConstructor,
    signal: AbortSignal | undefined,
  ): Promise<PeerSession> {
    signal?.throwIfAborted();
    let ice: Awaited<ReturnType<typeof ctx.dataPath.getIceServers>>;
    try {
      // A custom transport can leave a signaling call pending after abort.
      ice = await rejectOnAbort(
        ctx.dataPath.getIceServers(
          { organizationId: ctx.organizationId },
          { signal },
        ),
        signal,
      );
      signal?.throwIfAborted();
    } catch (error) {
      if (
        signal?.aborted ||
        isLocalCredentialError(error) ||
        (error instanceof ConnectError &&
          (AUTHORIZATION_CODES.has(error.code) || isBillingError(error)))
      ) {
        // These failures end the operation and keep the handle on peer-to-peer.
        throw error;
      }
      // Any other GetIceServers failure means the peer path is not usable:
      // the handle moves to the relay.
      throw new PeerUnavailableError("GetIceServers failed", { cause: error });
    }
    let pc: PeerConnectionLike;
    try {
      pc = new Peer({
        iceServers: ice.iceServers.map((server) => ({
          urls: [...server.urls],
        })),
      });
    } catch (error) {
      // The WebRTC constructor can throw synchronously (an invalid ICE server
      // URL, or a native stack that cannot start). Nothing was opened, so
      // there is nothing to close. Without this guard the raw error would
      // skip the relay fallback that every other peer setup failure uses.
      // A caller abort still ends the operation with the abort reason.
      if (signal?.aborted) {
        throw error;
      }
      throw new PeerUnavailableError("peer-to-peer setup failed", {
        cause: error,
      });
    }
    try {
      const channel = pc.createDataChannel(DATA_CHANNEL_LABEL, {
        ordered: true,
      });
      channel.binaryType = "arraybuffer";
      // Listens from now on, so an `open` event that fires before the answer
      // is applied still counts. It never rejects; the 10 second limit
      // starts only after the answer is applied (below).
      const opened = channelOpened(channel, ctx.clock);
      // The WebRTC stack can leave these calls pending (no timeout applies to
      // them), so each one ends when the setup signal aborts: a handle close
      // or the abort of every waiting caller. The catch below then closes the
      // peer connection, and a call that completes later changes nothing.
      const offerInit = await rejectOnAbort(pc.createOffer(), signal);
      await rejectOnAbort(pc.setLocalDescription(offerInit), signal);
      await waitForGathering(pc, ctx, signal);
      const offer = pc.localDescription?.sdp;
      if (offer === undefined || offer === "") {
        throw new PeerUnavailableError("no local SDP offer");
      }
      let answer: string;
      try {
        signal?.throwIfAborted();
        const res = await rejectOnAbort(
          ctx.dataPath.openSession(
            {
              organizationId: ctx.organizationId,
              sandboxId: ctx.sandboxId,
              sdpOffer: offer,
            },
            { signal },
          ),
          signal,
        );
        signal?.throwIfAborted();
        answer = res.sdpAnswer;
      } catch (error) {
        if (signal?.aborted) {
          // A cancelled call is not an OpenSession failure: a transport can
          // report the abort as Canceled, which must not move the handle to
          // the relay.
          throw error;
        }
        if (
          isLocalCredentialError(error) ||
          (error instanceof ConnectError &&
            (AUTHORIZATION_CODES.has(error.code) || isBillingError(error)))
        ) {
          // These failures end the operation and keep the handle on peer-to-peer.
          throw error;
        }
        if (
          error instanceof ConnectError &&
          error.code === Code.FailedPrecondition
        ) {
          throw new SessionNotOpenError(error);
        }
        throw new PeerUnavailableError("OpenSession failed", { cause: error });
      }
      // The answer carries the agent's DTLS fingerprint; the WebRTC stack
      // accepts only that fingerprint for the data channel.
      await rejectOnAbort(
        pc.setRemoteDescription({ type: "answer", sdp: answer }),
        signal,
      );
      await waitForSetupCompletion(
        opened,
        ctx,
        signal,
        "data channel did not open in time",
      );
      if (channel.readyState !== "open") {
        throw new PeerUnavailableError("data channel did not open");
      }
      // The listener that PeerSession adds starts only after this point, so
      // an ICE failure that was reported during setup would never reach it.
      // A failed ICE connection can leave the channel `open` with no close
      // event: do not install a session that no frame can reach.
      if (pc.iceConnectionState === "failed") {
        throw new PeerUnavailableError("ICE connection failed");
      }
      channel.bufferedAmountLowThreshold = SEND_BUFFER_LOW;
      return new PeerSession(ctx, pc, channel);
    } catch (error) {
      pc.close();
      if (
        signal?.aborted ||
        isLocalCredentialError(error) ||
        error instanceof ConnectError ||
        error instanceof PeerUnavailableError ||
        error instanceof SessionNotOpenError
      ) {
        throw error;
      }
      throw new PeerUnavailableError("peer-to-peer setup failed", {
        cause: error,
      });
    }
  }

  /**
   * The number of streams that the session still tracks. A diagnostic for
   * tests and logs: a finished or cancelled operation must not stay counted.
   */
  get openStreamCount(): number {
    return this.#streams.size;
  }

  /** Closes the session. */
  close(): void {
    this.#terminate(new PeerUnavailableError("session closed"));
  }

  /** Sends an exec or exec attach request and streams its events. */
  exec(
    request:
      | { case: "execRequest"; value: ExecRequest }
      | { case: "execAttachRequest"; value: AttachExecRequest },
    signal: AbortSignal | undefined,
  ): AsyncIterable<ExecEvent> {
    return this.#stream(request, signal, (frame) => {
      if (frame.payload.case !== "execEvent") {
        return undefined;
      }
      const event = frame.payload.value;
      const c = event.event.case;
      const final =
        c === "exited" ||
        c === "failed" ||
        c === "sandboxEnded" ||
        c === "paused";
      return { value: event, final };
    });
  }

  /** Sends a file read request and streams its events. */
  readFile(
    request: ReadFileRequest,
    signal: AbortSignal | undefined,
  ): AsyncIterable<FileReadEvent> {
    return this.#stream(
      { case: "fileReadRequest", value: request },
      signal,
      (frame) => {
        if (frame.payload.case !== "fileReadEvent") {
          return undefined;
        }
        const event = frame.payload.value;
        return { value: event, final: event.event.case === "end" };
      },
    );
  }

  /** Sends one file write chunk and returns its result. */
  async writeFile(
    request: WriteFileRequest,
    signal: AbortSignal | undefined,
  ): Promise<WriteFileResponse> {
    for await (const result of this.#stream(
      { case: "fileWriteChunk", value: request },
      signal,
      (frame) =>
        frame.payload.case === "fileWriteResult"
          ? { value: frame.payload.value, final: true }
          : undefined,
    )) {
      return result;
    }
    throw new PeerUnavailableError("write stream ended without a result");
  }

  async *#stream<T>(
    payload: DataFrame["payload"],
    signal: AbortSignal | undefined,
    accept: (frame: DataFrame) => { value: T; final: boolean } | undefined,
  ): AsyncGenerator<T> {
    if (this.#ended) {
      throw this.#ended;
    }
    // A caller can abort while it waits for the shared session setup. The
    // abort event already fired then, so the listener below would never see
    // it. Reject before registering a stream or sending a frame.
    signal?.throwIfAborted();
    const streamId = this.#nextStreamId++;
    const queue = new AsyncQueue<DataFrame>();
    this.#streams.set(streamId, queue);
    const onAbort = () => {
      // Release the stream here and not only in the `finally` block below: a
      // caller can abort after a chunk and never resume this generator, which
      // is then suspended at its `yield` and never reaches `finally`. The
      // queued frames are dropped too; a resumed generator rejects with the
      // abort reason through the `throwIfAborted` call after its `yield`.
      queue.discard(signal?.reason);
      this.#streams.delete(streamId);
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    try {
      const kind = KIND_OF_REQUEST[payload.case as string];
      if (kind === undefined) {
        throw new Error("unsupported request payload");
      }
      await this.#send(
        create(DataFrameSchema, {
          streamId,
          sandboxId: this.#ctx.sandboxId,
          kind,
          payload,
        }),
        signal,
      );
      for await (const frame of queue) {
        // The queue hands out its buffered frames before it reports a stored
        // failure, which is right for a transport failure but not for the
        // cancellation. A peer exec uses this signal for both caller abort
        // and handle closure, so neither can deliver another buffered frame.
        signal?.throwIfAborted();
        if (frame.payload.case === "error") {
          throw connectErrorFromDetail(frame.payload.value);
        }
        const accepted = accept(frame);
        if (accepted === undefined) {
          // A frame kind of a newer schema or one that this request does not
          // expect; ignore it.
          continue;
        }
        yield accepted.value;
        // The consumer can abort while it handles the yielded value.
        signal?.throwIfAborted();
        if (accepted.final) {
          return;
        }
      }
      if (this.#ended) {
        throw this.#ended;
      }
    } finally {
      signal?.removeEventListener("abort", onAbort);
      this.#streams.delete(streamId);
    }
  }

  /**
   * Sends one frame. The data channel carries one length-prefixed byte
   * stream, so the messages of two frames must never interleave. A frame
   * spans many messages and waits for the send buffer between them; the
   * sends of concurrent requests therefore run one after another, and each
   * holds the turn for all messages of its frame. A caller can abort while
   * its frame waits for the turn, so the turn re-checks the signal before it
   * sends the first message and skips a cancelled frame; a frame that is
   * already in progress always completes, because a partial frame would
   * corrupt the byte stream. The caller itself returns as soon as its signal
   * aborts, whether its frame waits for the turn or is in progress.
   */
  async #send(
    frame: DataFrame,
    signal: AbortSignal | undefined,
  ): Promise<void> {
    // Encode before the turn so that the critical section is only I/O.
    let messages: Uint8Array<ArrayBuffer>[];
    try {
      messages = encodeMessages(frame);
    } catch (error) {
      if (error instanceof FrameCodecError) {
        // A cause from the codec would classify this as a transport interruption.
        throw new ConnectError(
          "request exceeds the peer frame size limit",
          Code.InvalidArgument,
        );
      }
      throw error;
    }
    const previous = this.#sendTail;
    const turn = previous.then(() => {
      signal?.throwIfAborted();
      return this.#writeMessages(messages, signal);
    });
    // The next sender waits for this turn to finish, whether it failed or
    // not; the failure itself reaches only the caller of this frame.
    this.#sendTail = turn.catch(() => {});
    // The caller does not wait for the turn longer than its signal allows:
    // an abort returns the abort reason at once, even while a frame of
    // another request holds the turn. The queued turn stays in the chain and
    // re-checks the signal when it starts, so it writes nothing.
    await rejectOnAbort(turn, signal);
  }

  async #writeMessages(
    messages: Uint8Array<ArrayBuffer>[],
    signal: AbortSignal | undefined,
  ): Promise<void> {
    let deadline: number | undefined;
    for (const [index, message] of messages.entries()) {
      // Only the first message may be cancelled: once it is sent, the frame
      // must complete or the byte stream would be corrupted.
      const cancellable = index === 0 ? signal : undefined;
      // The wait loops: after it wakes, another condition (a session end, an
      // abort or a buffer that filled again) can hold, so re-check before
      // every send.
      while (!this.#ended && this.#channel.bufferedAmount > SEND_BUFFER_HIGH) {
        cancellable?.throwIfAborted();
        const remaining =
          deadline === undefined ? undefined : deadline - this.#ctx.clock.now();
        if (remaining !== undefined && remaining <= 0) {
          this.#terminate(
            new PeerSendStalledError(
              "data channel send stalled in the middle of a frame",
            ),
          );
          break;
        }
        await this.#waitForBufferLow(cancellable, remaining);
      }
      if (this.#ended) {
        throw this.#ended;
      }
      cancellable?.throwIfAborted();
      try {
        this.#channel.send(message);
      } catch (error) {
        if (index === 0) {
          if (this.#channel.readyState !== "open") {
            // A channel that is closing or closed fails every send, and the
            // close event that would retire the session may not have arrived
            // yet. Retire it now, so the failure is a peer failure that moves
            // an automatic handle to the relay instead of a send error that
            // leaves a dead session installed.
            this.#terminate(
              new PeerUnavailableError("data channel is not open", {
                cause: error,
              }),
            );
            throw this.#ended;
          }
          // Nothing of this frame is on the byte stream and the channel is
          // still open, so the session stays usable and the caller sees the
          // send failure.
          throw error;
        }
        // A prefix of the frame is already queued, so no later frame can
        // follow it: the decoder of the agent would read the next frame as
        // the rest of this one. Retire the session; the waiting calls see it
        // ended and recover as they do for any other peer failure.
        this.#terminate(
          new PeerUnavailableError(
            "data channel send failed in the middle of a frame",
            { cause: error },
          ),
        );
        throw this.#ended;
      }
      if (index + 1 < messages.length) {
        deadline = this.#ctx.clock.now() + SEND_STALL_MS;
      }
    }
  }

  /**
   * Resolves when the send buffer drains, the channel closes, the session
   * ends, the caller aborts or the remaining send time passes.
   */
  async #waitForBufferLow(
    signal: AbortSignal | undefined,
    remaining: number | undefined,
  ): Promise<void> {
    const { promise, resolve } = Promise.withResolvers<void>();
    const wake = () => resolve();
    const stop = remaining === undefined ? undefined : new AbortController();
    this.#bufferWaiters.add(wake);
    this.#channel.addEventListener("bufferedamountlow", wake);
    this.#channel.addEventListener("close", wake);
    signal?.addEventListener("abort", wake, { once: true });
    try {
      if (remaining === undefined) {
        await promise;
      } else {
        await Promise.race([
          promise,
          this.#ctx.clock.sleep(remaining, stop?.signal),
        ]);
      }
    } finally {
      stop?.abort();
      this.#bufferWaiters.delete(wake);
      this.#channel.removeEventListener("bufferedamountlow", wake);
      this.#channel.removeEventListener("close", wake);
      signal?.removeEventListener("abort", wake);
    }
  }

  #onMessage(event: unknown): void {
    const data = (event as { data?: unknown }).data;
    // Binary data of any realm: `instanceof` misses an ArrayBuffer or a
    // Uint8Array that another realm built (for example a WebRTC
    // implementation in a `node:vm` context). A Uint8Array supplies only the
    // bytes of its own view; any other type (a string, a DataView) ends the
    // session.
    const bytes = isArrayBuffer(data)
      ? new Uint8Array(data)
      : isUint8Array(data)
        ? data
        : undefined;
    if (bytes === undefined) {
      this.#terminate(
        new PeerUnavailableError("non-binary data channel message"),
      );
      return;
    }
    let result;
    try {
      result = this.#decoder.push(bytes);
    } catch {
      this.#terminate(new PeerUnavailableError("decode failed"));
      return;
    }
    const { frames, error } = result;
    for (const frame of frames) {
      const invalid = validateFrame(frame);
      if (invalid !== undefined) {
        // A frame of a newer schema or one that breaks a framing rule fails
        // only its own stream, so the operation ends with the error instead
        // of waiting for a frame that it can use. On stream_id 0 and on a
        // stream that is not open there is nothing to fail, so the frame is
        // ignored. Frames that the stream already queued are delivered first.
        const queue = this.#streams.get(frame.streamId);
        if (queue !== undefined) {
          safeLog(this.#ctx.logger, {
            event: LogEvent.InvalidFrame,
            sandboxId: this.#ctx.sandboxId,
            reason: invalid.message,
          });
          queue.fail(
            new InvalidFrameError(invalid.message, { cause: invalid }),
          );
          this.#streams.delete(frame.streamId);
        }
        continue;
      }
      // Only a session-end frame that passed validation ends the session; an
      // invalid one was handled above like any other invalid frame.
      if (frame.kind === DataFrameKind.SESSION_END) {
        const reason =
          frame.payload.case === "sessionEnd"
            ? frame.payload.value.reason
            : SessionEndReason.UNSPECIFIED;
        safeLog(this.#ctx.logger, {
          event: LogEvent.SessionEnded,
          sandboxId: this.#ctx.sandboxId,
          reason: SessionEndReason[reason],
        });
        this.#terminate(new SessionEndedError(reason));
        return;
      }
      this.#enqueue(frame);
    }
    if (error !== undefined) {
      this.#terminate(new PeerUnavailableError(error.message));
    }
  }

  /**
   * Queues a frame for its stream. The receive callback cannot wait for a
   * slow consumer, and the data channel cannot be paused from JavaScript, so
   * a stream that already holds the maximum frames or bytes fails at once
   * instead of waiting as the Go SDK does for 10 seconds. The overflowing
   * frame is dropped and the frames that follow on that stream find no
   * stream. The consumer first takes the frames that are queued, so every
   * delivered frame keeps its offset, and the operation continues on a new
   * stream from the delivered offsets. Other streams and the session are not
   * affected.
   */
  #enqueue(frame: DataFrame): void {
    const queue = this.#streams.get(frame.streamId);
    if (queue === undefined) {
      return;
    }
    const size = queuedBytesOf(frame);
    if (
      queue.length >= STREAM_QUEUE_MAX_FRAMES ||
      queue.bytes + size > STREAM_QUEUE_MAX_BYTES
    ) {
      safeLog(this.#ctx.logger, {
        event: LogEvent.StreamOverrun,
        sandboxId: this.#ctx.sandboxId,
        queuedFrames: queue.length,
        queuedBytes: queue.bytes,
      });
      queue.fail(
        new PeerStreamOverrunError(
          "the consumer did not keep up with the peer-to-peer stream",
        ),
      );
      this.#streams.delete(frame.streamId);
      return;
    }
    queue.push(frame, size);
  }

  #terminate(error: Error): void {
    if (this.#ended) {
      return;
    }
    this.#ended = error;
    this.#pc.removeEventListener("iceconnectionstatechange", this.#onIceState);
    // Wake the senders that wait for buffer space; they see the end and stop
    // without a further send. The queued senders behind them follow in turn.
    for (const wake of [...this.#bufferWaiters]) {
      wake();
    }
    for (const queue of this.#streams.values()) {
      queue.fail(error);
    }
    this.#streams.clear();
    try {
      this.#channel.close();
    } catch {
      // Already closed.
    }
    this.#pc.close();
  }
}

const KIND_OF_REQUEST: Readonly<Record<string, DataFrameKind>> = {
  execRequest: DataFrameKind.EXEC_REQUEST,
  execAttachRequest: DataFrameKind.EXEC_ATTACH_REQUEST,
  fileReadRequest: DataFrameKind.FILE_READ_REQUEST,
  fileWriteChunk: DataFrameKind.FILE_WRITE_CHUNK,
};

/**
 * A promise that resolves when the channel opens. It listens from the call on
 * and never rejects, so it needs no timer and no handler before it is awaited.
 */
function channelOpened(
  channel: DataChannelLike,
  clock: OperationContext["clock"],
): Promise<number> {
  return new Promise<number>((resolve) => {
    const onOpen = () => {
      channel.removeEventListener("open", onOpen);
      resolve(clock.now());
    };
    channel.addEventListener("open", onOpen);
  });
}

/**
 * Starts a setup window. The completion timestamp also covers events that
 * arrive before the wait begins or while the timer callback is delayed.
 */
async function waitForSetupCompletion(
  completed: Promise<number>,
  ctx: OperationContext,
  signal: AbortSignal | undefined,
  timeoutMessage: string,
): Promise<void> {
  const deadline = ctx.clock.now() + Timing.dataChannelOpenMs;
  const stop = new AbortController();
  try {
    const completedAt = await Promise.race([
      completed,
      ctx.clock.sleep(Timing.dataChannelOpenMs, anySignal(stop.signal, signal)),
    ]);
    signal?.throwIfAborted();
    if (completedAt === undefined || completedAt >= deadline) {
      throw new PeerUnavailableError(timeoutMessage);
    }
  } finally {
    stop.abort();
  }
}

async function waitForGathering(
  pc: PeerConnectionLike,
  ctx: OperationContext,
  signal: AbortSignal | undefined,
): Promise<void> {
  if (pc.iceGatheringState === "complete") {
    signal?.throwIfAborted();
    return;
  }
  const gathering = Promise.withResolvers<number>();
  const onChange = () => {
    if (pc.iceGatheringState === "complete") {
      gathering.resolve(ctx.clock.now());
    }
  };
  pc.addEventListener("icegatheringstatechange", onChange);
  try {
    await waitForSetupCompletion(
      gathering.promise,
      ctx,
      signal,
      "ICE gathering did not complete",
    );
  } finally {
    pc.removeEventListener("icegatheringstatechange", onChange);
  }
}

/**
 * Settles with `promise`, or rejects with the abort reason as soon as the
 * signal aborts. `promise` keeps running; a later failure of it is handled
 * by this race, so it never becomes an unhandled rejection.
 */
function rejectOnAbort<T>(
  promise: Promise<T>,
  signal: AbortSignal | undefined,
): Promise<T> {
  if (signal === undefined) {
    return promise;
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(signal.reason);
    if (signal.aborted) {
      onAbort();
    } else {
      signal.addEventListener("abort", onAbort, { once: true });
    }
    promise.then(
      (value) => {
        signal.removeEventListener("abort", onAbort);
        resolve(value);
      },
      (error: unknown) => {
        signal.removeEventListener("abort", onAbort);
        reject(error);
      },
    );
  });
}

function anySignal(a: AbortSignal, b: AbortSignal | undefined): AbortSignal {
  return b === undefined ? a : AbortSignal.any([a, b]);
}
