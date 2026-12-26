// SPDX-License-Identifier: Apache-2.0
import { isMessage, type Message } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  type ContextValues,
  createContextValues,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import {
  AttachExecResponseSchema,
  ExecResponseSchema,
  ReadFileResponseSchema,
  RelayService,
} from "@delino/ownsand-protos/v1/relay_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  OwnSandConfigError,
  OwnSandCredentialError,
  redactError,
  RelayStreamCompletedError,
} from "./errors.ts";
import { type Logger, LogEvent, safeLog } from "./logger.ts";

/** Production origin of the OwnSand control plane. */
export const DEFAULT_API_ORIGIN = "https://ownsand.api.delino.io";

/** Request header that carries the relay grant ID on relay RPCs. */
export const RELAY_GRANT_HEADER = "Ownsand-Relay-Grant-Id";

/**
 * Internal header that links a call to its byte activity listener. The
 * guarded fetch removes it before the request leaves the process.
 */
export const ACTIVITY_HEADER = "x-ownsand-sdk-activity";

/** One credential: an organization API key or a Logto access token source. */
export type Credential =
  | { readonly apiKey: string }
  | { readonly accessToken: () => string | Promise<string> };

/** Environment variables that the SDK reads. */
export enum EnvVar {
  ApiKey = "OWNSAND_API_KEY",
  Organization = "OWNSAND_ORG",
}

export type Env = Readonly<Record<string, string | undefined>>;

/** Reads the process environment when the runtime has one. */
export function processEnv(): Env {
  const p = (globalThis as { process?: { env?: Env } }).process;
  return p?.env ?? {};
}

/**
 * Splits the written authority and tail of a special-scheme URL. The URL
 * parser removes empty userinfo and normalizes dot segments in the path.
 * Like the parser, this split ignores leading and trailing C0 controls and
 * spaces, drops tabs and line breaks, and treats "\\" as a path separator.
 */
function splitWrittenOrigin(raw: string): [authority: string, tail: string] {
  const text = raw
    .replace(/^[\u0000-\u0020]+|[\u0000-\u0020]+$/g, "")
    .replace(/[\t\n\r]/g, "");
  const afterScheme = text.replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:[/\\]*/, "");
  const authorityEnd = afterScheme.search(/[/\\?#]|$/);
  return [afterScheme.slice(0, authorityEnd), afterScheme.slice(authorityEnd)];
}

/** Why a written value is not an acceptable http or https origin. */
enum OriginDefect {
  InvalidUrl = "invalid_url",
  Credentials = "credentials",
  Scheme = "scheme",
  PathQueryFragment = "path_query_fragment",
}

/**
 * Parses an http or https origin without credentials, path, query or
 * fragment. It returns the parsed URL or the first defect of the value.
 */
function parseHttpOrigin(raw: string): URL | OriginDefect {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return OriginDefect.InvalidUrl;
  }
  const isHttp = url.protocol === "https:" || url.protocol === "http:";
  const [authority, tail] = splitWrittenOrigin(raw);
  if (
    url.username !== "" ||
    url.password !== "" ||
    (isHttp && authority.includes("@"))
  ) {
    return OriginDefect.Credentials;
  }
  if (!isHttp) {
    return OriginDefect.Scheme;
  }
  if (
    url.pathname !== "/" ||
    url.search !== "" ||
    url.hash !== "" ||
    raw.includes("?") ||
    raw.includes("#") ||
    (tail !== "" && tail !== "/")
  ) {
    return OriginDefect.PathQueryFragment;
  }
  return url;
}

/**
 * Validates an API origin and returns it in canonical form. It must be an
 * http or https origin without credentials, path, query or fragment.
 */
export function resolveApiOrigin(value: string | undefined): string {
  const raw = value === undefined || value === "" ? DEFAULT_API_ORIGIN : value;
  const url = parseHttpOrigin(raw);
  switch (url) {
    case OriginDefect.InvalidUrl:
      throw new OwnSandConfigError("origin is not a valid URL");
    case OriginDefect.Credentials:
      throw new OwnSandConfigError("origin must not contain credentials");
    case OriginDefect.Scheme:
      throw new OwnSandConfigError("origin must use http or https");
    case OriginDefect.PathQueryFragment:
      throw new OwnSandConfigError(
        "origin must not have a path, query or fragment",
      );
  }
  return url.origin;
}

/**
 * Returns the canonical relay origin of an `AuthorizeRelayResponse`: the
 * configured API origin `apiOrigin` (already canonical) when `value` is
 * empty, or the canonical form of `value` (lowercase host, no default port).
 * It returns `undefined` for a value that is not acceptable: the credential
 * goes to the relay origin, so the value must be an origin with a host and
 * the scheme of the API origin (an https client never sends its credential
 * over plain HTTP), an optional port from 1 to 65535, at most a single "/" as
 * the path, and no user information, query or fragment.
 *
 * The value comes from the server, not from the caller, so the written form
 * is also stricter than the URL parser: it must be `<scheme>://<authority>`
 * without whitespace, control characters or backslashes, which the parser
 * would otherwise drop or repair.
 */
export function resolveRelayOrigin(
  value: string,
  apiOrigin: string,
): string | undefined {
  if (value === "") {
    return apiOrigin;
  }
  if (
    /[\u0000- \u007f\\]/.test(value) ||
    !/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/[^/]/.test(value)
  ) {
    return undefined;
  }
  const url = parseHttpOrigin(value);
  if (!(url instanceof URL)) {
    return undefined;
  }
  // The parser reads an empty port ("host:") as the default port.
  const [authority] = splitWrittenOrigin(value);
  if (
    authority.endsWith(":") ||
    url.protocol !== new URL(apiOrigin).protocol ||
    url.hostname === "" ||
    url.port === "0"
  ) {
    return undefined;
  }
  return url.origin;
}

/** Resolves the explicit credential or `OWNSAND_API_KEY`. */
export function resolveCredential(
  credential: Credential | undefined,
  env: Env,
): Credential {
  if (credential !== undefined) {
    if ("apiKey" in credential && credential.apiKey.trim() === "") {
      throw new OwnSandConfigError("apiKey must not be empty");
    }
    return credential;
  }
  const apiKey = env[EnvVar.ApiKey];
  if (apiKey !== undefined && apiKey.trim() !== "") {
    return { apiKey };
  }
  throw new OwnSandConfigError(
    `no credential: pass apiKey or accessToken, or set ${EnvVar.ApiKey}`,
  );
}

/** Tracks the bytes that arrive on the response body of a call. */
export class ActivityRegistry {
  readonly #listeners = new Map<string, () => void>();
  #next = 0;

  register(listener: () => void): { id: string; dispose: () => void } {
    const id = String(++this.#next);
    this.#listeners.set(id, listener);
    return { id, dispose: () => this.#listeners.delete(id) };
  }

  notify(id: string): void {
    this.#listeners.get(id)?.();
  }
}

export interface ConnectionOptions {
  origin: string;
  credential: Credential;
  organizationId: string | undefined;
  fetch: typeof globalThis.fetch;
  logger: Logger | undefined;
  activity: ActivityRegistry;
  now: () => number;
}

/**
 * Creates the Connect transport of a client. It sends the credential only to
 * the configured origin, fills a missing `organization_id` from the client
 * default, fails before sending when an RPC needs an organization that is
 * not set, reports byte activity and redacts the credential from errors.
 */
export function createApiTransport(options: ConnectionOptions): Transport {
  const relayCallerSignals = new WeakMap<ContextValues, AbortSignal>();
  const transport = createConnectTransport({
    baseUrl: options.origin,
    useBinaryFormat: true,
    fetch: guardedFetch(options),
    interceptors: [
      loggingInterceptor(options, relayCallerSignals),
      redactingInterceptor(options),
      organizationInterceptor(options.organizationId),
      credentialInterceptor(options),
    ],
  });
  return {
    unary: transport.unary,
    stream(method, signal, timeoutMs, header, input, contextValues) {
      let callContext = contextValues;
      if (
        options.logger !== undefined &&
        method.parent === RelayService &&
        signal !== undefined
      ) {
        // Connect gives interceptors a linked signal. Keep the original signal
        // per call so the logger can recognize an explicit caller abort. Use a
        // distinct context identity even if callers reuse their context values.
        callContext =
          contextValues === undefined
            ? createContextValues()
            : {
                get: contextValues.get.bind(contextValues),
                set(key, value) {
                  contextValues.set(key, value);
                  return this;
                },
                delete(key) {
                  contextValues.delete(key);
                  return this;
                },
              };
        relayCallerSignals.set(callContext, signal);
      }
      const opening = transport.stream(
        method,
        signal,
        timeoutMs,
        header,
        input,
        callContext,
      );
      // Connect starts the call now and first awaits it when the caller reads.
      // Handle an early rejection while keeping it on the original promise.
      void opening.catch(() => {});
      return opening;
    },
  };
}

/**
 * Returns the secret of one request. An access token callback can take
 * arbitrarily long, so the wait ends as soon as the request signal aborts:
 * a caller cancellation or the authorization deadline. A callback that
 * resolves after the abort is ignored and no RPC starts.
 */
async function currentSecret(
  credential: Credential,
  signal: AbortSignal,
): Promise<string> {
  if ("apiKey" in credential) {
    return credential.apiKey;
  }
  signal.throwIfAborted();
  // A synchronous throw of the callback stays a rejection of the race. A
  // failure of the callback is a terminal credential error that keeps the
  // callback's message; the abort reason of the race stays unwrapped.
  const token = await raceAbort(
    new Promise<string>((resolve, reject) => {
      const fail = (error: unknown) =>
        reject(
          new OwnSandCredentialError(callbackFailureMessage(error), {
            cause: error,
          }),
        );
      try {
        Promise.resolve(credential.accessToken()).then(resolve, fail);
      } catch (error) {
        fail(error);
      }
    }),
    signal,
  );
  if (typeof token !== "string" || token.trim() === "") {
    throw new OwnSandCredentialError("accessToken returned no token");
  }
  return token;
}

const CALLBACK_FAILED_MESSAGE = "accessToken callback failed";

/**
 * Returns the message of a failure of the access token callback. The callback
 * can reject with any value, so reading the message or formatting the value
 * can itself throw (for example a null-prototype object, a throwing getter or
 * a throwing toString). That must not escape the rejection handler, because
 * the call would then never end; a fixed message replaces the unreadable one.
 */
function callbackFailureMessage(error: unknown): string {
  try {
    const message = error instanceof Error ? error.message : String(error);
    return typeof message === "string" ? message : CALLBACK_FAILED_MESSAGE;
  } catch {
    return CALLBACK_FAILED_MESSAGE;
  }
}

/**
 * Settles with the promise or rejects with the abort reason of the signal,
 * whichever comes first. The single abort listener is removed on settlement,
 * and a later rejection of the losing promise is swallowed so that it does
 * not surface as an unhandled rejection. A late value can be discarded
 * asynchronously without delaying the abort.
 */
function raceAbort<T>(
  promise: Promise<T>,
  signal: AbortSignal,
  discard?: (value: T) => Promise<void>,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      signal.removeEventListener("abort", onAbort);
      reject(signal.reason);
    };
    signal.addEventListener("abort", onAbort);
    promise.then(
      (value) => {
        if (signal.aborted) {
          onAbort();
          void discard?.(value).catch(() => {});
          return;
        }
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
    }
  });
}

/**
 * Sets the Authorization header. A token that cannot be one bearer token
 * (whitespace or a control character inside it, or a character that no
 * header value can hold) ends the call with a terminal credential error
 * without a request. The error never holds the token: the `TypeError` of
 * `Headers.set` quotes the whole value, so it is neither passed on nor kept
 * as a cause. Only edge whitespace is allowed; it is trimmed before the
 * header is built, so the header holds exactly the bare token.
 */
function setAuthorization(headers: Headers, secret: string): void {
  const invalid = () =>
    new OwnSandCredentialError("accessToken returned an invalid token");
  const token = secret.trim();
  // `Headers.set` keeps an interior space, a tab and some control characters,
  // but a bearer token is one run of characters without whitespace or
  // controls, so a value like that is a malformed token and not a header.
  if (/[\p{Cc}\s]/u.test(token)) {
    throw invalid();
  }
  try {
    headers.set("Authorization", `Bearer ${token}`);
  } catch {
    throw invalid();
  }
}

function credentialInterceptor(options: ConnectionOptions): Interceptor {
  return (next) => async (req) => {
    if (new URL(req.url).origin !== options.origin) {
      throw new ConnectError(
        "refusing to send the credential to another origin",
        Code.PermissionDenied,
      );
    }
    const secret = await currentSecret(options.credential, req.signal);
    setAuthorization(req.header, secret);
    // Redact with the exact credential of this request. The access token
    // differs per request, so the value lives only in this closure and never
    // in state that concurrent requests share. A server may echo the value
    // that the header normalization kept, so that form is redacted too.
    return redactCall(next, req, [secret, secret.trim()]);
  };
}

/**
 * Calls the next handler and redacts the given secrets from errors of the
 * call, including errors that end a response stream.
 */
async function redactCall(
  next: Parameters<Interceptor>[0],
  req: Parameters<ReturnType<Interceptor>>[0],
  secrets: readonly string[],
): ReturnType<ReturnType<Interceptor>> {
  let res;
  try {
    res = await next(req);
  } catch (error) {
    throw redactError(error, secrets);
  }
  if (!res.stream) {
    return res;
  }
  const inner = res.message;
  return {
    ...res,
    message: (async function* () {
      try {
        yield* inner;
      } catch (error) {
        throw redactError(error, secrets);
      }
    })(),
  };
}

/**
 * Applies the client organization to the request of one call. A unary call
 * carries its request message directly. A server-streaming call also marks
 * the request as a stream, but carries exactly one message inside an async
 * iterable, so that message is read and filled in the same way. The public
 * RPCs have no client-streaming or bidirectional method.
 */
function organizationInterceptor(defaultOrg: string | undefined): Interceptor {
  const fill = (
    methodName: string,
    message: { organizationId?: string },
  ): { organizationId?: string } => {
    if (message.organizationId !== undefined && message.organizationId !== "") {
      return message;
    }
    if (defaultOrg === undefined || defaultOrg === "") {
      throw new ConnectError(
        `${methodName} needs an organization: set organizationId on the client, ${EnvVar.Organization}, or the request`,
        Code.InvalidArgument,
      );
    }
    return { ...message, organizationId: defaultOrg };
  };
  return (next) => async (req) => {
    if (!("organizationId" in req.method.input.field)) {
      return next(req);
    }
    if (req.stream) {
      if (req.method.methodKind !== "server_streaming") {
        return next(req);
      }
      // Read the single request before the call starts, so a missing
      // organization fails the call locally and before any fetch.
      const source = req.message[Symbol.asyncIterator]();
      const first = await source.next();
      if (first.done === true) {
        return next({ ...req, message: (async function* () {})() });
      }
      const filled = fill(
        req.method.name,
        first.value as { organizationId?: string },
      );
      return next({
        ...req,
        message: (async function* () {
          try {
            yield filled as typeof first.value;
            // A server-streaming request has no further message.
            for (;;) {
              const more = await source.next();
              if (more.done === true) {
                return;
              }
              yield more.value;
            }
          } finally {
            await source.return?.();
          }
        })(),
      });
    }
    return next({
      ...req,
      message: fill(
        req.method.name,
        req.message as { organizationId?: string },
      ) as unknown as typeof req.message,
    });
  };
}

/**
 * Redacts the static API key. The credential interceptor redacts the
 * per-request secret, which for an access token is known only there.
 */
function redactingInterceptor(options: ConnectionOptions): Interceptor {
  const secrets = (): string[] =>
    "apiKey" in options.credential ? [options.credential.apiKey] : [];
  return (next) => (req) => redactCall(next, req, secrets());
}

function isRelayTerminal(message: Message): boolean {
  if (isMessage(message, ReadFileResponseSchema)) {
    return message.event?.event.case === "end";
  }
  if (
    isMessage(message, ExecResponseSchema) ||
    isMessage(message, AttachExecResponseSchema)
  ) {
    const event = message.event?.event.case;
    return event === "exited" || event === "failed" || event === "sandboxEnded";
  }
  return false;
}

/**
 * Logs one `rpc` record per call with its terminal outcome. A unary call is
 * recorded when the response arrives or the call fails. A server-streaming
 * call resolves as soon as the stream opens, so its outcome is recorded when
 * the consumer ends it: `ok` when the stream completes, the Connect code (or
 * `unknown`) of the error that ends it, or `Canceled` when the consumer or
 * the caller ends the call before the stream ends. A stream that nobody
 * iterates records nothing after it opens. The record never carries stream
 * content.
 */
function loggingInterceptor(
  options: ConnectionOptions,
  relayCallerSignals: WeakMap<ContextValues, AbortSignal>,
): Interceptor {
  return (next) => async (req) => {
    const logger = options.logger;
    if (logger === undefined) {
      return next(req);
    }
    const started = options.now();
    const rpc = `${req.service.typeName}/${req.method.name}`;
    let recorded = false;
    const record = (code: string): void => {
      if (recorded) {
        return;
      }
      recorded = true;
      safeLog(logger, {
        event: LogEvent.Rpc,
        rpc,
        durationMs: options.now() - started,
        code,
      });
    };
    const codeOf = (error: unknown): string =>
      error instanceof ConnectError ? Code[error.code] : "unknown";
    let res;
    try {
      res = await next(req);
    } catch (error) {
      let code: string;
      if (req.signal.aborted && (!req.stream || req.service === RelayService)) {
        // Connect classifies the linked abort reason after this catch.
        const reason: unknown = req.signal.reason;
        code =
          reason instanceof ConnectError
            ? Code[reason.code]
            : Code[Code.Canceled];
      } else {
        code = codeOf(error);
      }
      record(code);
      throw error;
    }
    if (!res.stream) {
      record("ok");
      return res;
    }
    const inner = res.message;
    return {
      ...res,
      message: (async function* () {
        const callerSignal = relayCallerSignals.get(req.contextValues);
        let terminalYielded = false;
        // Connect handles iterator return() by aborting with its default
        // AbortError and draining the interceptor chain. Caller aborts carry
        // the original reason, and timeouts carry a Connect error. The sandbox
        // helpers use their own completion reason when they stop at a terminal.
        const closedAfterTerminal = (): boolean => {
          const reason = req.signal.reason;
          return (
            reason instanceof RelayStreamCompletedError ||
            (terminalYielded &&
              reason instanceof DOMException &&
              reason.name === "AbortError" &&
              reason !== callerSignal?.reason)
          );
        };
        let outcome = Code[Code.Canceled];
        try {
          for await (const message of inner) {
            terminalYielded =
              !req.signal.aborted &&
              req.service === RelayService &&
              isRelayTerminal(message);
            yield message;
          }
          outcome =
            !req.signal.aborted || closedAfterTerminal()
              ? "ok"
              : Code[Code.Canceled];
        } catch (error) {
          outcome = closedAfterTerminal() ? "ok" : codeOf(error);
          throw error;
        } finally {
          record(outcome);
        }
      })(),
    };
  };
}

/**
 * Wraps a response body so that an abort of `signal` ends it. The wrapper
 * errors with the abort reason and cancels the underlying body, even when
 * that body does not react to the request signal (for example, the body of
 * a custom fetch that stays pending after its headers). The listener is
 * removed when the body ends, fails or is canceled.
 *
 * The wrapper owns the lock of the original body. It releases that lock when
 * the source ends or fails, and as soon as it has asked the source to cancel
 * (after an abort or a cancel of the wrapper). It never waits for the
 * `cancel()` promise and ignores its rejection: a source whose cancellation
 * never settles must neither delay the abort or a cancel of the wrapper nor
 * keep the original body locked.
 */
function abortableBody(
  body: ReadableStream<Uint8Array>,
  signal: AbortSignal,
): ReadableStream<Uint8Array> {
  const reader = body.getReader();
  let finished = false;
  let detach = (): void => {};
  const finish = (): boolean => {
    if (finished) {
      return false;
    }
    finished = true;
    detach();
    return true;
  };
  // Releasing the lock rejects a read that is still pending, which the
  // `pull` below ignores after `finish()`. Some runtimes throw instead when a
  // read is pending, and the lock then stays until the read settles.
  const release = (): void => {
    try {
      reader.releaseLock();
    } catch {
      // The reader is released by the end of the pending read.
    }
  };
  return new ReadableStream<Uint8Array>(
    {
      start(controller) {
        const onAbort = (): void => {
          if (finish()) {
            controller.error(signal.reason);
            void reader.cancel(signal.reason).catch(() => {});
            release();
          }
        };
        detach = () => signal.removeEventListener("abort", onAbort);
        signal.addEventListener("abort", onAbort);
        if (signal.aborted) {
          onAbort();
        }
      },
      async pull(controller) {
        try {
          const { done, value } = await reader.read();
          if (finished) {
            return;
          }
          if (done) {
            finish();
            controller.close();
            release();
          } else {
            controller.enqueue(value);
          }
        } catch (error) {
          if (finish()) {
            controller.error(error);
            release();
          }
        }
      },
      cancel(reason) {
        finish();
        // Not returned: the caller's `cancel()` would wait for the source.
        void reader.cancel(reason).catch(() => {});
        release();
      },
    },
    { highWaterMark: 0 },
  );
}

export function guardedFetch(
  options: ConnectionOptions,
): typeof globalThis.fetch {
  return async (input, init) => {
    const url =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.href
          : input.url;
    const { origin, pathname } = new URL(url);
    if (origin !== options.origin) {
      throw new TypeError("request to an origin other than the API origin");
    }
    const headers = new Headers(init?.headers);
    const activityId = headers.get(ACTIVITY_HEADER);
    headers.delete(ACTIVITY_HEADER);
    // Bound relay waits and the create call here so their existing deadline
    // and retry handlers can run even when a custom fetch ignores the signal.
    // A create attempt is abandoned by a caller abort or by the end of its
    // retry window, and its response body must not stay open after that.
    const boundedCall =
      pathname.startsWith(`/${RelayService.typeName}/`) ||
      pathname ===
        `/${DataPathService.typeName}/${DataPathService.method.authorizeRelay.name}` ||
      pathname ===
        `/${SandboxService.typeName}/${SandboxService.method.createSandbox.name}`;
    const signal = boundedCall ? init?.signal : undefined;
    signal?.throwIfAborted();
    const pending = options.fetch(url, { ...init, headers });
    const response = await (signal
      ? raceAbort(pending, signal, async (lateResponse) => {
          await lateResponse.body?.cancel(signal.reason);
        })
      : pending);
    if (response.body === null || (activityId === null && !signal)) {
      return response;
    }
    // A custom fetch can return headers and a body that ignores the request
    // signal. Keep the body read bounded by the same signal.
    let body: ReadableStream<Uint8Array> = signal
      ? abortableBody(response.body, signal)
      : response.body;
    if (activityId !== null) {
      const registry = options.activity;
      body = body.pipeThrough(
        new TransformStream<Uint8Array, Uint8Array>({
          transform(chunk, controller) {
            // An empty chunk carries no response byte, so it must not move
            // the idle deadline.
            if (chunk.byteLength > 0) {
              registry.notify(activityId);
            }
            controller.enqueue(chunk);
          },
        }),
      );
    }
    const counted = body;
    return new Response(counted, {
      status: response.status,
      statusText: response.statusText,
      headers: response.headers,
    });
  };
}
