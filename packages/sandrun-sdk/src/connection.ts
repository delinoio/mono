// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { redactError, SandRunConfigError } from "./errors.ts";

/** Production origin of the SandRun control plane. */
export const DEFAULT_API_ORIGIN = "https://sandrun.api.delino.io";

/**
 * The Logto API resource indicator of the control plane. A Logto access
 * token for the SDK must name it as its audience.
 */
export const API_RESOURCE = "https://sandrun.api.delino.io";

/**
 * The credential of a client: a Logto access token for the API resource
 * `https://sandrun.api.delino.io`, or a personal API key (`sandrun_...`). A
 * function is called before every call, so it can return a fresh access
 * token; the SDK stores no token.
 */
export type TokenSource = string | (() => string | Promise<string>);

/**
 * Validates an API origin and returns it in canonical form. Write an http or
 * https origin as scheme://host[:port][/], without credentials, an empty port, path,
 * query, fragment or backslash.
 */
export function resolveApiOrigin(value: string | undefined): string {
  const raw = value === undefined || value === "" ? DEFAULT_API_ORIGIN : value;
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new SandRunConfigError("origin is not a valid URL");
  }
  const writtenOrigin = raw.trim();
  // The URL parser removes empty userinfo. Check for its delimiter in the authority.
  if (
    url.username !== "" ||
    url.password !== "" ||
    /^https?:\/\/[^/?#\\]*@/i.test(writtenOrigin)
  ) {
    throw new SandRunConfigError("origin must not contain credentials");
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new SandRunConfigError("origin must use http or https");
  }
  // Check the written form because the URL parser can normalize a path to "/".
  const writtenAuthority = /^https?:\/\/([^/?#\\]+)\/?$/i.exec(
    writtenOrigin,
  )?.[1];
  if (
    url.pathname !== "/" ||
    url.search !== "" ||
    url.hash !== "" ||
    raw.includes("?") ||
    raw.includes("#") ||
    writtenAuthority === undefined
  ) {
    throw new SandRunConfigError(
      "origin must not have a path, query or fragment",
    );
  }
  // The URL parser strips these characters before validating the host and port.
  if (/[\t\n\r]/.test(writtenAuthority)) {
    throw new SandRunConfigError(
      "origin contains a tab, line feed or carriage return in the authority",
    );
  }
  // The URL parser drops an empty port, so check the written authority. This
  // covers a host (`x:`) and a bracketed IPv6 address (`[::1]:`).
  if (writtenAuthority.endsWith(":")) {
    throw new SandRunConfigError("origin must not have an empty port");
  }
  return url.origin;
}

export interface ConnectionOptions {
  origin: string;
  token: TokenSource;
  fetch: typeof globalThis.fetch;
}

/**
 * Creates the Connect transport of a client: binary Connect protocol to the
 * configured origin. It sends the token only to that origin and redacts the
 * token from errors.
 */
export function createApiTransport(options: ConnectionOptions): Transport {
  if (typeof options.token === "string" && options.token.trim() === "") {
    throw new SandRunConfigError("token must not be empty");
  }
  const transport = createConnectTransport({
    baseUrl: options.origin,
    useBinaryFormat: true,
    fetch: guardedFetch(options.origin, options.fetch),
    interceptors: [credentialInterceptor(options)],
  });
  return {
    unary: transport.unary,
    stream(...args) {
      // Connect calls `stream` when the raw client method is called, but it
      // awaits the result only inside the response generator. If the caller
      // returns that generator before the first read, the generator never runs
      // and nothing would release an already opened call. Open the call on the
      // first `then`, which the generator body issues on the first read, so a
      // stream that is never read opens no call. A failure to open, such as a
      // token source failure, then rejects that first read with the original
      // error, and no early rejection can go unobserved.
      return new LazyStreamOpening(() => transport.stream(...args));
    },
  };
}

interface Settle<T> {
  resolve: (value: T | PromiseLike<T>) => void;
  reject: (reason: unknown) => void;
}

/**
 * A promise that starts its work on the first `then` (which `await`, `catch`
 * and `finally` also reach) and shares the result with later calls.
 */
class LazyStreamOpening<T> extends Promise<T> {
  // Derived promises of `then` are plain promises. They must not run the
  // constructor again with an executor that expects to be the opening.
  static override get [Symbol.species](): PromiseConstructor {
    return Promise;
  }

  readonly #start: () => Promise<T>;
  #started = false;
  readonly #settle: Settle<T>;

  constructor(start: () => Promise<T>) {
    let settle!: Settle<T>;
    super((resolve, reject) => {
      settle = { resolve, reject };
    });
    this.#settle = settle;
    this.#start = start;
  }

  override then<TResult1 = T, TResult2 = never>(
    onfulfilled?: ((value: T) => TResult1 | PromiseLike<TResult1>) | null,
    onrejected?: ((reason: unknown) => TResult2 | PromiseLike<TResult2>) | null,
  ): Promise<TResult1 | TResult2> {
    if (!this.#started) {
      this.#started = true;
      try {
        this.#settle.resolve(this.#start());
      } catch (error) {
        this.#settle.reject(error);
      }
    }
    return super.then(onfulfilled, onrejected);
  }
}

async function currentToken(
  token: TokenSource,
  signal: AbortSignal,
): Promise<string> {
  if (typeof token === "string") {
    return token;
  }
  const value = await waitForToken(
    new Promise<string>((resolve) => resolve(token())),
    signal,
  );
  if (typeof value !== "string" || value.trim() === "") {
    throw new SandRunConfigError("the token source returned no token");
  }
  return value;
}

/**
 * Waits for the token and reports provider failures as configuration errors.
 * If the signal aborts first, it rejects with the signal's reason and ignores
 * the provider's result.
 */
function waitForToken(
  promise: Promise<string>,
  signal: AbortSignal,
): Promise<string> {
  if (signal.aborted) {
    // A token source can abort synchronously before returning or throwing.
    // Observe its rejection even though the call has already been canceled.
    void promise.catch(() => {});
    return Promise.reject(signal.reason);
  }
  return new Promise<string>((resolve, reject) => {
    const onAbort = () => reject(signal.reason);
    signal.addEventListener("abort", onAbort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener("abort", onAbort);
        resolve(value);
      },
      (cause: unknown) => {
        signal.removeEventListener("abort", onAbort);
        reject(new SandRunConfigError("the token source failed", { cause }));
      },
    );
  });
}

function credentialInterceptor(options: ConnectionOptions): Interceptor {
  return (next) => async (req) => {
    if (new URL(req.url).origin !== options.origin) {
      throw new ConnectError(
        "refusing to send the token to another origin",
        Code.PermissionDenied,
      );
    }
    req.signal.throwIfAborted();
    const secret = await currentToken(options.token, req.signal);
    const token = secret.trim();
    try {
      req.header.set("Authorization", `Bearer ${token}`);
    } catch {
      // The TypeError of Headers.set contains the whole header value, so it
      // is not kept as the cause.
      throw new SandRunConfigError("the token is not a valid header value");
    }
    const secrets = [secret, token];
    let res;
    try {
      req.signal.throwIfAborted();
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
  };
}

/**
 * A fetch that refuses every URL outside the API origin, as a second guard
 * behind the credential interceptor.
 */
export function guardedFetch(
  origin: string,
  fetch: typeof globalThis.fetch,
): typeof globalThis.fetch {
  return async (input, init) => {
    const url =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.href
          : input.url;
    if (new URL(url).origin !== origin) {
      throw new TypeError("request to an origin other than the API origin");
    }
    const signal = init?.signal;
    if (signal === undefined || signal === null) {
      return fetch(input, init);
    }
    signal.throwIfAborted();
    // A custom fetch can ignore the signal while it awaits response headers.
    // Race the opening against the abort so the caller settles at once with
    // the abort reason, then observe the late settlement: swallow a late
    // rejection and cancel the body of a late response.
    // Remove this race only if every supported custom fetch honors its signal.
    // Recheck the signal in the queued callback: an abort between the entry
    // check and this microtask must not start a request that nobody awaits.
    const opening = Promise.resolve().then(() => {
      signal.throwIfAborted();
      return fetch(input, init);
    });
    let onAbort!: () => void;
    const aborted = new Promise<never>((_resolve, reject) => {
      onAbort = () => reject(signal.reason);
      signal.addEventListener("abort", onAbort, { once: true });
    });
    try {
      return abortableResponse(await Promise.race([opening, aborted]), signal);
    } catch (error) {
      if (signal.aborted) {
        opening.then(
          (response) => {
            void response.body?.cancel().catch(() => {});
          },
          () => {},
        );
      }
      throw error;
    } finally {
      signal.removeEventListener("abort", onAbort);
      aborted.catch(() => {});
    }
  };
}

/**
 * Returns the response with a body that follows the abort signal for its
 * whole life. A custom fetch can ignore the signal while the caller reads the
 * body, so a pending read would stay pending and the source stream would stay
 * open and locked. On abort the returned body errors with the signal's reason
 * and the source reader cancels the source and releases its lock without
 * waiting for the source cleanup.
 * Remove this wrapper only if every supported custom fetch honors its signal
 * during body reads.
 */
function abortableResponse(response: Response, signal: AbortSignal): Response {
  const source = response.body;
  if (source === null) {
    return response;
  }
  const reader = source.getReader();
  let onAbort = () => {};
  const detach = () => signal.removeEventListener("abort", onAbort);
  const release = () => {
    try {
      reader.releaseLock();
    } catch {
      // The reader is already released.
    }
  };
  // Release the lock without waiting for the source cleanup, which can stay
  // pending forever. cancel() closes the source and settles pending reads
  // synchronously, so the release is safe.
  const cancelSource = (reason: unknown) => {
    const canceled = reader.cancel(reason).catch(() => {});
    release();
    return canceled;
  };
  // Do not prefetch (highWaterMark 0): the source is read only when the
  // caller reads, as with the original body.
  const body = new ReadableStream<Uint8Array>(
    {
      start(controller) {
        onAbort = () => {
          controller.error(signal.reason);
          void cancelSource(signal.reason);
        };
        if (signal.aborted) {
          onAbort();
          return;
        }
        signal.addEventListener("abort", onAbort, { once: true });
      },
      async pull(controller) {
        let result: ReadableStreamReadResult<Uint8Array>;
        try {
          result = await reader.read();
        } catch (error) {
          detach();
          // A no-op when the abort already errored the stream.
          controller.error(error);
          release();
          return;
        }
        if (signal.aborted) {
          // The abort handler errored the stream and canceled the source.
          return;
        }
        if (result.done) {
          detach();
          controller.close();
          release();
          return;
        }
        controller.enqueue(result.value);
      },
      cancel(reason) {
        detach();
        return cancelSource(reason);
      },
    },
    { highWaterMark: 0 },
  );
  return new Response(body, {
    status: response.status,
    statusText: response.statusText,
    headers: response.headers,
  });
}
