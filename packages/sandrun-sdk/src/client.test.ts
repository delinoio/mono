// SPDX-License-Identifier: Apache-2.0
import { setImmediate as nextMacrotask } from "node:timers/promises";
import { runInNewContext } from "node:vm";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rstest, test } from "@rstest/core";
import {
  DeviceState,
  RequestState,
  Role,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { SandRunClient } from "./client.ts";
import {
  DEFAULT_API_ORIGIN,
  guardedFetch,
  resolveApiOrigin,
} from "./connection.ts";
import {
  connectCodeOf,
  isRetryableStreamError,
  redactError,
  SandRunConfigError,
  SandRunError,
} from "./errors.ts";
import { FAKE_ORIGIN, fakeServer } from "./testing/fake-server.ts";

const ORG = "0193a000-0000-7000-8000-000000000001";
const BLANK_TOKENS = [
  ["empty string", ""],
  ["ASCII whitespace", " \t\r\n"],
  ["Unicode whitespace", "\u00a0\u2003"],
] as const;

describe("client configuration", () => {
  test("uses the production origin by default", () => {
    expect(resolveApiOrigin(undefined)).toBe(DEFAULT_API_ORIGIN);
    expect(new SandRunClient({ token: "test-token" }).origin).toBe(
      "https://sandrun.api.delino.io",
    );
  });

  test("accepts a loopback origin and rejects a path, query or credentials", () => {
    expect(resolveApiOrigin("http://127.0.0.1:18400/")).toBe(
      "http://127.0.0.1:18400",
    );
    for (const bad of [
      "https://a.test/api",
      "https://a.test?x=1",
      "https://u:p@a.test",
      "ftp://a.test",
      "not a url",
    ]) {
      expect(() => resolveApiOrigin(bad)).toThrow(SandRunConfigError);
    }
  });

  test.each(["https://@api.example.test", "https://:@api.example.test/"])(
    "rejects a written origin with empty userinfo (%s)",
    (origin) => {
      const fetch = rstest.fn<typeof globalThis.fetch>();
      const resolveOrigin = () => resolveApiOrigin(origin);
      const createClient = () =>
        new SandRunClient({ origin, token: "test-token", fetch });
      const expectedMessage = /^origin must not contain credentials$/;
      expect(resolveOrigin).toThrow(SandRunConfigError);
      expect(resolveOrigin).toThrow(expectedMessage);
      expect(createClient).toThrow(SandRunConfigError);
      expect(createClient).toThrow(expectedMessage);
      expect(fetch).not.toHaveBeenCalled();
    },
  );

  test.each([
    "https://api.example.test:",
    "https://api.example.test:/",
    "http://127.0.0.1:",
    "https://[::1]:",
    "https://[::1]:/",
  ])("rejects a written origin with an empty port (%s)", (origin) => {
    const fetch = rstest.fn<typeof globalThis.fetch>();
    const resolveOrigin = () => resolveApiOrigin(origin);
    const createClient = () =>
      new SandRunClient({ origin, token: "test-token", fetch });
    const expectedMessage = /^origin must not have an empty port$/;
    expect(resolveOrigin).toThrow(SandRunConfigError);
    expect(resolveOrigin).toThrow(expectedMessage);
    expect(createClient).toThrow(SandRunConfigError);
    expect(createClient).toThrow(expectedMessage);
    expect(fetch).not.toHaveBeenCalled();
  });

  test.each([
    ["tab in the hostname", "https://ap\ti.test"],
    ["line feed in the hostname", "https://ap\ni.test"],
    ["carriage return in the hostname", "https://ap\ri.test"],
    ["tab in the port", "http://api.test:80\t80/"],
    ["line feed in an IPv6 address", "http://[::\n1]:8080/"],
  ])("rejects an origin with a %s", (_description, origin) => {
    const fetch = rstest.fn<typeof globalThis.fetch>();
    const resolveOrigin = () => resolveApiOrigin(origin);
    const createClient = () =>
      new SandRunClient({ origin, token: "test-token", fetch });
    const expectedMessage =
      /^origin contains a tab, line feed or carriage return in the authority$/;
    expect(resolveOrigin).toThrow(SandRunConfigError);
    expect(resolveOrigin).toThrow(expectedMessage);
    expect(createClient).toThrow(SandRunConfigError);
    expect(createClient).toThrow(expectedMessage);
    expect(fetch).not.toHaveBeenCalled();
  });

  test.each([
    "https://api.example.test\\tenant\\..",
    "https://api.example.test\\",
    "https://api.example.test/tenant/..",
    "https://api.example.test/tenant@name/..",
    "https:///api.example.test/tenant/..",
    "https:///api.example.test/tenant/../",
    "https:api.example.test/tenant/..",
    "https:/api.example.test/tenant/..",
    "https:////api.example.test/tenant/..",
    "https://api.example.test/./",
  ])("rejects an origin with a hidden path (%s)", (origin) => {
    const resolveOrigin = () => resolveApiOrigin(origin);
    const createClient = () =>
      new SandRunClient({ origin, token: "test-token" });
    const expectedMessage = /^origin must not have a path, query or fragment$/;
    expect(resolveOrigin).toThrow(SandRunConfigError);
    expect(resolveOrigin).toThrow(expectedMessage);
    expect(createClient).toThrow(SandRunConfigError);
    expect(createClient).toThrow(expectedMessage);
  });

  test.each([
    ["", DEFAULT_API_ORIGIN],
    ["https://sandrun.api.delino.io", DEFAULT_API_ORIGIN],
    ["HTTPS://API.EXAMPLE.TEST", "https://api.example.test"],
    ["https://api.example.test/", "https://api.example.test"],
    [" \t https://A.TEST/ \r\n", "https://a.test"],
    ["http://[::1]:8080/", "http://[::1]:8080"],
    ["https://[::1]", "https://[::1]"],
    ["https://[::1]/", "https://[::1]"],
    ["https://api.example.test:8443", "https://api.example.test:8443"],
    ["https://api.example.test:443/", "https://api.example.test"],
  ])("canonicalizes a valid explicit origin (%s)", (origin, expected) => {
    expect(resolveApiOrigin(origin)).toBe(expected);
    expect(new SandRunClient({ origin, token: "test-token" }).origin).toBe(
      expected,
    );
  });

  test.each(BLANK_TOKENS)("rejects a static token with %s", (_kind, token) => {
    const server = fakeServer(() => {});
    expect(
      () =>
        new SandRunClient({ origin: FAKE_ORIGIN, fetch: server.fetch, token }),
    ).toThrow(SandRunConfigError);
    expect(server.calls).toEqual([]);
  });
});

describe("credentials", () => {
  test("asks the token source before every call and sends a bearer token", async () => {
    const server = fakeServer((router) => {
      router.service(OrganizationService, {
        getOrganization: (req) => ({
          organization: {
            organizationId: req.organizationId,
            name: "Acme",
            callerRole: Role.OWNER,
          },
        }),
      });
    });
    let n = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: async () => `token-${++n}`,
    });
    const res = await client.organizations.getOrganization({
      organizationId: ORG,
    });
    await client.organizations.getOrganization({ organizationId: ORG });
    expect(res.organization?.name).toBe("Acme");
    expect(res.organization?.callerRole).toBe(Role.OWNER);
    const headers = server.calls.map((c) => c.headers.get("authorization"));
    expect(headers).toEqual(["Bearer token-1", "Bearer token-2"]);
    expect(server.calls.every((c) => c.url.startsWith(`${FAKE_ORIGIN}/`))).toBe(
      true,
    );
  });

  describe("cancellation leaves no unhandled token provider rejection", () => {
    // A canceled call ignores the token provider's late result, so a provider
    // failure after the abort must not surface as an unhandled rejection. The
    // body runs with an unhandledRejection listener; Node reports an unhandled
    // rejection after a macrotask turn, so wait for two before the listener is
    // removed.
    async function expectNoUnhandled(body: () => Promise<void>) {
      const unhandled: unknown[] = [];
      const onUnhandled = (e: unknown) => unhandled.push(e);
      process.on("unhandledRejection", onUnhandled);
      try {
        await body();
        await nextMacrotask();
        await nextMacrotask();
      } finally {
        process.off("unhandledRejection", onUnhandled);
      }
      expect(unhandled).toEqual([]);
    }

    test("keeps the Connect code of a transport error whose cause cannot be read", async () => {
      const failure = new ConnectError("denied", Code.PermissionDenied);
      Object.defineProperty(failure, "cause", {
        get() {
          throw new Error("cause getter failure");
        },
      });
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: async () => {
          throw failure;
        },
        token: "unreadable-cause-token",
      });

      const error = await client.organizations
        .getOrganization({ organizationId: ORG })
        .then(
          () => undefined,
          (e: unknown) => e,
        );

      expect(error).toBeInstanceOf(ConnectError);
      expect((error as ConnectError).code).toBe(Code.PermissionDenied);
    });

    function startCall(
      controller: AbortController,
      token: () => string | Promise<string>,
    ) {
      const calls: {
        aborted: boolean | undefined;
        authorization: string | null;
      }[] = [];
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: async (_input, init) => {
          calls.push({
            aborted: init?.signal?.aborted,
            authorization: new Headers(init?.headers).get("Authorization"),
          });
          init?.signal?.throwIfAborted();
          return new Response(null, {
            headers: { "Content-Type": "application/proto" },
          });
        },
        token,
      });
      const result = client.organizations.getOrganization(
        { organizationId: ORG },
        { signal: controller.signal },
      );
      return { result, calls };
    }

    function startDeferredCall(controller: AbortController) {
      const token = Promise.withResolvers<string>();
      const providerStarted = Promise.withResolvers<void>();
      const call = startCall(controller, () => {
        providerStarted.resolve();
        return token.promise;
      });
      return {
        ...call,
        providerStarted: providerStarted.promise,
        resolveToken: token.resolve,
        rejectToken: token.reject,
      };
    }

    for (const mode of ["throw", "reject"] as const) {
      test(`token provider aborts synchronously and then fails (${mode})`, async () => {
        await expectNoUnhandled(async () => {
          const controller = new AbortController();
          const { result, calls } = startCall(controller, () => {
            controller.abort();
            const error = new Error("provider failed after synchronous abort");
            if (mode === "throw") {
              throw error;
            }
            return Promise.reject(error);
          });
          await expect(result).rejects.toMatchObject({
            name: "ConnectError",
            code: Code.Canceled,
          });
          await nextMacrotask();
          expect(calls).toEqual([]);
        });
      });
    }

    for (const mode of ["resolve", "reject"] as const) {
      test(`pending token provider settles after abort (${mode})`, async () => {
        await expectNoUnhandled(async () => {
          const controller = new AbortController();
          const { result, calls, providerStarted, resolveToken, rejectToken } =
            startDeferredCall(controller);
          await providerStarted;
          const canceled = expect(result).rejects.toMatchObject({
            name: "ConnectError",
            code: Code.Canceled,
          });
          controller.abort();
          await canceled;

          if (mode === "resolve") {
            resolveToken("late-token");
          } else {
            rejectToken(new Error("provider failed after pending abort"));
          }
          await nextMacrotask();
          expect(calls).toEqual([]);
        });
      });
    }

    test("aborting after token resolution skips fetch", async () => {
      await expectNoUnhandled(async () => {
        const controller = new AbortController();
        const { result, calls, providerStarted, resolveToken } =
          startDeferredCall(controller);
        await providerStarted;
        resolveToken("fixture-token");
        // Abort after the token wait accepts the result, before the
        // interceptor resumes.
        queueMicrotask(() => queueMicrotask(() => controller.abort()));

        await expect(result).rejects.toMatchObject({
          name: "ConnectError",
          code: Code.Canceled,
        });
        expect(calls).toEqual([]);
      });
    });

    test("a resolved token reaches fetch when the call is active", async () => {
      await expectNoUnhandled(async () => {
        const controller = new AbortController();
        const { result, calls, providerStarted, resolveToken } =
          startDeferredCall(controller);
        await providerStarted;
        resolveToken("fixture-token");

        await result;
        expect(calls).toEqual([
          { aborted: false, authorization: "Bearer fixture-token" },
        ]);
      });
    });
  });

  test("an already aborted call skips the token source and fetch", async () => {
    const controller = new AbortController();
    controller.abort();
    const server = fakeServer(() => {});
    let providerCalls = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: () => {
        providerCalls++;
        return "test-token";
      },
    });
    await expect(
      client.organizations.getOrganization(
        { organizationId: ORG },
        { signal: controller.signal },
      ),
    ).rejects.toMatchObject({ code: Code.Canceled });
    expect(providerCalls).toBe(0);
    expect(server.calls).toEqual([]);
  });

  test("a token source rejection reaches a live caller before any request", async () => {
    const server = fakeServer(() => {});
    const providerError = new Error("token source failed");
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: () => Promise.reject(providerError),
    });
    const error = (await client.organizations
      .getOrganization({ organizationId: ORG })
      .catch((error: unknown) => error)) as ConnectError;
    expect(error.cause).toBeInstanceOf(SandRunConfigError);
    expect((error.cause as SandRunConfigError).cause).toBe(providerError);
    expect(server.calls).toEqual([]);
  });

  test.each(BLANK_TOKENS)(
    "rejects a provider token with %s before any request",
    async (_kind, token) => {
      const server = fakeServer(() => {});
      let providerCalls = 0;
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: server.fetch,
        token: async () => {
          providerCalls++;
          return token;
        },
      });
      expect(providerCalls).toBe(0);
      const error = await client.organizations
        .getOrganization({ organizationId: ORG })
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect((error as ConnectError).cause).toBeInstanceOf(SandRunConfigError);
      expect(providerCalls).toBe(1);
      expect(server.calls).toEqual([]);
    },
  );

  test("a token that is not a valid header value fails without the token in the error", async () => {
    const server = fakeServer(() => {});
    for (const token of [
      "secret-access\rtoken",
      "secret-access\ntoken",
      "secret-access\0token",
      () => "secret-access\u20actoken",
    ]) {
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        fetch: server.fetch,
        token,
      });
      const error = (await client.organizations
        .getOrganization({ organizationId: ORG })
        .catch((e: unknown) => e)) as ConnectError;
      expect(error).toBeInstanceOf(ConnectError);
      const cause = error.cause as Error;
      expect(cause).toBeInstanceOf(SandRunConfigError);
      expect(cause.cause).toBeUndefined();
      for (const text of [
        error.message,
        String(error.stack),
        cause.message,
        String(cause.stack),
      ]) {
        expect(text).not.toContain("secret-access");
      }
    }
    expect(server.calls).toEqual([]);
  });

  test("the guarded fetch refuses every other origin", async () => {
    const seen: string[] = [];
    const fetch = guardedFetch(FAKE_ORIGIN, async (input) => {
      seen.push(String(input));
      return new Response(null);
    });
    await expect(fetch("https://evil.test/x")).rejects.toThrow(TypeError);
    await expect(fetch("https://sandrun.test.evil.test/x")).rejects.toThrow(
      TypeError,
    );
    await fetch(`${FAKE_ORIGIN}/x`);
    expect(seen).toEqual([`${FAKE_ORIGIN}/x`]);
  });

  test("the guarded fetch settles on abort while the custom fetch holds the headers", async () => {
    const held = Promise.withResolvers<Response>();
    let requests = 0;
    const fetch = guardedFetch(FAKE_ORIGIN, () => {
      requests++;
      return held.promise;
    });
    const abort = new AbortController();
    const reason = new Error("caller canceled");
    const pending = fetch(`${FAKE_ORIGIN}/x`, { signal: abort.signal });
    await nextMacrotask();
    abort.abort(reason);
    await expect(pending).rejects.toBe(reason);
    // The late response is cleaned up: its body is canceled.
    let canceled = false;
    held.resolve(
      new Response(
        new ReadableStream({
          cancel() {
            canceled = true;
          },
        }),
      ),
    );
    await nextMacrotask();
    expect(canceled).toBe(true);
    expect(requests).toBe(1);
  });

  test("the guarded fetch observes a late rejection after an abort", async () => {
    const held = Promise.withResolvers<Response>();
    const unhandled: unknown[] = [];
    const record = (error: unknown) => unhandled.push(error);
    process.on("unhandledRejection", record);
    try {
      const fetch = guardedFetch(FAKE_ORIGIN, () => held.promise);
      const abort = new AbortController();
      const pending = fetch(`${FAKE_ORIGIN}/x`, { signal: abort.signal });
      await nextMacrotask();
      abort.abort();
      await expect(pending).rejects.toBeInstanceOf(DOMException);
      held.reject(new TypeError("late network failure"));
      await nextMacrotask();
      await nextMacrotask();
      expect(unhandled).toEqual([]);
    } finally {
      process.off("unhandledRejection", record);
    }
  });

  test("the guarded fetch never calls the custom fetch when an abort wins before the queued call", async () => {
    const unhandled: unknown[] = [];
    const record = (error: unknown) => unhandled.push(error);
    process.on("unhandledRejection", record);
    try {
      let requests = 0;
      const fetch = guardedFetch(FAKE_ORIGIN, async () => {
        requests++;
        return new Response(null);
      });
      const abort = new AbortController();
      const reason = new Error("aborted in the microtask gap");
      // Queued before the call, so it runs after the entry check passes and
      // before the guarded fetch calls the custom fetch.
      queueMicrotask(() => abort.abort(reason));
      await expect(
        fetch(`${FAKE_ORIGIN}/x`, { signal: abort.signal }),
      ).rejects.toBe(reason);
      await nextMacrotask();
      await nextMacrotask();
      expect(requests).toBe(0);
      expect(unhandled).toEqual([]);
    } finally {
      process.off("unhandledRejection", record);
    }
  });

  test("a call canceled in the microtask gap sends no request through the client", async () => {
    const server = fakeServer(() => {});
    const controller = new AbortController();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: () => {
        queueMicrotask(() => controller.abort());
        return "test-token";
      },
    });
    await expect(
      client.organizations.getOrganization(
        { organizationId: ORG },
        { signal: controller.signal },
      ),
    ).rejects.toMatchObject({ code: Code.Canceled });
    await nextMacrotask();
    expect(server.calls).toEqual([]);
  });

  test("the guarded fetch rejects at once with the reason of an aborted signal", async () => {
    let requests = 0;
    const fetch = guardedFetch(FAKE_ORIGIN, async () => {
      requests++;
      return new Response(null);
    });
    const reason = new Error("already aborted");
    await expect(
      fetch(`${FAKE_ORIGIN}/x`, { signal: AbortSignal.abort(reason) }),
    ).rejects.toBe(reason);
    expect(requests).toBe(0);
  });
});

/**
 * A response body that never produces data, like a connection that stalls
 * after the headers. It counts source cancels and exposes the source stream
 * so a test can check that the SDK released its reader. The source cancel
 * returns `cleanup`.
 */
function stalledBody(cleanup?: Promise<void>) {
  const reading = Promise.withResolvers<void>();
  const state = {
    cancels: 0,
    cancelReason: undefined as unknown,
    reading: reading.promise,
  };
  const source = new ReadableStream<Uint8Array>(
    {
      pull() {
        reading.resolve();
        return new Promise<void>(() => {});
      },
      cancel(reason) {
        state.cancels++;
        state.cancelReason = reason;
        return cleanup;
      },
    },
    { highWaterMark: 0 },
  );
  return { source, state };
}

describe("response body abort", () => {
  test("aborting a pending unary body read settles the call and cancels the source", async () => {
    const { source, state } = stalledBody();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "test-token",
      // Like a custom fetch that ignores the signal during body reads.
      fetch: async () =>
        new Response(source, {
          headers: { "content-type": "application/proto" },
        }),
    });
    const controller = new AbortController();
    const pending = client.organizations.getOrganization(
      { organizationId: ORG },
      { signal: controller.signal },
    );
    const settled = pending.catch((e: unknown) => e);
    await state.reading;
    controller.abort();
    const error = await settled;
    expect(error).toBeInstanceOf(ConnectError);
    expect(ConnectError.from(error).code).toBe(Code.Canceled);
    await nextMacrotask();
    expect(state.cancels).toBe(1);
    expect(state.cancelReason).toBe(controller.signal.reason);
    expect(source.locked).toBe(false);
  });

  test.each(["resolves", "rejects"] as const)(
    "the guarded fetch releases the source while its cleanup that later %s is pending",
    async (outcome) => {
      const cleanup = Promise.withResolvers<void>();
      const { source, state } = stalledBody(cleanup.promise);
      const fetch = guardedFetch(FAKE_ORIGIN, async () => new Response(source));
      const controller = new AbortController();
      const response = await fetch(`${FAKE_ORIGIN}/x`, {
        signal: controller.signal,
      });
      const settled = response.arrayBuffer().catch((e: unknown) => e);
      await state.reading;
      const reason = new Error("caller canceled");
      controller.abort(reason);
      expect(await settled).toBe(reason);
      await nextMacrotask();
      // The cleanup is still pending here.
      expect(state.cancels).toBe(1);
      expect(state.cancelReason).toBe(reason);
      expect(source.locked).toBe(false);

      // The test runner fails the run on an unhandled rejection.
      if (outcome === "resolves") {
        cleanup.resolve();
      } else {
        cleanup.reject(new Error("cleanup failed"));
      }
      await nextMacrotask();
      expect(state.cancels).toBe(1);
    },
  );

  test("aborting a queue watch with a pending body read ends iteration and cancels the source", async () => {
    const { source, state } = stalledBody();
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "test-token",
      fetch: async () =>
        new Response(source, {
          headers: { "content-type": "application/connect+proto" },
        }),
    });
    const controller = new AbortController();
    const stream = client.watchQueue({
      organizationId: ORG,
      signal: controller.signal,
    });
    const next = stream.next();
    await state.reading;
    controller.abort();
    expect(await next).toEqual({ done: true, value: undefined });
    await nextMacrotask();
    expect(state.cancels).toBe(1);
    expect(source.locked).toBe(false);
  });

  test("returning from a queue watch with a pending body read cancels the source once and does not reconnect", async () => {
    const { source, state } = stalledBody();
    let requests = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "test-token",
      fetch: async () => {
        requests++;
        return new Response(source, {
          headers: { "content-type": "application/connect+proto" },
        });
      },
    });
    const stream = client.watchQueue({ organizationId: ORG });
    const next = stream.next();
    await state.reading;
    expect(await stream.return()).toEqual({ done: true, value: undefined });
    // The pending read settles as done and delivers no late event.
    expect(await next).toEqual({ done: true, value: undefined });
    await nextMacrotask();
    await nextMacrotask();
    expect(state.cancels).toBe(1);
    expect(source.locked).toBe(false);
    // Closing skips the reconnect, gap and retry work.
    expect(requests).toBe(1);
  });

  test("a call after an aborted call still succeeds", async () => {
    const server = fakeServer((router) => {
      router.service(OrganizationService, {
        getOrganization: (req) => ({
          organization: { organizationId: req.organizationId },
        }),
      });
    });
    const { source, state } = stalledBody();
    let calls = 0;
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "test-token",
      fetch: async (input, init) =>
        calls++ === 0
          ? new Response(source, {
              headers: { "content-type": "application/proto" },
            })
          : server.fetch(input, init),
    });
    const controller = new AbortController();
    const first = client.organizations
      .getOrganization({ organizationId: ORG }, { signal: controller.signal })
      .catch((e: unknown) => e);
    await state.reading;
    controller.abort();
    expect(await first).toBeInstanceOf(ConnectError);
    const res = await client.organizations.getOrganization({
      organizationId: ORG,
    });
    expect(res.organization?.organizationId).toBe(ORG);
    expect(state.cancels).toBe(1);
  });

  test("the guarded fetch passes the body through when the signal stays active", async () => {
    const fetch = guardedFetch(
      FAKE_ORIGIN,
      async () =>
        new Response("hello", {
          status: 201,
          statusText: "Created",
          headers: { "x-test": "kept" },
        }),
    );
    const controller = new AbortController();
    const response = await fetch(`${FAKE_ORIGIN}/x`, {
      signal: controller.signal,
    });
    expect(response.status).toBe(201);
    expect(response.statusText).toBe("Created");
    expect(response.headers.get("x-test")).toBe("kept");
    expect(await response.text()).toBe("hello");
    // Aborting after the body ends has no effect on the finished read.
    controller.abort();
  });

  test("the guarded fetch cancels the source when the caller cancels the body", async () => {
    const { source, state } = stalledBody();
    const fetch = guardedFetch(FAKE_ORIGIN, async () => new Response(source));
    const response = await fetch(`${FAKE_ORIGIN}/x`, {
      signal: new AbortController().signal,
    });
    const reason = new Error("caller done");
    await response.body!.cancel(reason);
    expect(state.cancels).toBe(1);
    expect(state.cancelReason).toBe(reason);
    expect(source.locked).toBe(false);
  });

  test("the guarded fetch cancels the source of a response that arrives as the signal aborts", async () => {
    const { source, state } = stalledBody();
    const controller = new AbortController();
    const fetch = guardedFetch(FAKE_ORIGIN, async () => {
      controller.abort();
      return new Response(source);
    });
    // The abort wins the race against the opening, or the wrapped body is
    // already aborted: either way the source is canceled and unlocked.
    const result = await fetch(`${FAKE_ORIGIN}/x`, {
      signal: controller.signal,
    }).then(
      (response) => response.arrayBuffer().catch((e: unknown) => e),
      (e: unknown) => e,
    );
    expect(result).toBe(controller.signal.reason);
    await nextMacrotask();
    expect(state.cancels).toBe(1);
    expect(source.locked).toBe(false);
  });

  test("the guarded fetch leaves a response without a body unchanged", async () => {
    const response = new Response(null, { status: 204 });
    const fetch = guardedFetch(FAKE_ORIGIN, async () => response);
    expect(
      await fetch(`${FAKE_ORIGIN}/x`, { signal: new AbortController().signal }),
    ).toBe(response);
  });
});

describe("error mapping", () => {
  test("keeps the Connect code and message of a server error", async () => {
    const server = fakeServer((router) => {
      router.service(RunnerProfileService, {
        deleteRunnerProfile: () => {
          throw new ConnectError("profile not found", Code.NotFound);
        },
      });
      router.service(DevSessionService, {
        createDevSession: () => {
          throw new ConnectError(
            "too many dev sessions",
            Code.ResourceExhausted,
          );
        },
      });
    });
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "sandrun_personal_key",
    });
    const notFound = await client.runnerProfiles
      .deleteRunnerProfile({ organizationId: ORG, runnerProfileId: "x" })
      .catch((e: unknown) => e);
    expect(notFound).toBeInstanceOf(ConnectError);
    expect((notFound as ConnectError).code).toBe(Code.NotFound);
    expect((notFound as ConnectError).rawMessage).toBe("profile not found");
    const exhausted = await client.devSessions
      .createDevSession({ organizationId: ORG, runnerProfileId: "p" })
      .catch((e: unknown) => e);
    expect(connectCodeOf(exhausted)).toBe(Code.ResourceExhausted);
  });

  test("redacts an echoed normalized token and keeps the status", async () => {
    const server = fakeServer((router) => {
      router.service(OrganizationService, {
        getOrganization: (_req, ctx) => {
          const token = ctx.requestHeader.get("authorization")!.slice(7);
          throw new ConnectError(`bad token ${token}`, Code.Unauthenticated, {
            "x-sandrun-test": "rejected",
          });
        },
      });
    });
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: () => "secret-access-token\r\n",
    });
    const error = (await client.organizations
      .getOrganization({ organizationId: ORG })
      .catch((e: unknown) => e)) as ConnectError;
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.Unauthenticated);
    expect(error.metadata.get("x-sandrun-test")).toBe("rejected");
    expect(error.message).not.toContain("secret-access-token");
    expect(error.rawMessage).toBe("bad token [redacted]");
  });

  test.each([
    ["trailing space", "secret-access-token "],
    ["trailing LF", "secret-access-token\n"],
    ["trailing CRLF", "secret-access-token\r\n"],
    ["surrounding tabs", "\tsecret-access-token\t"],
    ["leading space", " secret-access-token"],
    ["mixed whitespace", " \tsecret-access-token\r\n"],
  ])(
    "normalizes a token with %s and redacts fetch errors",
    async (_edge, raw) => {
      for (const token of [raw, async () => raw]) {
        const headers: (string | null)[] = [];
        const client = new SandRunClient({
          origin: FAKE_ORIGIN,
          fetch: async (_input, init) => {
            const auth = new Headers(init?.headers).get("authorization");
            headers.push(auth);
            throw new TypeError(`fetch failed with ${auth}`, {
              cause: new Error(`original token: ${raw}`),
            });
          },
          token,
        });
        const error = (await client.organizations
          .getOrganization({ organizationId: ORG })
          .catch((e: unknown) => e)) as ConnectError;
        expect(headers).toEqual(["Bearer secret-access-token"]);
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(Code.Unknown);
        expect(error.rawMessage).toMatch(
          /^fetch failed with Bearer ?\[redacted\]$/,
        );
        expect(error.message).toBe(`[unknown] ${error.rawMessage}`);
        const cause = error.cause as Error;
        expect(cause).toBeInstanceOf(TypeError);
        expect(cause.message).toBe(error.rawMessage);
        expect(String(cause.stack)).not.toContain("secret-access-token");
        expect(cause.cause).toBeInstanceOf(Error);
        expect((cause.cause as Error).message).toBe(
          "original token: [redacted]",
        );
      }
    },
  );

  test.each([
    ["unary", "local"],
    ["stream", "local"],
    ["unary", "foreign"],
    ["stream", "foreign"],
  ])(
    "redacts aggregate transport diagnostics during a %s call from a %s realm",
    async (kind, realm) => {
      const token = "secret-aggregate-token";
      const original = ` \t${token}\r\n`;
      const constructors =
        realm === "local"
          ? { Error, AggregateError }
          : (runInNewContext("({ Error, AggregateError })") as {
              Error: ErrorConstructor;
              AggregateError: AggregateErrorConstructor;
            });
      const clean = new constructors.Error("clean diagnostic");
      const failure = new constructors.AggregateError(
        [
          new constructors.Error(`dial failed with Bearer ${token}`),
          `original: ${original}`,
          clean,
        ],
        `fetch failed with ${original}`,
        { cause: new constructors.Error(`fallback: ${token}`) },
      );
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        token: original,
        fetch: async () => {
          if (kind === "unary") {
            throw new TypeError("fetch failed", { cause: failure });
          }
          const body = new ReadableStream({
            pull(controller) {
              controller.error(failure);
            },
          });
          return new Response(body, {
            headers: { "content-type": "application/connect+proto" },
          });
        },
      });
      const call =
        kind === "unary"
          ? client.organizations.getOrganization({ organizationId: ORG })
          : client.work
              .watchQueue({ organizationId: ORG })
              [Symbol.asyncIterator]()
              .next();
      const error = (await call.catch(
        (caught: unknown) => caught,
      )) as ConnectError;
      expect(error).toBeInstanceOf(ConnectError);
      expect(connectCodeOf(error)).toBe(Code.Unknown);
      expect(isRetryableStreamError(error)).toBe(true);

      const cause = error.cause as Error;
      if (kind === "unary") {
        expect(cause).toBeInstanceOf(TypeError);
      }
      const aggregate = (
        kind === "unary" ? cause.cause : cause
      ) as AggregateError;
      expect(aggregate).toBeInstanceOf(constructors.AggregateError);
      expect(aggregate.message).toBe("fetch failed with [redacted]");
      expect(aggregate.stack).not.toContain(token);
      expect((aggregate.cause as Error).message).toBe("fallback: [redacted]");
      expect(aggregate.errors).toHaveLength(3);
      const [dial, echo, cleanEntry] = aggregate.errors;
      expect(dial).toBeInstanceOf(constructors.Error);
      expect(dial.message).toBe("dial failed with Bearer [redacted]");
      expect(dial.stack).not.toContain(token);
      expect(echo).toBe("original: [redacted]");
      expect(cleanEntry).toBe(clean);
    },
  );

  test("redacts a native exception in a ConnectError and retains its subclass", () => {
    class NetworkFailure extends DOMException {}
    const token = "secret-access-token";
    const native = new NetworkFailure("network failed", "NetworkError");
    Object.defineProperty(native, "cause", {
      value: new SandRunConfigError(`failure with ${token}`),
    });
    const original = new ConnectError(
      `denied ${token}`,
      Code.PermissionDenied,
      { "x-sandrun-test": "rejected" },
      undefined,
      native,
    );
    original.details = [{ type: "example.Failure", value: Uint8Array.of(1) }];

    const error = redactError(original, [token]) as ConnectError;
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.PermissionDenied);
    expect(error.rawMessage).toBe("denied [redacted]");
    expect(error.metadata.get("x-sandrun-test")).toBe("rejected");
    expect(error.details).toBe(original.details);
    const copy = error.cause as NetworkFailure & Error;
    expect(copy).toBeInstanceOf(DOMException);
    expect(copy).toBeInstanceOf(Error);
    expect(copy).toBeInstanceOf(NetworkFailure);
    expect(copy.name).toBe("NetworkError");
    expect(copy.code).toBe(19);
    expect(copy.message).toBe("network failed");
    expect(String(copy)).toBe("NetworkError: network failed");
    expect(copy.stack).toContain("NetworkError: network failed");
    const cause = copy.cause as SandRunConfigError;
    expect(cause).toBeInstanceOf(SandRunConfigError);
    expect(cause).toBeInstanceOf(SandRunError);
    expect(cause.message).toBe("failure with [redacted]");
    expect(cause.stack).not.toContain(token);
    expect(Object.getOwnPropertyDescriptor(copy, "cause")).toEqual({
      value: cause,
      writable: true,
      enumerable: false,
      configurable: true,
    });
    const clean = new DOMException("clean", "AbortError");
    expect(redactError(clean, [token])).toBe(clean);
  });

  test("redacts custom errors with read-only names on their prototypes", () => {
    class GetterNameError extends Error {
      #name = "GetterNameError";

      override get name() {
        return this.#name;
      }
    }

    class ReadOnlyNameError extends Error {}
    Object.defineProperty(ReadOnlyNameError.prototype, "name", {
      value: "ReadOnlyNameError",
      writable: false,
    });

    const token = "secret-access-token";
    for (const ErrorType of [GetterNameError, ReadOnlyNameError]) {
      const original = new ErrorType(`request failed with ${token}`, {
        cause: `nested ${token}`,
      });
      const copy = redactError(original, [token]) as Error;
      expect(copy).toBeInstanceOf(ErrorType);
      expect(copy.name).toBe(original.name);
      expect(copy.message).toBe("request failed with [redacted]");
      expect(copy.cause).toBe("nested [redacted]");
      expect(copy.stack).not.toContain(token);
      expect(Object.getOwnPropertyDescriptor(copy, "name")).toEqual({
        value: original.name,
        writable: true,
        enumerable: false,
        configurable: true,
      });
    }
  });

  test.each([
    ["AbortError", 20, Code.Canceled],
    ["TimeoutError", 23, Code.Canceled],
    ["NetworkError", 19, Code.Unknown],
  ])(
    "preserves the Connect code for a redacted %s",
    async (name, code, connectCode) => {
      const token = "secret-access-token";
      const original = new DOMException(`fetch failed with ${token}`, name);
      const client = new SandRunClient({
        origin: FAKE_ORIGIN,
        token,
        fetch: async () => {
          throw original;
        },
      });

      const error = (await client.organizations
        .getOrganization({ organizationId: ORG })
        .catch((failure: unknown) => failure)) as ConnectError;
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(connectCode);
      expect(error.rawMessage).toBe("fetch failed with [redacted]");
      if (connectCode === Code.Canceled) {
        expect(error.cause).toBeUndefined();
      } else {
        const cause = error.cause as DOMException;
        expect(cause).toBeInstanceOf(DOMException);
        expect(cause.name).toBe(name);
        expect(cause.code).toBe(code);
        expect(cause.message).toBe(error.rawMessage);
        expect(cause.stack).not.toContain(token);
      }
    },
  );

  test("a network failure is a ConnectError that keeps the cause", async () => {
    const server = fakeServer(() => {}, { failFetch: () => true });
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "test-token",
    });
    const error = await client.organizations
      .getOrganization({ organizationId: ORG })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).cause).toBeInstanceOf(TypeError);
  });

  test("connectCodeOf follows wrapped causes", () => {
    const inner = new ConnectError("x", Code.FailedPrecondition);
    expect(connectCodeOf(new SandRunError("outer", { cause: inner }))).toBe(
      Code.FailedPrecondition,
    );
    expect(connectCodeOf(new Error("plain"))).toBeUndefined();
  });
});

describe("raw stream opening failure", () => {
  // A raw server stream opens at its first read. A failure to open must reach
  // that read with the original error, and creating the stream must raise no
  // process-level unhandled rejection. Node reports an unhandled rejection
  // after a macrotask turn, so wait for two before the listener is removed.
  async function withUnhandledListener(body: () => Promise<void>) {
    const unhandled: unknown[] = [];
    const onUnhandled = (e: unknown) => unhandled.push(e);
    process.on("unhandledRejection", onUnhandled);
    try {
      await body();
      await nextMacrotask();
      await nextMacrotask();
    } finally {
      process.off("unhandledRejection", onUnhandled);
    }
    return unhandled;
  }

  const request = { organizationId: ORG, devSessionId: "dev-session" };

  test("token provider failure is observed and the first read rejects with the cause", async () => {
    const cause = new Error("provider failed");
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: async () => new Response(null),
      token: async () => {
        throw cause;
      },
    });
    let stream: AsyncIterable<unknown> | undefined;
    const unhandled = await withUnhandledListener(async () => {
      stream = client.devSessions.execDevSession(request);
    });
    expect(unhandled).toEqual([]);
    const error = await stream!
      [Symbol.asyncIterator]()
      .next()
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    const wrapped = ConnectError.from(error).cause;
    expect(wrapped).toBeInstanceOf(SandRunConfigError);
    expect((wrapped as SandRunConfigError).cause).toBe(cause);
  });

  test("fetch failure is observed and the first read rejects with the original error", async () => {
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: async () => {
        throw new TypeError("network down");
      },
      token: "token",
    });
    let stream: AsyncIterable<unknown> | undefined;
    const unhandled = await withUnhandledListener(async () => {
      stream = client.devSessions.execDevSession(request);
    });
    expect(unhandled).toEqual([]);
    const error = await stream!
      [Symbol.asyncIterator]()
      .next()
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(ConnectError.from(error).rawMessage).toContain("network down");
  });
});

describe("raw stream release", () => {
  // A raw server stream is the async generator of the Connect promise client.
  // A generator that the caller returns before its first read never runs its
  // body, so the SDK must not have opened the call yet, or nothing releases it.
  function watchHarness() {
    const state = { requests: 0, signals: [] as AbortSignal[], serverStops: 0 };
    const server = fakeServer((router) => {
      router.service(WorkService, {
        async *watchQueue(_req, ctx) {
          yield { event: { case: "keepalive", value: {} } };
          await new Promise<void>((resolve) => {
            if (ctx.signal.aborted) {
              resolve();
              return;
            }
            ctx.signal.addEventListener("abort", () => resolve(), {
              once: true,
            });
          });
          state.serverStops++;
        },
      });
    });
    const fetch: typeof globalThis.fetch = (input, init) => {
      state.requests++;
      const request = new Request(input, init);
      state.signals.push(request.signal);
      return server.fetch(input, init);
    };
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      token: "test-token",
      fetch,
    });
    return { client, state };
  }

  const request = { organizationId: ORG };

  test("returning before the first read sends no request", async () => {
    const { client, state } = watchHarness();
    const stream = client.work.watchQueue(request)[Symbol.asyncIterator]();
    expect(await stream.return?.()).toEqual({ done: true, value: undefined });
    await nextMacrotask();
    expect(state.requests).toBe(0);
  });

  test("returning after one read releases the call", async () => {
    const { client, state } = watchHarness();
    const stream = client.work.watchQueue(request)[Symbol.asyncIterator]();
    const first = await stream.next();
    expect(first.done).toBe(false);
    expect(state.requests).toBe(1);
    expect(state.signals[0]?.aborted).toBe(false);
    await stream.return?.();
    await nextMacrotask();
    expect(state.signals[0]?.aborted).toBe(true);
    expect(state.serverStops).toBe(1);
  });

  test("aborting the caller signal releases the call", async () => {
    const { client, state } = watchHarness();
    const controller = new AbortController();
    const stream = client.work
      .watchQueue(request, { signal: controller.signal })
      [Symbol.asyncIterator]();
    await stream.next();
    controller.abort();
    const error = await stream.next().catch((e: unknown) => e);
    expect(ConnectError.from(error).code).toBe(Code.Canceled);
    expect(state.signals[0]?.aborted).toBe(true);
  });

  test("an already aborted caller signal rejects the first read", async () => {
    const { client, state } = watchHarness();
    const controller = new AbortController();
    controller.abort();
    const stream = client.work
      .watchQueue(request, { signal: controller.signal })
      [Symbol.asyncIterator]();
    const error = await stream.next().catch((e: unknown) => e);
    expect(ConnectError.from(error).code).toBe(Code.Canceled);
    expect(state.serverStops).toBe(0);
  });
});

describe("dev session pause and resume", () => {
  test("sends both calls with the personal API key and returns the session", async () => {
    const at = { seconds: 1_800_000_000n, nanos: 0 };
    const server = fakeServer((router) => {
      router.service(DevSessionService, {
        pauseDevSession: (req) => ({
          devSession: {
            devSessionId: req.devSessionId,
            state: RequestState.PAUSING,
            deviceState: DeviceState.ONLINE,
          },
        }),
        resumeDevSession: (req) => ({
          devSession: {
            devSessionId: req.devSessionId,
            state: RequestState.RESUME_QUEUED,
            pausedAt: at,
            resumeQueuedAt: at,
            deviceState: DeviceState.OFFLINE,
          },
        }),
      });
    });
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "sandrun_personal_key",
    });
    const request = { organizationId: ORG, devSessionId: "dev-session" };
    const paused = await client.devSessions.pauseDevSession(request);
    expect(paused.devSession).toMatchObject({
      devSessionId: "dev-session",
      state: RequestState.PAUSING,
      deviceState: DeviceState.ONLINE,
    });
    expect(paused.devSession?.pausedAt).toBeUndefined();
    const resumed = await client.devSessions.resumeDevSession(request);
    expect(resumed.devSession).toMatchObject({
      state: RequestState.RESUME_QUEUED,
      deviceState: DeviceState.OFFLINE,
      pausedAt: at,
      resumeQueuedAt: at,
    });
    expect(
      server.calls.map((call) => call.headers.get("authorization")),
    ).toEqual(["Bearer sandrun_personal_key", "Bearer sandrun_personal_key"]);
  });

  test("keeps an absent max_ttl of a profile absent in both directions", async () => {
    const server = fakeServer((router) => {
      router.service(RunnerProfileService, {
        createRunnerProfile: (req) => {
          expect(req.profile?.maxTtl).toBeUndefined();
          return { profile: req.profile };
        },
        updateRunnerProfile: (req) => {
          expect(req.updateMask?.paths).toEqual(["max_ttl"]);
          return { profile: req.profile };
        },
      });
      router.service(DevSessionService, {
        listDevSessionProfiles: () => ({ profiles: [{ name: "unlimited" }] }),
      });
    });
    const client = new SandRunClient({
      origin: FAKE_ORIGIN,
      fetch: server.fetch,
      token: "test-token",
    });
    const created = await client.runnerProfiles.createRunnerProfile({
      organizationId: ORG,
      profile: { name: "unlimited", workloadKind: WorkloadKind.DEV_SESSION },
    });
    expect(created.profile?.maxTtl).toBeUndefined();
    const updated = await client.runnerProfiles.updateRunnerProfile({
      organizationId: ORG,
      runnerProfileId: "profile",
      profile: {},
      updateMask: { paths: ["max_ttl"] },
    });
    expect(updated.profile?.maxTtl).toBeUndefined();
    const { profiles } = await client.devSessions.listDevSessionProfiles({
      organizationId: ORG,
    });
    expect(profiles.map((p) => [p.name, p.maxTtl])).toEqual([
      ["unlimited", undefined],
    ]);
  });
});

test("preserves a dev session creation key after an uncertain response", async () => {
  const keys: string[] = [];
  const server = fakeServer((router) => {
    router.service(DevSessionService, {
      createDevSession: (request) => {
        keys.push(request.clientRequestId);
        if (keys.length === 1)
          throw new ConnectError("lost response", Code.Unavailable);
        return { devSession: { devSessionId: "original" } };
      },
    });
  });
  const client = new SandRunClient({
    origin: FAKE_ORIGIN,
    fetch: server.fetch,
    token: "test-token",
  });
  const request = {
    organizationId: ORG,
    runnerProfileId: "0193a000-0000-7000-8000-000000000002",
    clientRequestId: "0193a000-0000-7000-8000-000000000003",
  };
  await expect(
    client.devSessions.createDevSession(request),
  ).rejects.toMatchObject({ code: Code.Unavailable });
  const retry = await client.devSessions.createDevSession(request);
  expect(retry.devSession?.devSessionId).toBe("original");
  expect(keys).toEqual([request.clientRequestId, request.clientRequestId]);
});
