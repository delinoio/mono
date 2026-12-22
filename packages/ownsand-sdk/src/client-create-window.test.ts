// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type CreateSandboxResponse,
  CreateSandboxResponseSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { BaseImage, SandboxState } from "@delino/ownsand-protos/v1/common_pb";
import { describe, expect, rs, test } from "@rstest/core";
import { OwnSandClient } from "./client.ts";
import type { Clock } from "./clock.ts";
import { Timing } from "./relay/context.ts";
import { FakeApi } from "./testing/fake-api.ts";
import { API_KEY, ORG, SANDBOX, setup } from "./testing/harness.ts";
import { VirtualClock } from "./testing/virtual-clock.ts";

const HOUR = 3_600_000;
const validCreate = {
  source: { baseImage: BaseImage.LINUX },
  resources: { vcpuCount: 2, memoryMib: 2048, diskGib: 10 },
  idleTtl: HOUR,
  maxTtl: 2 * HOUR,
};

// The first back-off of a create retry sleeps this long (virtual time).
const FIRST_BACKOFF_MS = Timing.backoffInitialMs;
// The window starts with the first failure, at virtual time 0.
const WINDOW_MS = Timing.recoveryWindowMs;

/**
 * A clock whose first back-off sleep wakes `lateByMs` after its time, as a
 * suspended process or a starved event loop does. The monotonic time jumps by
 * that amount when the sleep resolves. The late wake is simulated, not a
 * real timer delay.
 */
function lateWakeClock(clock: VirtualClock, lateByMs: number): Clock {
  let skew = 0;
  let slept = false;
  return {
    now: () => clock.now() + skew,
    wallNow: () => clock.wallNow() + skew,
    async sleep(ms, signal) {
      await clock.sleep(ms, signal);
      if (!slept) {
        slept = true;
        skew += lateByMs;
      }
    },
  };
}

const firstFailure = () => new ConnectError("first failure", Code.Unavailable);
// The client sees the failure after it crossed the fake wire, as a copy.
function expectFirstFailure(error: unknown) {
  expect(error).toBeInstanceOf(ConnectError);
  expect((error as ConnectError).code).toBe(Code.Unavailable);
  expect((error as ConnectError).rawMessage).toBe("first failure");
}

describe("the 60-second create retry window after a late back-off wake", () => {
  const created = {
    sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
  };

  function lateSetup(lateByMs: number) {
    const h = setup((clock) => ({ clock: lateWakeClock(clock, lateByMs) }));
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw firstFailure();
      return created as never;
    });
    return { h };
  }

  // The wake leaves exactly `remaining` milliseconds of the window.
  const lateFor = (remaining: number) =>
    WINDOW_MS - FIRST_BACKOFF_MS - remaining;

  test.each([
    ["exactly at the window end", 0],
    ["after the window end", -1],
  ])("returns the last failure without a call %s", async (_name, remaining) => {
    const { h } = lateSetup(lateFor(remaining));
    const error = await h.clock
      .run(h.client.createSandbox(validCreate))
      .catch((e) => e);
    expectFirstFailure(error);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
  });

  test("retries with the same key when time remains in the window", async () => {
    const { h } = lateSetup(lateFor(1));
    const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
    expect(sandbox.sandboxId).toBe(SANDBOX);
    const calls = h.api.callsOf("CreateSandbox");
    expect(calls).toHaveLength(2);
    expect((calls[1]!.request as any).idempotencyKey).toBe(
      (calls[0]!.request as any).idempotencyKey,
    );
  });

  test("aborts an in-flight retry at the original deadline", async () => {
    const h = setup((clock) => ({ clock: lateWakeClock(clock, lateFor(5)) }));
    let retrySignal: AbortSignal | undefined;
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw firstFailure();
      retrySignal ??= call.signal;
      return new Promise<never>(() => {});
    });

    let settled = false;
    const outcome = h.client
      .createSandbox(validCreate)
      .catch((error: unknown) => error)
      .then((result) => {
        settled = true;
        return result;
      });

    await h.clock.advance(FIRST_BACKOFF_MS + 4);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
    expect(retrySignal?.aborted).toBe(false);
    expect(settled).toBe(false);

    await h.clock.advance(1);
    expect(retrySignal?.aborted).toBe(true);
    expect(settled).toBe(true);
    expectFirstFailure(await outcome);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
  });

  test("accepts a retry reply that arrives 0.5 ms before the window end", async () => {
    const h = setup();
    let reply: ((value: never) => void) | undefined;
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw firstFailure();
      return new Promise<never>((resolve) => {
        reply = resolve;
      });
    });
    const outcome = h.client
      .createSandbox(validCreate)
      .then((sandbox) => ({ sandbox }))
      .catch((error: unknown) => ({ error }));

    await h.clock.advance(FIRST_BACKOFF_MS);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
    // The window ends at 60,000 ms; the reply comes at 59,999.5 ms.
    await h.clock.advance(WINDOW_MS - FIRST_BACKOFF_MS - 0.5);
    expect(h.clock.now()).toBe(WINDOW_MS - 0.5);
    reply?.(created as never);
    const result = await outcome;
    expect("sandbox" in result && result.sandbox.sandboxId).toBe(SANDBOX);
    const calls = h.api.callsOf("CreateSandbox");
    expect(calls).toHaveLength(2);
    expect((calls[1]!.request as any).idempotencyKey).toBe(
      (calls[0]!.request as any).idempotencyKey,
    );
  });

  test("returns the first failure for a retry reply at the window end", async () => {
    const h = setup();
    let reply: ((value: never) => void) | undefined;
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw firstFailure();
      return new Promise<never>((resolve) => {
        reply = resolve;
      });
    });
    const outcome = h.client
      .createSandbox(validCreate)
      .then((sandbox) => ({ sandbox }))
      .catch((error: unknown) => ({ error }));

    await h.clock.advance(FIRST_BACKOFF_MS);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
    await h.clock.advance(WINDOW_MS - FIRST_BACKOFF_MS);
    expect(h.clock.now()).toBe(WINDOW_MS);
    reply?.(created as never);
    const result = await outcome;
    expect("error" in result).toBe(true);
    expectFirstFailure("error" in result ? result.error : undefined);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
  });

  test("retries with the same key when 0.5 ms remains in the window", async () => {
    const { h } = lateSetup(lateFor(0.5));
    const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
    expect(sandbox.sandboxId).toBe(SANDBOX);
    const calls = h.api.callsOf("CreateSandbox");
    expect(calls).toHaveLength(2);
    expect((calls[1]!.request as any).idempotencyKey).toBe(
      (calls[0]!.request as any).idempotencyKey,
    );
  });

  test("a caller abort during the back-off rejects with the caller's reason after one call", async () => {
    const { h } = lateSetup(lateFor(0));
    const abort = new AbortController();
    const reason = new Error("caller gave up");
    let settled = false;
    const outcome = h.client
      .createSandbox({ ...validCreate, signal: abort.signal })
      .catch((e) => e)
      .then((result) => {
        settled = true;
        return result;
      });
    await h.clock.advance(FIRST_BACKOFF_MS / 5);
    expect(settled).toBe(false);
    // The abort must end the call at once, with no virtual time passing.
    abort.abort(reason);
    await h.clock.settle();
    expect(settled).toBe(true);
    expect(await outcome).toBe(reason);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
    await h.clock.advance(WINDOW_MS);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
  });
});

describe("create attempt settlement", () => {
  const created = create(CreateSandboxResponseSchema, {
    sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
  });

  function heldCreate(retries: boolean) {
    // Shift the monotonic clock separately from timer delivery.
    let skew = 0;
    const h = setup((clock) => ({
      clock: {
        now: () => clock.now() + skew,
        wallNow: () => clock.wallNow(),
        sleep: (ms, signal) => clock.sleep(ms, signal),
      },
    }));
    const first = firstFailure();
    const reply = Promise.withResolvers<CreateSandboxResponse>();
    // Bypass fetch's abort handling so a held RPC can fulfill after abort.
    const rpc = rs
      .spyOn(h.client.sandboxes, "createSandbox")
      .mockImplementation(() => reply.promise);
    if (retries) {
      rpc.mockImplementationOnce(async () => {
        throw first;
      });
    }
    return {
      ...h,
      first,
      reply,
      rpc,
      delayTimerBy: (ms: number) => {
        skew += ms;
      },
    };
  }

  function expectAttempts(
    rpc: ReturnType<typeof heldCreate>["rpc"],
    count: number,
  ) {
    expect(rpc).toHaveBeenCalledTimes(count);
    const request = rpc.mock.calls[0]![0];
    expect(request.idempotencyKey).not.toBe("");
    for (const [retry] of rpc.mock.calls.slice(1)) {
      expect(retry).toBe(request);
    }
  }

  test.each([
    ["initial", false],
    ["retry", true],
  ])(
    "returns the caller's abort reason after a successful %s",
    async (_name, retries) => {
      const h = heldCreate(retries);
      const abort = new AbortController();
      const reason = new Error("caller gave up");
      const outcome = expect(
        h.client.createSandbox({ ...validCreate, signal: abort.signal }),
      ).rejects.toBe(reason);

      const attemptCount = retries ? 2 : 1;
      await h.clock.advance(FIRST_BACKOFF_MS);
      expectAttempts(h.rpc, attemptCount);
      const signal = h.rpc.mock.calls[attemptCount - 1]![1]?.signal;
      expect(signal?.aborted).toBe(false);

      abort.abort(reason);
      h.reply.resolve(created);
      await outcome;
      expectAttempts(h.rpc, attemptCount);
    },
  );

  test.each([
    ["at expiry with the timer delivered", WINDOW_MS, 0, true],
    ["at expiry with the timer pending", WINDOW_MS - 1, 1, false],
    ["after expiry with the timer pending", WINDOW_MS - 1, 2, false],
  ])(
    "returns the prior failure for a successful retry %s",
    async (_name, elapsed, skew, timerFired) => {
      const h = heldCreate(true);
      const outcome = expect(h.client.createSandbox(validCreate)).rejects.toBe(
        h.first,
      );

      await h.clock.advance(elapsed);
      expectAttempts(h.rpc, 2);
      expect(h.rpc.mock.calls[1]![1]?.signal?.aborted).toBe(timerFired);
      h.delayTimerBy(skew);
      h.reply.resolve(created);

      await outcome;
      expectAttempts(h.rpc, 2);
    },
  );

  test("returns the prior failure when a late retry rejects with a different error", async () => {
    const h = heldCreate(true);
    const outcome = expect(h.client.createSandbox(validCreate)).rejects.toBe(
      h.first,
    );
    await h.clock.advance(WINDOW_MS - 1);
    expectAttempts(h.rpc, 2);
    h.delayTimerBy(1);
    h.reply.reject(new ConnectError("later failure", Code.InvalidArgument));

    await outcome;
    expectAttempts(h.rpc, 2);
  });

  test.each([
    ["a retry just before expiry", true, WINDOW_MS - 1],
    ["an initial call after 60 seconds", false, WINDOW_MS + 1],
  ])("accepts a populated response for %s", async (_name, retries, elapsed) => {
    const h = heldCreate(retries);
    const outcome = h.client.createSandbox(validCreate);
    const attemptCount = retries ? 2 : 1;

    await h.clock.advance(elapsed);
    expectAttempts(h.rpc, attemptCount);
    h.reply.resolve(created);

    expect((await outcome).sandboxId).toBe(SANDBOX);
    expectAttempts(h.rpc, attemptCount);
  });

  test("rejects a timely retry response without a sandbox", async () => {
    const h = heldCreate(true);
    const outcome = expect(h.client.createSandbox(validCreate)).rejects.toThrow(
      "CreateSandbox returned no sandbox",
    );

    await h.clock.advance(WINDOW_MS - 1);
    expectAttempts(h.rpc, 2);
    h.reply.resolve(create(CreateSandboxResponseSchema));

    await outcome;
    expectAttempts(h.rpc, 2);
  });
});

describe("a successful create response without a usable sandbox", () => {
  test.each([
    ["without a sandbox message", {}, "CreateSandbox returned no sandbox"],
    [
      "with an omitted sandbox ID",
      { sandbox: { state: SandboxState.CREATING } },
      "CreateSandbox returned a sandbox without an ID",
    ],
    [
      "with an empty sandbox ID",
      { sandbox: { sandboxId: "", state: SandboxState.CREATING } },
      "CreateSandbox returned a sandbox without an ID",
    ],
  ])("rejects a response %s", async (_name, response, message) => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => response as never);

    await expect(h.client.createSandbox(validCreate)).rejects.toThrow(message);

    // The create is not retried and no call uses the empty ID.
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
    expect(h.api.calls).toHaveLength(1);
  });

  test("returns a handle for a response with a sandbox ID", async () => {
    const h = setup();
    h.api.unary(
      SandboxService,
      "CreateSandbox",
      () =>
        ({
          sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
        }) as never,
    );

    expect((await h.client.createSandbox(validCreate)).sandboxId).toBe(SANDBOX);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
  });
});

function setupHeldFetch(hold: (response: Response) => Promise<Response>) {
  const clock = new VirtualClock();
  const api = new FakeApi(clock);
  const requests: RequestInit[] = [];
  api.unary(SandboxService, "CreateSandbox", (_, call) => {
    if (call.index === 0) throw firstFailure();
    return {
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    };
  });
  const client = new OwnSandClient({
    origin: api.origin,
    apiKey: API_KEY,
    organizationId: ORG,
    clock,
    env: {},
    async fetch(url, options) {
      const index = requests.push(options!) - 1;
      const response = await api.fetch(url, options);
      return index === 1 ? hold(response) : response;
    },
  });
  return { api, client, clock, requests };
}

/**
 * A response body that records its cancel arguments. Its cleanup fails, so a
 * test also proves that the failure does not surface as an unhandled rejection.
 */
function lateBody(headers: Headers) {
  const reasons: unknown[] = [];
  const response = new Response(
    new ReadableStream<Uint8Array>({
      cancel(reason) {
        reasons.push(reason);
        return Promise.reject(new Error("late body cleanup failure"));
      },
    }),
    { headers },
  );
  return { reasons, response };
}

describe("createSandbox with a custom fetch that ignores abort", () => {
  test("returns the last failure at expiry before a held retry fetch returns", async () => {
    const release = Promise.withResolvers<void>();
    const { api, client, clock, requests } = setupHeldFetch(
      async (response) => {
        await release.promise;
        return response;
      },
    );
    const abort = new AbortController();
    const outcome = client
      .createSandbox({ ...validCreate, signal: abort.signal })
      .catch((error: unknown) => error);

    await clock.advance(WINDOW_MS - 1);
    expect(requests).toHaveLength(2);
    const [initial, retry] = requests;
    expect(retry!.signal?.aborted).toBe(false);
    expect(retry!.body).toEqual(initial!.body);
    for (const call of api.callsOf("CreateSandbox")) {
      expect(call.headers.get("connect-timeout-ms")).toBeNull();
    }

    await clock.advance(1);
    expect(retry!.signal?.aborted).toBe(true);
    const failure = await clock.run(outcome);
    expectFirstFailure(failure);
    expect(clock.now()).toBe(WINDOW_MS);
    abort.abort(new Error("caller canceled after expiry"));
    release.resolve();
    await clock.settle();
    expect(await outcome).toBe(failure);
    expect(requests).toHaveLength(2);
  });

  test("returns at expiry while the retry response body is pending", async () => {
    const release = Promise.withResolvers<void>();
    const { client, clock, requests } = setupHeldFetch(async (response) => {
      const body = new ReadableStream<Uint8Array>({
        start: () => release.promise,
      });
      return new Response(body, { headers: response.headers });
    });
    const outcome = client
      .createSandbox(validCreate)
      .catch((error: unknown) => error);

    await clock.advance(WINDOW_MS);
    expect(requests).toHaveLength(2);
    expect(requests[1]!.signal?.aborted).toBe(true);
    const failure = await clock.run(outcome);
    expectFirstFailure(failure);
    release.reject(new Error("late body failure"));
    await clock.settle();
    expect(await outcome).toBe(failure);
    expect(requests).toHaveLength(2);
  });

  test("returns the exact earlier caller abort reason before the retry fetch settles", async () => {
    const release = Promise.withResolvers<void>();
    const { client, clock, requests } = setupHeldFetch(async (response) => {
      await release.promise;
      return response;
    });
    const abort = new AbortController();
    const reason = new Error("caller canceled creation");
    const outcome = client
      .createSandbox({ ...validCreate, signal: abort.signal })
      .catch((error: unknown) => error);

    await clock.advance(10_000);
    expect(requests).toHaveLength(2);
    abort.abort(reason);
    expect(await clock.run(outcome)).toBe(reason);
    expect(clock.now()).toBe(10_000);
    expect(requests[1]!.signal?.reason).toBe(reason);
    release.reject(new Error("late fetch failure"));
    await clock.settle();
    expect(await outcome).toBe(reason);
    expect(requests).toHaveLength(2);
  });

  test("cancels the body of a late retry response once with the attempt's abort reason", async () => {
    const release = Promise.withResolvers<void>();
    let late: ReturnType<typeof lateBody> | undefined;
    const { client, clock, requests } = setupHeldFetch(async (response) => {
      await release.promise;
      late = lateBody(response.headers);
      return late.response;
    });
    const outcome = client
      .createSandbox(validCreate)
      .catch((error: unknown) => error);

    await clock.advance(WINDOW_MS);
    const failure = await clock.run(outcome);
    expectFirstFailure(failure);
    release.resolve();
    await clock.settle();
    expect(late!.reasons).toHaveLength(1);
    expect(late!.reasons[0]).toBe(requests[1]!.signal!.reason);
    expect(await outcome).toBe(failure);
    expect(requests).toHaveLength(2);
  });
});

describe("an initial create with a custom fetch that ignores abort", () => {
  function setupInitialHeldFetch(
    hold: (response: Response) => Promise<Response>,
  ) {
    const clock = new VirtualClock();
    const api = new FakeApi(clock);
    const requests: RequestInit[] = [];
    api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const client = new OwnSandClient({
      origin: api.origin,
      apiKey: API_KEY,
      organizationId: ORG,
      clock,
      env: {},
      async fetch(url, options) {
        requests.push(options!);
        return hold(await api.fetch(url, options));
      },
    });
    return { client, clock, requests };
  }

  test.each([
    [
      "the fetch",
      (release: Promise<void>) => async (response: Response) => {
        await release;
        return response;
      },
    ],
    [
      "the response body",
      (release: Promise<void>) => async (response: Response) =>
        new Response(new ReadableStream<Uint8Array>({ start: () => release }), {
          headers: response.headers,
        }),
    ],
  ])(
    "rejects with the caller's reason before %s settles",
    async (_name, makeHold) => {
      const release = Promise.withResolvers<void>();
      const { client, clock, requests } = setupInitialHeldFetch(
        makeHold(release.promise),
      );
      const abort = new AbortController();
      const reason = new Error("caller canceled creation");
      const outcome = client
        .createSandbox({ ...validCreate, signal: abort.signal })
        .catch((error: unknown) => error);

      await clock.advance(1);
      expect(requests).toHaveLength(1);
      abort.abort(reason);
      expect(await clock.run(outcome)).toBe(reason);
      expect(requests[0]!.signal?.reason).toBe(reason);

      // Releasing the held call later neither replaces the cancellation nor
      // sends a retry.
      release.resolve();
      await clock.settle();
      expect(await outcome).toBe(reason);
      expect(requests).toHaveLength(1);
    },
  );

  test("cancels the body of a late response once with the caller's reason", async () => {
    const release = Promise.withResolvers<void>();
    let late: ReturnType<typeof lateBody> | undefined;
    const { client, clock, requests } = setupInitialHeldFetch(
      async (response) => {
        await release.promise;
        late = lateBody(response.headers);
        return late.response;
      },
    );
    const abort = new AbortController();
    const reason = new Error("caller canceled creation");
    const outcome = client
      .createSandbox({ ...validCreate, signal: abort.signal })
      .catch((error: unknown) => error);

    await clock.advance(1);
    abort.abort(reason);
    expect(await clock.run(outcome)).toBe(reason);
    release.resolve();
    await clock.settle();
    expect(late!.reasons).toHaveLength(1);
    expect(late!.reasons[0]).toBe(reason);
    expect(requests).toHaveLength(1);
  });
});

describe("createSandbox response body ownership", () => {
  /**
   * A response body that stays pending after its headers, ignores the request
   * signal and counts how often the SDK cancels it. Its `cancel()` never
   * settles, so a test proves that the SDK does not wait for it.
   */
  function pendingBody(headers: Headers) {
    const state = { cancels: 0, reasons: [] as unknown[] };
    const response = new Response(
      new ReadableStream<Uint8Array>({
        pull: () => new Promise<void>(() => {}),
        cancel: (reason) => {
          state.cancels++;
          state.reasons.push(reason);
          return new Promise<void>(() => {});
        },
      }),
      { headers },
    );
    return { state, body: response.body!, response };
  }

  function setupBody(failFirst: boolean) {
    const clock = new VirtualClock();
    const api = new FakeApi(clock);
    const held: Array<ReturnType<typeof pendingBody>> = [];
    const requests: RequestInit[] = [];
    api.unary(SandboxService, "CreateSandbox", (_, call) => {
      if (failFirst && call.index === 0) throw firstFailure();
      return {
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      };
    });
    const client = new OwnSandClient({
      origin: api.origin,
      apiKey: API_KEY,
      organizationId: ORG,
      clock,
      env: {},
      async fetch(url, options) {
        const index = requests.push(options!) - 1;
        const response = await api.fetch(url, options);
        if (index !== (failFirst ? 1 : 0)) return response;
        const entry = pendingBody(response.headers);
        held.push(entry);
        return entry.response;
      },
    });
    return { client, clock, held, requests };
  }

  test("a caller abort cancels the pending body read once and returns the caller's reason", async () => {
    const { client, clock, held, requests } = setupBody(false);
    const abort = new AbortController();
    const reason = new Error("caller canceled creation");
    const outcome = client
      .createSandbox({ ...validCreate, signal: abort.signal })
      .catch((error: unknown) => error);

    await clock.advance(1);
    expect(requests).toHaveLength(1);
    expect(held[0]!.body.locked).toBe(true);
    abort.abort(reason);
    expect(await clock.run(outcome)).toBe(reason);
    expect(held[0]!.state.cancels).toBe(1);
    expect(held[0]!.state.reasons[0]).toBe(reason);
    expect(held[0]!.body.locked).toBe(false);
    await clock.settle();
    expect(held[0]!.state.cancels).toBe(1);
    expect(requests).toHaveLength(1);
  });

  test("the end of the retry window cancels the held retry body and keeps the first failure", async () => {
    const { client, clock, held, requests } = setupBody(true);
    const outcome = client
      .createSandbox(validCreate)
      .catch((error: unknown) => error);

    await clock.advance(WINDOW_MS - 1);
    expect(requests).toHaveLength(2);
    expect(held[0]!.state.cancels).toBe(0);
    await clock.advance(1);
    const failure = await clock.run(outcome);
    expectFirstFailure(failure);
    expect(held[0]!.state.cancels).toBe(1);
    expect(held[0]!.body.locked).toBe(false);
    await clock.settle();
    expect(held[0]!.state.cancels).toBe(1);
    expect(requests).toHaveLength(2);
  });

  test("a create whose body arrives normally is unchanged", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const sandbox = await h.clock.run(
      h.client.createSandbox({
        ...validCreate,
        signal: new AbortController().signal,
      }),
    );
    expect(sandbox.sandboxId).toBe(SANDBOX);
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
  });
});
