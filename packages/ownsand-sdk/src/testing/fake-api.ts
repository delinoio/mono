// SPDX-License-Identifier: Apache-2.0
import {
  create,
  type DescMessage,
  type DescMethod,
  fromBinary,
  type Message,
  toBinary,
} from "@bufbuild/protobuf";
import { base64Encode } from "@bufbuild/protobuf/wire";
import {
  durationFromMs,
  MethodOptions_IdempotencyLevel,
} from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { codeToHttpStatus } from "@connectrpc/connect/protocol-connect";
import { ErrorDetailSchema } from "@delino/ownsand-protos/v1/common_pb";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { WarmPoolService } from "@delino/ownsand-protos/v1/warm_pool_pb";
import type { VirtualClock } from "./virtual-clock.ts";

/** Waits in virtual time inside a stream script. */
export class Sleep {
  constructor(readonly ms: number) {}
}
/** Ends the response body with a transport error (no end-of-stream message). */
export class Disconnect {
  /** The message of the transport `TypeError`. */
  constructor(readonly message: string = "terminated: other side closed") {}
}
/** Ends the response body cleanly but without the end-of-stream message. */
export class Eof {}
/**
 * Sends the first `bytes` bytes of one message's envelope and closes the
 * response body: the body ends inside the envelope, without an end-of-stream
 * message.
 */
export class Truncate {
  constructor(
    readonly message: Message,
    readonly bytes: number,
  ) {
    if (!Number.isSafeInteger(bytes) || bytes < 1) {
      throw new RangeError(
        `Truncate bytes must be a positive integer, received ${String(bytes)}`,
      );
    }
  }
}
/**
 * Sends one message in byte pieces with a delay between pieces. The piece
 * count must be a positive safe integer: a zero, negative, fractional or
 * non-finite count would make the piece size non-positive or `NaN`, and the
 * synchronous piece loop would never end. The constructor rejects such a count
 * with a `RangeError` before the stream starts.
 */
export class Trickle {
  constructor(
    readonly message: Message,
    readonly pieces: number,
    readonly gapMs: number,
  ) {
    if (!Number.isSafeInteger(pieces) || pieces < 1) {
      throw new RangeError(
        `Trickle pieces must be a positive integer, received ${String(pieces)}`,
      );
    }
  }
}
/** Hangs until the request is aborted or the reader cancels. */
export class Hang {}

export type StreamStep =
  Message | Sleep | Disconnect | Eof | Truncate | Trickle | Hang;

export interface CallRecord {
  /** The origin that the call went to. */
  origin: string;
  path: string;
  method: string;
  headers: Headers;
  request: Message;
}

export interface CallContext {
  headers: Headers;
  signal: AbortSignal;
  /** The number of earlier calls of this method. */
  index: number;
}

export type UnaryHandler = (
  request: any,
  call: CallContext,
) =>
  | Promise<Message | Record<string, unknown>>
  | Message
  | Record<string, unknown>;
export type StreamHandler = (
  request: any,
  call: CallContext,
) => AsyncIterable<StreamStep> | Iterable<StreamStep>;

const SERVICES = [
  OrganizationService,
  DeviceService,
  ApiKeyService,
  SandboxService,
  SnapshotService,
  WarmPoolService,
  DataPathService,
  RelayService,
  BillingService,
];

const METHODS = new Map<string, DescMethod>();
for (const service of SERVICES) {
  for (const method of service.methods) {
    // The fake accepts POST only. A real Connect handler also accepts GET for
    // a unary method that declares NO_SIDE_EFFECTS, with the message in the
    // query string, which the fake does not decode. No OwnSand RPC declares
    // it today; fail at load time if one starts to, so the fake is extended
    // instead of silently answering GET with an empty message.
    if (method.idempotency === MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS) {
      throw new Error(
        `FakeApi cannot serve GET for ${service.typeName}/${method.name}: add GET query decoding`,
      );
    }
    METHODS.set(`/${service.typeName}/${method.name}`, method);
  }
}

/** Thrown by a unary handler to make fetch reject (a lost response). */
export class LostResponse extends Error {}

const CODE_NAMES: Record<number, string> = {
  [Code.Canceled]: "canceled",
  [Code.Unknown]: "unknown",
  [Code.InvalidArgument]: "invalid_argument",
  [Code.DeadlineExceeded]: "deadline_exceeded",
  [Code.NotFound]: "not_found",
  [Code.AlreadyExists]: "already_exists",
  [Code.PermissionDenied]: "permission_denied",
  [Code.ResourceExhausted]: "resource_exhausted",
  [Code.FailedPrecondition]: "failed_precondition",
  [Code.Aborted]: "aborted",
  [Code.OutOfRange]: "out_of_range",
  [Code.Unimplemented]: "unimplemented",
  [Code.Internal]: "internal",
  [Code.Unavailable]: "unavailable",
  [Code.DataLoss]: "data_loss",
  [Code.Unauthenticated]: "unauthenticated",
};

function errorJson(error: ConnectError): Record<string, unknown> {
  const details = error.findDetails(ErrorDetailSchema).map((detail) => ({
    type: ErrorDetailSchema.typeName,
    value: base64Encode(toBinary(ErrorDetailSchema, detail), "std_raw"),
  }));
  return {
    code: CODE_NAMES[error.code] ?? "unknown",
    message: error.rawMessage,
    ...(details.length > 0 ? { details } : {}),
  };
}

function envelope(flags: number, data: Uint8Array): Uint8Array {
  const out = new Uint8Array(5 + data.length);
  out[0] = flags;
  new DataView(out.buffer).setUint32(1, data.length);
  out.set(data, 5);
  return out;
}

async function nextStreamStep(
  steps: AsyncGenerator<StreamStep>,
  signal: AbortSignal,
): Promise<IteratorResult<StreamStep>> {
  const aborted = Promise.withResolvers<never>();
  const onAbort = () => aborted.reject(signal.reason);
  signal.addEventListener("abort", onAbort, { once: true });
  try {
    // Keep observing next() if the script settles after the abort.
    return await Promise.race([steps.next(), aborted.promise]);
  } finally {
    signal.removeEventListener("abort", onAbort);
  }
}

/**
 * Reads a whole body, rejecting with the signal's reason as soon as the signal
 * aborts, even when the body source never produces another chunk. The reader is
 * canceled on abort so a stalled source is released, without waiting for the
 * source's cancel to settle.
 */
async function readRequestBody(
  source: Request | Response,
  signal: AbortSignal,
): Promise<Uint8Array> {
  const reader = source.body?.getReader();
  if (reader === undefined) return new Uint8Array(0);
  const aborted = Promise.withResolvers<never>();
  const onAbort = () => aborted.reject(signal.reason);
  signal.addEventListener("abort", onAbort, { once: true });
  const chunks: Uint8Array[] = [];
  try {
    const readAll = async () => {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) return;
        chunks.push(value);
      }
    };
    const reading = readAll();
    // Keep observing the read if it settles after the abort.
    reading.catch(() => {});
    await Promise.race([reading, aborted.promise]);
  } catch (error) {
    // Do not await the cancel: a source whose cancel() never settles must not
    // keep the call pending or the body locked. Its eventual rejection is
    // observed here so it cannot become an unhandled rejection.
    if (signal.aborted) reader.cancel(signal.reason).catch(() => {});
    throw error;
  } finally {
    signal.removeEventListener("abort", onAbort);
    reader.releaseLock();
  }
  const out = new Uint8Array(chunks.reduce((n, c) => n + c.length, 0));
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.length;
  }
  return out;
}

/**
 * An in-memory control plane that speaks the Connect protocol (binary) over
 * a `fetch` function, so the SDK runs its real Connect client stack. Tests
 * register handlers per method and read the call log.
 */
export class FakeApi {
  readonly origin: string;
  readonly calls: CallRecord[] = [];
  readonly #clock: VirtualClock;
  readonly #unary = new Map<string, UnaryHandler>();
  readonly #stream = new Map<string, StreamHandler>();
  readonly #counts = new Map<string, number>();
  /** URLs of every fetch, including refused ones. */
  readonly fetchedUrls: string[] = [];

  constructor(clock: VirtualClock, origin = "https://ownsand.api.test") {
    this.#clock = clock;
    this.origin = origin;
  }

  unary(
    service: { typeName: string },
    method: string,
    handler: UnaryHandler,
  ): this {
    this.#unary.set(`/${service.typeName}/${method}`, handler);
    return this;
  }

  stream(
    service: { typeName: string },
    method: string,
    handler: StreamHandler,
  ): this {
    this.#stream.set(`/${service.typeName}/${method}`, handler);
    return this;
  }

  /** Calls of one method, in order. */
  callsOf(method: string): CallRecord[] {
    return this.calls.filter((c) => c.method === method);
  }

  readonly fetch: typeof globalThis.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input);
    this.fetchedUrls.push(url.href);
    const requestInput =
      input instanceof Request ? new Request(input, init) : undefined;
    // Like a real fetch, a call that is canceled before it is dispatched
    // rejects with the signal's reason and reaches no handler. It must leave
    // no call record and consume no per-method index, so the next live call
    // sees the script start.
    const signal =
      requestInput?.signal ?? init?.signal ?? new AbortController().signal;
    if (signal.aborted) throw signal.reason;
    const path = url.pathname;
    const method = METHODS.get(path);
    if (method === undefined) {
      return new Response(null, { status: 404 });
    }
    // Like the Connect Go handler, answer 405 with an Allow header for any
    // other HTTP method before the body is read and before any handler runs.
    // A rejected request leaves no call record and consumes no per-method
    // index. A bare fetch call without a method is a GET, like a real fetch.
    const httpMethod = (
      requestInput?.method ??
      init?.method ??
      "GET"
    ).toUpperCase();
    if (httpMethod !== "POST") {
      return new Response(null, { status: 405, headers: { allow: "POST" } });
    }
    const headers = new Headers(requestInput?.headers ?? init?.headers);
    const body = await readRequestBody(
      requestInput ?? new Response(init?.body as BodyInit),
      signal,
    );
    // The body read is asynchronous, so the caller can cancel during it.
    if (signal.aborted) throw signal.reason;
    const index = this.#counts.get(path) ?? 0;
    this.#counts.set(path, index + 1);
    // A streaming handler also observes reader cancellation through
    // CallContext.signal, like a server noticing a closed response. Unary
    // handlers keep the request signal.
    const readerCancellation = new AbortController();
    const bodySignal = AbortSignal.any([signal, readerCancellation.signal]);
    const call: CallContext = {
      headers,
      signal: method.methodKind === "unary" ? signal : bodySignal,
      index,
    };
    if (method.methodKind === "unary") {
      const request = fromBinary(method.input, body);
      this.calls.push({
        origin: url.origin,
        path,
        method: method.name,
        headers,
        request,
      });
      const handler = this.#unary.get(path);
      if (handler === undefined) {
        return this.#unaryError(
          new ConnectError(`no fake for ${path}`, Code.Unimplemented),
        );
      }
      // Like a real fetch, a unary call whose signal aborts rejects with the
      // signal's reason even while the handler has not answered, so a stalled
      // handler (one that never settles) does not outlive its caller.
      let onAbort: (() => void) | undefined;
      const aborted = new Promise<never>((_, reject) => {
        if (signal.aborted) {
          reject(signal.reason);
          return;
        }
        onAbort = () => reject(signal.reason);
        signal.addEventListener("abort", onAbort, { once: true });
      });
      aborted.catch(() => {});
      try {
        const response = await Promise.race([
          (async () => handler(request, call))(),
          aborted,
        ]);
        // A handler that aborts the caller's signal and then returns settles
        // the race with its response before the abort rejection, because the
        // handler already ran synchronously. A real fetch whose signal aborted
        // never resolves, so reject with the reason instead of the response.
        if (signal.aborted) {
          throw signal.reason;
        }
        return new Response(
          toBinary(method.output, toMessage(method.output, response)),
          { status: 200, headers: { "content-type": "application/proto" } },
        );
      } catch (error) {
        // The abort is authoritative over any handler outcome. A handler that
        // aborts and then throws synchronously rejects before the abort
        // promise can win the race, so do not map its error to a response.
        if (signal.aborted) {
          throw signal.reason;
        }
        if (error instanceof LostResponse) {
          throw new TypeError("fetch failed: connection reset");
        }
        return this.#unaryError(ConnectError.from(error));
      } finally {
        if (onAbort !== undefined) {
          signal.removeEventListener("abort", onAbort);
        }
      }
    }
    // Server streaming: one enveloped request message.
    const request = fromBinary(method.input, body.subarray(5));
    this.calls.push({
      origin: url.origin,
      path,
      method: method.name,
      headers,
      request,
    });
    const handler = this.#stream.get(path);
    const clock = this.#clock;
    const output = method.output;
    const steps = handler
      ? (async function* () {
          yield* handler(request, call);
        })()
      : (async function* (): AsyncGenerator<StreamStep> {
          throw new ConnectError(`no fake for ${path}`, Code.Unimplemented);
        })();
    // pull() observes an abort only while it runs, and a full queue (the
    // default high-water mark is one frame) stops the stream from calling it.
    // Observe the caller's abort here too, so an undrained stream errors with
    // the reason, drops its buffered frames and starts handler cleanup like a
    // real fetch body. Reader cancellation is handled by cancel().
    let detachAbort = () => {};
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        const onAbort = () => {
          controller.error(signal.reason);
          // return() can wait for a pending next() before it runs cleanup.
          void steps.return(undefined).catch(() => {});
        };
        signal.addEventListener("abort", onAbort, { once: true });
        detachAbort = () => signal.removeEventListener("abort", onAbort);
      },
      async pull(controller) {
        try {
          for (;;) {
            bodySignal.throwIfAborted();
            let next: IteratorResult<StreamStep>;
            try {
              next = await nextStreamStep(steps, bodySignal);
            } catch (error) {
              bodySignal.throwIfAborted();
              controller.enqueue(
                envelope(
                  2,
                  new TextEncoder().encode(
                    JSON.stringify({
                      error: errorJson(ConnectError.from(error)),
                    }),
                  ),
                ),
              );
              detachAbort();
              controller.close();
              return;
            }
            bodySignal.throwIfAborted();
            if (next.done) {
              controller.enqueue(envelope(2, new TextEncoder().encode("{}")));
              detachAbort();
              controller.close();
              return;
            }
            const step = next.value;
            if (step instanceof Sleep) {
              await clock.sleep(step.ms, bodySignal);
              // Keep consecutive Sleep steps in this pull. The stream can
              // wait for more data without calling pull again.
              continue;
            }
            if (step instanceof Eof || step instanceof Disconnect) {
              detachAbort();
              if (step instanceof Eof) {
                controller.close();
              } else {
                controller.error(new TypeError(step.message));
              }
              // Publish the terminal result before cleanup, which can wait or fail.
              await steps.return(undefined).catch(() => {});
              return;
            }
            if (step instanceof Truncate) {
              const bytes = envelope(
                0,
                toBinary(output, step.message as never),
              );
              if (step.bytes >= bytes.length) {
                controller.error(
                  new RangeError(
                    `Truncate bytes (${String(step.bytes)}) must be less than the envelope length (${String(bytes.length)})`,
                  ),
                );
                detachAbort();
                return;
              }
              controller.enqueue(bytes.subarray(0, step.bytes));
              detachAbort();
              controller.close();
              // Publish the terminal result before cleanup, which can wait or fail.
              await steps.return(undefined).catch(() => {});
              return;
            }
            if (step instanceof Hang) {
              return await new Promise<never>((_, reject) => {
                bodySignal.addEventListener(
                  "abort",
                  () => reject(bodySignal.reason),
                  { once: true },
                );
              });
            }
            if (step instanceof Trickle) {
              const bytes = envelope(
                0,
                toBinary(output, step.message as never),
              );
              const size = Math.ceil(bytes.length / step.pieces);
              for (let i = 0; i < bytes.length; i += size) {
                if (i > 0) {
                  await clock.sleep(step.gapMs, bodySignal);
                  bodySignal.throwIfAborted();
                }
                controller.enqueue(bytes.subarray(i, i + size));
              }
              return;
            }
            controller.enqueue(envelope(0, toBinary(output, step as never)));
            return;
          }
        } catch (error) {
          if (readerCancellation.signal.aborted) return;
          // Anything else that fails here, such as a message that cannot be
          // encoded, also ends the body. An errored stream never calls cancel(),
          // so release the script and the abort observer now. Publish the error
          // first, because cleanup can cancel the reader or abort the call.
          controller.error(signal.aborted ? signal.reason : error);
          detachAbort();
          // return() can wait for a pending next() before it runs cleanup.
          void steps.return(undefined).catch(() => {});
        }
      },
      cancel(reason) {
        detachAbort();
        readerCancellation.abort(reason);
        // Async generators queue return() behind a pending next().
        void steps.return(undefined).catch(() => {});
      },
    });
    return new Response(stream, {
      status: 200,
      headers: { "content-type": "application/connect+proto" },
    });
  };

  #unaryError(error: ConnectError): Response {
    return new Response(JSON.stringify(errorJson(error)), {
      status: codeToHttpStatus(error.code),
      headers: { "content-type": "application/json" },
    });
  }
}

function toMessage(
  schema: DescMessage,
  value: Message | Record<string, unknown>,
): Message {
  return "$typeName" in value
    ? (value as Message)
    : create(schema, value as never);
}

/** Builds a ConnectError with an OwnSand ErrorDetail. */
export function ownsandError(
  code: Code,
  message: string,
  detail: {
    retryAfterMs?: number;
    sessionEndReason?: number;
    billingReason?: number;
  } = {},
): ConnectError {
  return new ConnectError(message, code, undefined, [
    {
      desc: ErrorDetailSchema,
      value: {
        code: code as number,
        message,
        retryAfter:
          detail.retryAfterMs === undefined
            ? undefined
            : durationFromMs(detail.retryAfterMs),
        sessionEndReason: detail.sessionEndReason ?? 0,
        billingReason: detail.billingReason ?? 0,
      },
    },
  ]);
}
