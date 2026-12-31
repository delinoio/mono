// SPDX-License-Identifier: Apache-2.0
import { getEventListeners } from "node:events";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import type { Clock } from "./clock.ts";
import { ACTIVITY_HEADER, ActivityRegistry } from "./connection.ts";
import { execBinding, requestDigest } from "./digest.ts";
import {
  billingReasonOf,
  DataPathError,
  OwnSandError,
  OwnSandValidationError,
} from "./errors.ts";
import { LogEvent, type LogRecord } from "./logger.ts";
import { Timing } from "./relay/context.ts";
import { GrantKeeper, RelayCallKind } from "./relay/grant.ts";
import { AcceptanceDeadlineError } from "./relay/stream.ts";
import {
  BillingReason,
  DataPathTransport,
  RelayOperationKind,
  SandboxEndReason,
  SandboxState,
  SessionEndReason,
} from "@delino/ownsand-protos/v1/common_pb";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import type { AuthorizeRelayRequest } from "@delino/ownsand-protos/v1/data_path_pb";
import type { AttachExecRequest } from "@delino/ownsand-protos/v1/data_frame_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import type { DataPathSelector } from "./datapath.ts";
import {
  ExecEventType,
  ExecHandle,
  type ExecResult,
  ExecResultKind,
  type ExecStreamEvent,
} from "./operations/exec.ts";
import type { VirtualClock } from "./testing/virtual-clock.ts";
import {
  Disconnect,
  Eof,
  Hang,
  LostResponse,
  ownsandError,
  Sleep,
  Truncate,
} from "./testing/fake-api.ts";
import {
  API_KEY,
  attachMsg,
  ev,
  execMsg,
  ORG,
  SANDBOX,
  setup,
  text,
} from "./testing/harness.ts";
import {
  attemptDisconnectMessage,
  expectTransportInterruption,
  expectUnacceptedStreamEnd,
  expectWindowExhausted,
  windowRetries,
} from "./testing/recovery-assert.ts";
import { backoffMs } from "./relay/recovery.ts";
import { UuidV7Generator } from "./uuidv7.ts";

const MIN = 60_000;

async function collect(handle: AsyncIterable<ExecStreamEvent>) {
  const events: ExecStreamEvent[] = [];
  for await (const e of handle) events.push(e);
  return events;
}

function stdoutText(events: ExecStreamEvent[]): string {
  return events
    .map((e) => (e.type === ExecEventType.Stdout ? text(e.data) : ""))
    .join("");
}

/**
 * An exec generator that yields one event, then waits for `gate` and ends
 * with `outcome`. It stands in for the relay generator, whose reads queue in
 * order and which closes after a rejection.
 */
function gatedGenerator(
  gate: Promise<void>,
  outcome: { reject: unknown } | { result: ExecResult },
): ConstructorParameters<typeof ExecHandle>[1] {
  return (async function* () {
    yield {
      value: { type: ExecEventType.Started, execId: "e" } as ExecStreamEvent,
      peer: false,
    };
    await gate;
    if ("reject" in outcome) throw outcome.reject;
    return { value: outcome.result, peer: false };
  })();
}

function gatedHandle(
  gate: Promise<void>,
  outcome: { reject: unknown } | { result: ExecResult },
): ExecHandle {
  return new ExecHandle(
    "e",
    gatedGenerator(gate, outcome),
    {} as DataPathSelector,
  );
}

function openGate() {
  const { promise: gate, resolve: open } = Promise.withResolvers<void>();
  return { gate, open };
}

/** Lets queued microtasks run, so every read is queued before the gate opens. */
const settle = () => new Promise<void>((resolve) => setImmediate(resolve));

describe("exec handle after a terminal failure", () => {
  const failure = new DataPathError("the exec stream failed", {
    code: Code.ResourceExhausted,
  });

  test("an iterator that is queued before wait() and a later wait() both see the rejection", async () => {
    const { gate, open } = openGate();
    const handle = gatedHandle(gate, { reject: failure });
    const iterator = handle[Symbol.asyncIterator]();
    expect((await iterator.next()).done).toBe(false);
    const nextEvent = iterator.next().catch((e: unknown) => e);
    const waited = handle.wait().catch((e: unknown) => e);
    await settle();
    open();
    expect(await nextEvent).toBe(failure);
    expect(await waited).toBe(failure);
    expect(await handle.wait().catch((e: unknown) => e)).toBe(failure);
    expect(await handle.wait().catch((e: unknown) => e)).toBe(failure);
  });

  test("wait() owns the failing read and the iterator, which queued behind it, still sees the rejection", async () => {
    const { gate, open } = openGate();
    const handle = gatedHandle(gate, { reject: failure });
    const iterator = handle[Symbol.asyncIterator]();
    expect((await iterator.next()).done).toBe(false);
    // wait() reads first; the iterator's next read queues behind it.
    const waited = handle.wait().catch((e: unknown) => e);
    const nextEvent = iterator.next().catch((e: unknown) => e);
    await settle();
    open();
    expect(await waited).toBe(failure);
    expect(await nextEvent).toBe(failure);
    expect(await handle.wait().catch((e: unknown) => e)).toBe(failure);
  });

  test("overlapping wait() calls share the rejection", async () => {
    const { gate, open } = openGate();
    const handle = gatedHandle(gate, { reject: failure });
    const first = handle.wait().catch((e: unknown) => e);
    const second = handle.wait().catch((e: unknown) => e);
    await settle();
    open();
    expect(await first).toBe(failure);
    expect(await second).toBe(failure);
  });

  test("records the abort reason before closing the generator at its cached event", async () => {
    const cleanup = openGate();
    let closing = false;
    let advanced = false;
    async function* stream(): ConstructorParameters<typeof ExecHandle>[1] {
      try {
        yield {
          value: { type: ExecEventType.Started, execId: "e" },
          peer: false,
        };
        advanced = true;
        throw new Error("unexpected stream read");
      } finally {
        closing = true;
        await cleanup.gate;
      }
    }

    const caller = new AbortController();
    const handle = new ExecHandle(
      "e",
      stream(),
      {} as DataPathSelector,
      undefined,
      true,
      caller.signal,
    );
    await settle();
    caller.abort(null);
    const first = expect(handle[Symbol.asyncIterator]().next()).rejects.toBe(
      null,
    );
    let overlapping: unknown = undefined;
    const waited = handle.wait().catch((error: unknown) => {
      overlapping = error;
    });
    try {
      await settle();
      expect(closing).toBe(true);
      expect(advanced).toBe(false);
      expect(overlapping).toBe(null);
    } finally {
      cleanup.open();
      await Promise.all([first, waited]);
    }
  });

  test("a rejection that is not an Error, including undefined, is reported as it is", async () => {
    for (const reason of ["aborted by the caller", undefined, 0, null]) {
      const { gate, open } = openGate();
      const handle = gatedHandle(gate, { reject: reason });
      const iterator = handle[Symbol.asyncIterator]();
      await iterator.next();
      const nextEvent = iterator.next().then(
        () => "resolved" as const,
        (e: unknown) => ({ rejected: e }),
      );
      const waited = handle.wait().then(
        () => "resolved" as const,
        (e: unknown) => ({ rejected: e }),
      );
      await settle();
      open();
      expect(await nextEvent).toEqual({ rejected: reason });
      expect(await waited).toEqual({ rejected: reason });
      expect(
        await handle.wait().then(
          () => "resolved" as const,
          (e: unknown) => ({ rejected: e }),
        ),
      ).toEqual({ rejected: reason });
    }
  });

  test("a success is unchanged: both readers finish and wait() keeps the result", async () => {
    const { gate, open } = openGate();
    const result: ExecResult = {
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      signal: undefined,
      timedOut: false,
      complete: true,
    };
    const handle = gatedHandle(gate, { result });
    const events = collect(handle);
    const waited = handle.wait();
    await settle();
    open();
    await events;
    expect(await waited).toBe(result);
    expect(await handle.wait()).toBe(result);
  });

  test("reports a billing suspension of a relay exec to the iterator and to every wait()", async () => {
    for (const order of ["iterator-first", "wait-first"] as const) {
      const h = setup();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        throw ownsandError(Code.ResourceExhausted, "suspended", {
          billingReason: BillingReason.SUSPENDED,
        });
      });
      const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
      const settled = (p: Promise<unknown>) => p.catch((e: unknown) => e);
      const run = async () => {
        const iterator = handle[Symbol.asyncIterator]();
        expect((await iterator.next()).done).toBe(false);
        // Iterator-first: the iterator owns the failing read and wait() queues
        // behind it. Wait-first: wait() owns the failing read and the
        // iterator queues behind it.
        const [first, second] =
          order === "iterator-first"
            ? [settled(iterator.next()), settled(handle.wait())]
            : [settled(handle.wait()), settled(iterator.next())];
        return { first: await first, second: await second };
      };
      const { first, second } = await h.clock.run(run());
      for (const error of [first, second, await settled(handle.wait())]) {
        expect(error).toBeInstanceOf(Error);
        expect(billingReasonOf(error)).toBe(BillingReason.SUSPENDED);
      }
      expect(second).toBe(first);
      expect(h.api.callsOf("Exec")).toHaveLength(1);
    }
  });
});

describe("exec over the relay", () => {
  for (const firstReader of ["iterator", "wait"] as const) {
    test(`rejects the first ${firstReader} read after cancellation with a cached event`, async () => {
      const h = setup();
      const seen: { signal?: AbortSignal } = {};
      h.api.stream(RelayService, "Exec", function* (req, call) {
        seen.signal = call.signal;
        yield execMsg(ev.accepted());
        yield execMsg(ev.started(req.execId));
        yield new Hang();
      });
      const caller = new AbortController();
      const reason = new Error("caller canceled after Started");
      const handle = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: caller.signal });
      await h.clock.settle();
      expect(h.api.callsOf("Exec")).toHaveLength(1);
      expect(seen.signal?.aborted).toBe(false);

      caller.abort(reason);
      const first =
        firstReader === "iterator"
          ? handle[Symbol.asyncIterator]().next()
          : handle.wait();
      await h.clock.run(
        Promise.all([
          expect(first).rejects.toBe(reason),
          expect(handle.wait()).rejects.toBe(reason),
        ]),
      );
      await expect(handle.wait()).rejects.toBe(reason);
      expect(seen.signal?.aborted).toBe(true);
      expect(h.api.callsOf("Exec")).toHaveLength(1);
      expect(h.api.callsOf("AttachExec")).toHaveLength(0);
    });
  }

  test("delivers the cached Started once to a delayed active reader", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.exited(0));
    });
    const handle = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: new AbortController().signal });
    await h.clock.settle();
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(await h.clock.run(collect(handle))).toEqual([
      { type: ExecEventType.Started, execId: handle.execId },
    ]);
    expect(await handle.wait()).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
    });
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);
  });

  test("runs a command relay-only without OpenSession and binds the grant to the request digest", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.stdout(0, "hello "));
      yield execMsg(ev.stderr(0, "warn"));
      yield execMsg(ev.stdout(6, "world"));
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const input = {
      command: ["/bin/echo", "hello 😀\ufffd"],
      env: { "key😀": "\ufffd", "key\ufffd": "😀" },
      workingDirectory: "/tmp/😀\ufffd",
    };
    const handle = sandbox.exec(input);
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();

    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    expect(h.api.callsOf("OpenSession")).toHaveLength(0);
    expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
    expect(events.map((e) => e.type)).toEqual([
      ExecEventType.Started,
      ExecEventType.Stdout,
      ExecEventType.Stderr,
      ExecEventType.Stdout,
    ]);
    expect(stdoutText(events)).toBe("hello world");
    expect(result).toEqual({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      signal: undefined,
      timedOut: false,
      complete: true,
    });

    const [auth] = h.api.callsOf("AuthorizeRelay");
    const [exec] = h.api.callsOf("Exec");
    const authReq = auth!.request as any;
    const execReq = exec!.request as any;
    expect(execReq).toMatchObject(input);
    expect(authReq.operationKind).toBe(RelayOperationKind.EXEC);
    expect(authReq.operationId).toBe(execReq.execId);
    expect(authReq.replacesGrantId).toBeUndefined();
    expect(Buffer.from(authReq.requestDigest)).toEqual(
      Buffer.from(requestDigest(execBinding(execReq))),
    );
    expect(execReq.bindingSalt).toHaveLength(32);
    expect(exec!.headers.get("ownsand-relay-grant-id")).toBe("grant-1");
    expect(exec!.headers.get("authorization")).toBe(`Bearer ${API_KEY}`);
    expect(exec!.headers.get("x-ownsand-sdk-activity")).toBeNull();
    expect(execReq.organizationId).toBe(ORG);
  });

  test("wait() drains the remaining events after a partial iteration and returns the same result each time", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.stdout(0, "a"));
      yield execMsg(ev.stdout(1, "b"));
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const handle = sandbox.exec({ command: ["sh", "-c", "echo a; echo b"] });
    const first = await h.clock.run(
      (async () => {
        for await (const e of handle) return e;
        return undefined;
      })(),
    );
    expect(first?.type).toBe(ExecEventType.Started);
    const result = await h.clock.run(handle.wait());
    expect(result).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      complete: true,
    });
    expect(await handle.wait()).toBe(result);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);
  });

  test("wait() without iterating returns the result and is repeatable", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["true"] });
    const result = await h.clock.run(handle.wait());
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(await handle.wait()).toBe(result);
  });

  test("overlapping wait() calls share one drain and keep the terminal result", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "a"));
      yield execMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["true"] });
    const [first, second] = await h.clock.run(
      Promise.all([handle.wait(), handle.wait()]),
    );
    expect(first.kind).toBe(ExecResultKind.Exited);
    expect(second).toBe(first);
    expect(await handle.wait()).toBe(first);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("wait() during an unfinished iteration keeps the result that iteration reaches", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "a"));
      yield execMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["true"] });
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();
    expect(events.length).toBeLessThanOrEqual(2);
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(await handle.wait()).toBe(result);
  });

  describe("the first pending iterator read while wait() overlaps", () => {
    const exited: ExecResult = {
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      signal: undefined,
      timedOut: false,
      complete: true,
    };

    /**
     * Starts the exec at creation (`startNow`) on a stream that holds its first
     * event, queues the iterator read and then wait() while the stream is held,
     * then releases the event. Returns what the iterator's first read received and
     * what every wait() returned.
     */
    async function overlap() {
      const { gate, open } = openGate();
      const generator = (async function* () {
        await gate;
        yield {
          value: {
            type: ExecEventType.Started,
            execId: "e",
          } as ExecStreamEvent,
          peer: false,
        };
        return { value: exited, peer: false };
      })();
      const handle = new ExecHandle(
        "e",
        generator,
        {} as DataPathSelector,
        undefined,
        true,
      );
      const iterator = handle[Symbol.asyncIterator]();
      // The iterator read is pending first; wait() starts while it is pending.
      const first = iterator.next();
      const waited = handle.wait();
      await settle();
      open();
      const firstRead = await first;
      const result = await waited;
      return { handle, firstRead, result };
    }

    test("the iterator read queued before wait() receives Started, and every wait() returns the same result", async () => {
      const { handle, firstRead, result } = await overlap();
      expect(firstRead.done).toBe(false);
      expect(firstRead.value).toMatchObject({
        type: ExecEventType.Started,
        execId: "e",
      });
      expect(result).toBe(exited);
      expect(await handle.wait()).toBe(result);
      expect(await handle.wait()).toBe(result);
    });
  });

  test("reports a command that could not start, a timeout and a sandbox end as distinct results", async () => {
    const h = setup();
    let n = 0;
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      n++;
      if (n === 1) {
        yield execMsg({
          case: "failed",
          value: { reason: 1, message: "no such program" },
        });
      } else if (n === 2) {
        yield execMsg(ev.started());
        yield execMsg(ev.exited(143, true));
      } else {
        yield execMsg(ev.started());
        yield execMsg({
          case: "sandboxEnded",
          value: { reason: SandboxEndReason.MAX_TTL_EXPIRED },
        });
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const failed = await h.clock.run(
      sandbox.exec({ command: ["nope"] }).wait(),
    );
    const timedOut = await h.clock.run(
      sandbox.exec({ command: ["sleep", "100"], timeoutMs: 1500 }).wait(),
    );
    const ended = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(failed.kind).toBe(ExecResultKind.Failed);
    expect(timedOut).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 143n,
      timedOut: true,
    });
    expect(ended).toMatchObject({
      kind: ExecResultKind.SandboxEnded,
      reason: SandboxEndReason.MAX_TTL_EXPIRED,
    });
    const timeout = (h.api.callsOf("Exec")[1]!.request as any).timeout;
    expect(timeout.seconds).toBe(1n);
    expect(timeout.nanos).toBe(500_000_000);
  });

  test.each(["rejection", "response"])(
    "ends a pre-header caller abort before the late fetch %s",
    async (lateSettlement) => {
      const pending = Promise.withResolvers<Response>();
      let request: RequestInit | undefined;
      const h = setup({
        fetch: (input, init): Promise<Response> => {
          if (String(input).endsWith("/Exec")) {
            request = init;
            return pending.promise;
          }
          return h.api.fetch(input, init);
        },
      });
      const abort = new AbortController();
      const reason = new Error("caller stopped before headers");
      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: abort.signal })
        .wait();
      await h.clock.settle();
      expect(request?.signal?.aborted).toBe(false);
      expect(new Headers(request?.headers).has(ACTIVITY_HEADER)).toBe(false);

      abort.abort(reason);
      await expect(h.clock.run(outcome)).rejects.toBe(reason);
      expect(request?.signal?.reason).toBe(reason);

      if (lateSettlement === "rejection") {
        pending.reject(new Error("late fetch failure"));
      } else {
        const canceled = Promise.withResolvers<void>();
        const response = new Response(
          new ReadableStream({
            cancel() {
              canceled.resolve();
              return Promise.reject(new Error("cleanup failed"));
            },
          }),
        );
        pending.resolve(response);
        await canceled.promise;
      }
      await h.clock.settle();
      expect(h.api.calls.map((call) => call.method)).toEqual([
        "AuthorizeRelay",
      ]);
    },
  );

  test("recovers from a stream idle before headers", async () => {
    let requestSignal: AbortSignal | null | undefined;
    const h = setup({
      fetch: (input, init): Promise<Response> => {
        if (String(input).endsWith("/Exec")) {
          requestSignal = init?.signal;
          return new Promise<Response>(() => {});
        }
        return h.api.fetch(input, init);
      },
    });
    h.api.stream(RelayService, "AttachExec", function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.exited(0));
    });

    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"] })
      .wait();
    await h.clock.advance(Timing.streamIdleMs - 1);
    expect(requestSignal?.aborted).toBe(false);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);

    await expect(h.clock.run(outcome)).resolves.toMatchObject({
      kind: ExecResultKind.Exited,
    });
    expect(requestSignal?.aborted).toBe(true);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
  });

  test("uses one grant per operation and a new salt for each operation", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["a"] }).wait());
    await h.clock.run(sandbox.exec({ command: ["a"] }).wait());
    const auths = h.api.callsOf("AuthorizeRelay").map((c) => c.request as any);
    const execs = h.api.callsOf("Exec");
    expect(auths).toHaveLength(2);
    expect(auths[0].operationId).not.toBe(auths[1].operationId);
    expect(execs.map((c) => c.headers.get("ownsand-relay-grant-id"))).toEqual([
      "grant-1",
      "grant-2",
    ]);
    const salts = execs.map((c) =>
      Buffer.from((c.request as any).bindingSalt).toString("hex"),
    );
    expect(salts[0]).not.toBe(salts[1]);
  });

  test("rotates a silent exec without limit and renews the grant at each rotation 14 minutes after authorization", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      for (let i = 0; i < 13; i++) {
        yield new Sleep(MIN);
        yield execMsg(ev.keepalive());
      }
      yield new Sleep(MIN);
      // OK end without a final event: a rotation.
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      if (call.index < 3) {
        // A silent command: keepalives every minute, then the control plane
        // ends the stream at its 14-minute limit with OK.
        for (let i = 0; i < 13; i++) {
          yield new Sleep(MIN);
          yield attachMsg(ev.keepalive());
        }
        yield new Sleep(55_000);
        return;
      }
      yield attachMsg(ev.stdout(0, "done"));
      yield attachMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const handle = sandbox.exec({ command: ["sleep", "3600"] });
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();

    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThan(55 * MIN);
    expect(events.filter((e) => e.type === ExecEventType.Started)).toHaveLength(
      1,
    );
    expect(stdoutText(events)).toBe("done");
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(4);
    const auths = h.api.callsOf("AuthorizeRelay").map((c) => c.request as any);
    // One authorization and one renewal per rotation, each replacing the
    // previous grant, all for the same operation with the same digest.
    expect(auths).toHaveLength(5);
    expect(auths.map((a) => a.replacesGrantId)).toEqual([
      undefined,
      "grant-1",
      "grant-2",
      "grant-3",
      "grant-4",
    ]);
    for (const a of auths) {
      expect(a.operationKind).toBe(RelayOperationKind.EXEC);
      expect(Buffer.from(a.requestDigest)).toEqual(
        Buffer.from(auths[0].requestDigest),
      );
    }
    const attach = h.api.callsOf("AttachExec").map((c) => c.request as any);
    expect(attach.every((a) => a.stdoutOffset === 0n)).toBe(true);
  });

  test("renews from expires_in on the monotonic clock even when the server wall clock is far off", async () => {
    const h = setup();
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => ({
      grantId: `grant-${call.index + 1}`,
      // A server clock 10 hours ahead of the caller's virtual wall clock.
      // The harness clock, not the host clock, is the caller's wall clock, so
      // the skew does not depend on the date the test runs on.
      expireTime: {
        seconds: BigInt(Math.floor(h.clock.wallNow() / 1000) + 36_000),
      },
      expiresIn: { seconds: 900n },
    }));
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      for (let i = 0; i < 5; i++) {
        yield new Sleep(MIN);
        yield execMsg(ev.keepalive());
      }
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    // At the rotation 5 minutes after authorization, the grant has 10
    // minutes left, which is less than the 14.5 minutes a new stream needs.
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
  });

  test("never runs the command again: continues with AttachExec from the delivered offsets after an interruption", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "abc"));
      yield execMsg(ev.stderr(0, "e"));
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (req) {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      // The agent repeats one byte that the caller already has.
      yield attachMsg(ev.stdout(Number(req.stdoutOffset) - 1, "cdef"));
      yield attachMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const events = await h.clock.run(collect(handle));
    expect(stdoutText(events)).toBe("abcdef");
    expect(events.filter((e) => e.type === ExecEventType.Started)).toHaveLength(
      1,
    );
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    const attach = h.api.callsOf("AttachExec")[0]!.request as any;
    expect(attach.stdoutOffset).toBe(3n);
    expect(attach.stderrOffset).toBe(1n);
    // Recovery discards the grant and renews it with replaces_grant_id.
    const auths = h.api.callsOf("AuthorizeRelay").map((c) => c.request as any);
    expect(auths[1].replacesGrantId).toBe("grant-1");
    expect(
      h.api.callsOf("AttachExec")[0]!.headers.get("ownsand-relay-grant-id"),
    ).toBe("grant-2");
  });

  test("before started, tries AttachExec from zero first and resends the identical ExecRequest only on not_found", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        yield new Disconnect();
        return;
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    let attachAnsweredNotFound = 0;
    h.api.stream(RelayService, "AttachExec", async function* () {
      attachAnsweredNotFound += 1;
      throw new ConnectError("unknown exec", Code.NotFound);
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    // Other relay calls (authorization, state lookups) are filtered out
    // explicitly; the Exec/AttachExec order is the contract under test.
    const sequence = h.api.calls.filter(
      (c) => c.method === "Exec" || c.method === "AttachExec",
    );
    expect(sequence.map((c) => c.method)).toEqual([
      "Exec",
      "AttachExec",
      "Exec",
    ]);
    expect(attachAnsweredNotFound).toBe(1);
    const [firstExec, attachCall, secondExec] = sequence;
    expect(secondExec!.request).toEqual(firstExec!.request);
    const attach = attachCall!.request as any;
    expect(attach.stdoutOffset).toBe(0n);
    expect(attach.stderrOffset).toBe(0n);
  });

  test("ends with an unknown outcome when AttachExec returns not_found after started", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("gone", Code.NotFound);
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error).toBeInstanceOf(DataPathError);
    expect(error.outcomeUnknown).toBe(true);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("hides accepted, keepalive and a repeated started after an AttachExec continuation", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.keepalive());
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.keepalive());
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.exited(0));
    });
    const events = await h.clock.run(
      collect(h.client.sandbox(SANDBOX).exec({ command: ["x"] })),
    );
    expect(events.map((e) => e.type)).toEqual([ExecEventType.Started]);
  });

  test("reports a truncation with the missing offsets and marks the result incomplete", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "ab"));
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.truncated(10, 0));
      yield attachMsg(ev.stdout(10, "kl"));
      yield attachMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();
    expect(events.map((e) => e.type)).toEqual([
      ExecEventType.Started,
      ExecEventType.Stdout,
      ExecEventType.OutputTruncated,
      ExecEventType.Stdout,
    ]);
    expect(events[2]).toEqual({
      type: ExecEventType.OutputTruncated,
      stdout: { start: 2n, end: 10n },
      stderr: undefined,
    });
    expect(result.complete).toBe(false);
  });

  for (const stream of ["stdout", "stderr"] as const) {
    const gap = {
      type: ExecEventType.OutputTruncated,
      stdout: stream === "stdout" ? { start: 0n, end: 2n } : undefined,
      stderr: stream === "stderr" ? { start: 0n, end: 2n } : undefined,
    };

    test(`rejects a read canceled after reporting a ${stream} gap`, async () => {
      const h = setup();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        yield execMsg(ev[stream](2, "x"));
        yield new Hang();
      });
      const caller = new AbortController();
      const handle = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: caller.signal });
      const iterator = handle[Symbol.asyncIterator]();
      expect(await h.clock.run(iterator.next())).toMatchObject({
        done: false,
        value: { type: ExecEventType.Started },
      });
      expect(await h.clock.run(iterator.next())).toEqual({
        done: false,
        value: gap,
      });

      const reason = new Error("caller canceled after the truncation event");
      caller.abort(reason);
      await h.clock.run(expect(iterator.next()).rejects.toBe(reason));
      await expect(handle.wait()).rejects.toBe(reason);
      expect(h.api.callsOf("AttachExec")).toHaveLength(0);
    });

    test(`delivers the retained ${stream} chunk once after reporting its gap`, async () => {
      const h = setup();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        yield execMsg(ev[stream](2, "x"));
        yield execMsg(ev.exited(0));
      });
      const handle = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: new AbortController().signal });
      const events = await h.clock.run(collect(handle));
      expect(events).toEqual([
        { type: ExecEventType.Started, execId: handle.execId },
        gap,
        {
          type:
            stream === "stdout" ? ExecEventType.Stdout : ExecEventType.Stderr,
          offset: 2n,
          data: new TextEncoder().encode("x"),
        },
      ]);
      expect(await handle.wait()).toMatchObject({
        kind: ExecResultKind.Exited,
        exitCode: 0n,
        complete: false,
      });
    });
  }

  test("an Exec stream that ends without accepted is a failure, not a rotation", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.keepalive());
      // OK end without `accepted`.
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.exited(0));
    });
    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    // A rotation continues at once; a failure waits one back-off delay.
    expect(h.clock.now()).toBe(backoffMs(0));
  });

  test("a continuation that ends without accepted at the window end is the reported failure", async () => {
    const h = setup();
    // Only the last attempt ends without `accepted`. The earlier ones
    // disconnect, so that an earlier failure cannot pass for the last one.
    const lastAttach = windowRetries() - 1;
    h.api.stream(RelayService, "Exec", async function* () {
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.keepalive());
      if (call.index !== lastAttach) {
        yield new Disconnect();
      }
      // Otherwise an OK end without `accepted`.
    });
    const started = h.clock.now();
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    // The operation ends with the failure of the last stream, not with a
    // helper error such as the virtual clock's deadlock.
    expectUnacceptedStreamEnd(error);
    // The Exec call and every AttachExec call fail; each failure but the
    // last one waits one back-off delay.
    const attaches = h.api.callsOf("AttachExec").length;
    expect(attaches).toBe(lastAttach + 1);
    expect(attaches).toBeGreaterThan(2);
    expectWindowExhausted(h.clock.now() - started, attaches);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("cancels an accepted stream that receives no byte for 90 seconds and continues", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "x"));
      yield new Hang();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThanOrEqual(90_000);
    expect(h.clock.now()).toBeLessThan(100_000);
    expect((h.api.callsOf("AttachExec")[0]!.request as any).stdoutOffset).toBe(
      1n,
    );
  });

  test("recovers from a second transport interruption within one recovery window", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      if (call.index === 0) {
        yield new Disconnect();
        return;
      }
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(3));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result).toMatchObject({ kind: ExecResultKind.Exited, exitCode: 3n });
    expect(h.api.callsOf("AttachExec")).toHaveLength(2);
  });

  describe("a recovery continuation that the agent does not accept", () => {
    const failFirstExec = (h: ReturnType<typeof setup>) =>
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        yield new Disconnect();
      });

    test.each(["Exec", "AttachExec"])(
      "ends a recovering %s that is accepted at expiry before timer dispatch",
      async (method) => {
        let jump = 0;
        const h = setup((clock) => ({
          clock: {
            now: () => clock.now() + jump,
            wallNow: () => clock.wallNow(),
            sleep: (ms, signal) => clock.sleep(ms, signal),
          },
        }));
        const retryExec = method === "Exec";
        h.api.stream(RelayService, "Exec", async function* (_req, call) {
          if (call.index === 0) {
            if (!retryExec) {
              yield execMsg(ev.accepted());
              yield execMsg(ev.started());
            }
            yield new Disconnect();
            return;
          }
          jump = MIN - h.clock.now();
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        h.api.stream(RelayService, "AttachExec", async function* () {
          if (retryExec)
            throw new ConnectError("no exec record", Code.NotFound);
          jump = MIN - h.clock.now();
          yield attachMsg(ev.accepted());
          yield attachMsg(ev.exited(0));
        });

        const error = await h.clock
          .run(
            h.client
              .sandbox(SANDBOX)
              .exec({ command: ["x"] })
              .wait(),
          )
          .catch((error: unknown) => error);
        expect(error).toBeInstanceOf(AcceptanceDeadlineError);
        expect(error).toMatchObject({ code: Code.Unavailable });
        expect(h.api.callsOf("Exec")).toHaveLength(retryExec ? 2 : 1);
        expect(h.api.callsOf("AttachExec")).toHaveLength(1);
        expect(h.clock.now()).toBeLessThan(MIN);
      },
    );

    test("ends at the acceptance deadline while waiting for headers", async () => {
      let requestSignal: AbortSignal | null | undefined;
      let attempts = 0;
      const h = setup({
        fetch: (input, init): Promise<Response> => {
          if (String(input).endsWith("/AttachExec")) {
            attempts++;
            requestSignal = init?.signal;
            return new Promise<Response>(() => {});
          }
          return h.api.fetch(input, init);
        },
      });
      failFirstExec(h);

      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait();
      await expect(h.clock.run(outcome)).rejects.toBeInstanceOf(
        AcceptanceDeadlineError,
      );
      expect(h.clock.now()).toBe(Timing.recoveryWindowMs);
      expect(requestSignal?.aborted).toBe(true);
      expect(attempts).toBe(1);
    });

    test("ends at the remaining window while only keepalives arrive", async () => {
      const h = setup();
      failFirstExec(h);
      let continuation: AbortSignal | undefined;
      h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
        continuation = call.signal;
        // A keepalive every 10 seconds, never `accepted`, never idle for 90.
        for (;;) {
          yield attachMsg(ev.keepalive());
          yield new Sleep(10_000);
        }
      });
      const error = await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expect(error).toBeInstanceOf(AcceptanceDeadlineError);
      expect(error.code).toBe(Code.Unavailable);
      // The window started at the failure at 0 s; the budget ends at 60 s.
      expect(h.clock.now()).toBeGreaterThanOrEqual(MIN);
      expect(h.clock.now()).toBeLessThan(MIN + 1_000);
      expect(h.api.callsOf("AttachExec")).toHaveLength(1);
      expect(continuation?.aborted).toBe(true);
    });

    test("ends at the remaining window while no frame arrives", async () => {
      const h = setup();
      failFirstExec(h);
      h.api.stream(RelayService, "AttachExec", async function* () {
        yield new Hang();
      });
      const error = await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expect(error).toBeInstanceOf(AcceptanceDeadlineError);
      // Before the fix, the 90-second idle watcher ended this stream.
      expect(h.clock.now()).toBeGreaterThanOrEqual(MIN);
      expect(h.clock.now()).toBeLessThan(MIN + 1_000);
      expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    });

    test("keeps running past the window when accepted arrives in time", async () => {
      const h = setup();
      failFirstExec(h);
      h.api.stream(RelayService, "AttachExec", async function* () {
        yield new Sleep(30_000);
        yield attachMsg(ev.accepted());
        // Silent for longer than the window, with keepalives.
        for (let i = 0; i < 12; i++) {
          yield new Sleep(10_000);
          yield attachMsg(ev.keepalive());
        }
        yield attachMsg(ev.exited(0));
      });
      const result = await h.clock.run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      );
      expect(result.kind).toBe(ExecResultKind.Exited);
      expect(h.clock.now()).toBeGreaterThan(MIN + 30_000);
    });

    test("does not bound the first attempt outside recovery", async () => {
      const h = setup();
      h.api.stream(RelayService, "Exec", async function* () {
        for (let i = 0; i < 9; i++) {
          yield execMsg(ev.keepalive());
          yield new Sleep(10_000);
        }
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });
      const result = await h.clock.run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      );
      expect(result.kind).toBe(ExecResultKind.Exited);
      expect(h.clock.now()).toBeGreaterThanOrEqual(90_000);
    });
  });

  test("an accepted continuation pauses the recovery clock and only data resets it", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.accepted());
      if (call.index < 2) {
        // Accepted, open for 50 seconds with keepalives, then interrupted
        // without data.
        for (let i = 0; i < 5; i++) {
          yield new Sleep(10_000);
          yield attachMsg(ev.keepalive());
        }
        yield new Disconnect();
        return;
      }
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    // More than 100 seconds passed, but the open accepted continuations do
    // not count toward the 60-second window.
    expect(h.clock.now()).toBeGreaterThan(100_000);
    expect(result.kind).toBe(ExecResultKind.Exited);
  });

  test("fresh output from an accepted continuation resets the recovery window", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      if (call.index === 0) {
        // 30 seconds of the 60-second window pass before the first
        // continuation is accepted. Then it delivers one fresh byte and drops.
        yield new Sleep(30_000);
        yield attachMsg(ev.accepted());
        yield attachMsg(ev.stdout(0, "a"));
        yield new Disconnect();
        return;
      }
      // Without a reset, 30 + 40 seconds would exceed the window. The fresh
      // byte of the first continuation starts a new window instead.
      yield new Sleep(40_000);
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    const attach = h.api.callsOf("AttachExec");
    expect(attach).toHaveLength(2);
    expect((attach[0]!.request as any).stdoutOffset).toBe(0n);
    expect((attach[1]!.request as any).stdoutOffset).toBe(1n);
    expect(stdoutText(events)).toBe("a");
    expect(result).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
    });
  });

  test("two accepted continuations that disconnect at the same offset end the operation within the window", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.accepted());
      yield new Disconnect(
        attemptDisconnectMessage(`AttachExec ${call.index}`),
      );
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    // The operation ends with the last transport interruption, not with a
    // helper error such as the virtual clock's deadlock.
    const attaches = h.api.callsOf("AttachExec").length;
    expectTransportInterruption(
      error,
      attemptDisconnectMessage(`AttachExec ${attaches - 1}`),
    );
    // The Exec call and every AttachExec call end in a disconnect; each
    // failure but the last one waits one back-off delay.
    expect(attaches).toBeGreaterThanOrEqual(2);
    expectWindowExhausted(h.clock.now(), attaches);
  });

  test("waits for a paused sandbox that resumes after 90 seconds before started", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        yield new Disconnect();
        return;
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("no exec record", Code.NotFound);
    });
    h.state.value = SandboxState.PAUSED;
    setTimeoutVirtual(h, 90_000, () => {
      h.state.value = SandboxState.RUNNING;
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThanOrEqual(90_000);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test("an existing exec whose AttachExec returns paused resumes after more than 60 seconds", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "a"));
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.accepted());
      if (call.index === 0) {
        yield attachMsg(ev.paused());
        return;
      }
      yield attachMsg(ev.stdout(1, "b"));
      yield attachMsg(ev.exited(0));
    });
    h.state.value = SandboxState.PAUSED;
    setTimeoutVirtual(h, 150_000, () => {
      h.state.value = SandboxState.RUNNING;
    });
    const events = await h.clock.run(
      collect(h.client.sandbox(SANDBOX).exec({ command: ["x"] })),
    );
    expect(stdoutText(events)).toBe("ab");
    expect(h.clock.now()).toBeGreaterThan(150_000);
  });

  test("rejects a missing sandbox after an exec reports paused", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.paused());
    });
    h.api.unary(SandboxService, "GetSandbox", (req, call) =>
      call.index === 0
        ? {}
        : {
            sandbox: { sandboxId: req.sandboxId, state: SandboxState.RUNNING },
          },
    );
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const error = await h.clock.run(handle.wait()).catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandError);
    expect(error.message).toBe("the response carried no sandbox");
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);
  });

  test("ends with the sandbox end reason when a paused sandbox ends", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.paused());
    });
    h.state.value = SandboxState.DELETED;
    h.api.unary(SandboxService, "GetSandbox", () => ({
      sandbox: {
        sandboxId: SANDBOX,
        state: SandboxState.DELETED,
        endReason: SandboxEndReason.IDLE_TTL_EXPIRED,
      },
    }));
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result).toMatchObject({
      kind: ExecResultKind.SandboxEnded,
      reason: SandboxEndReason.IDLE_TTL_EXPIRED,
    });
  });

  test("retries a stream rejected at agent capacity, also twice, within the window", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index < 2) {
        throw ownsandError(Code.ResourceExhausted, "agent stream capacity");
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      if (call.index < 1) {
        throw ownsandError(Code.ResourceExhausted, "agent stream capacity");
      }
      throw new ConnectError("no exec", Code.NotFound);
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    // A rejection at capacity says nothing about the grant: one
    // authorization, and the same grant ID in the header of every call.
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
    const calls = [...h.api.callsOf("Exec"), ...h.api.callsOf("AttachExec")];
    expect(calls.length).toBeGreaterThanOrEqual(4);
    for (const call of calls) {
      expect(call.headers.get("ownsand-relay-grant-id")).toBe("grant-1");
    }
  });

  test("renews the grant with replaces_grant_id after an unavailable stream", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        throw ownsandError(Code.Unavailable, "agent unreachable");
      }
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("no exec", Code.NotFound);
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    const auths = h.api.callsOf("AuthorizeRelay").map((c) => c.request as any);
    expect(auths).toHaveLength(2);
    expect(auths[1].replacesGrantId).toBe("grant-1");
  });

  test.each([
    { phase: "initial authorization", authCalls: 1, execCalls: 0 },
    { phase: "renewal in recovery", authCalls: 2, execCalls: 1 },
  ])(
    "rejects a missing grant ID during $phase",
    async ({ authCalls, execCalls }) => {
      const h = setup();
      h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => ({
        grantId: call.index + 1 === authCalls ? "" : "grant-1",
        expiresIn: { seconds: 900n },
      }));
      h.api.stream(RelayService, "Exec", async function* () {
        throw ownsandError(Code.Unavailable, "agent unreachable");
      });

      await expect(
        h.clock.run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        ),
      ).rejects.toMatchObject({
        code: Code.Internal,
        rawMessage: "AuthorizeRelay response is missing a relay grant ID",
      });
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(authCalls);
      expect(h.api.callsOf("Exec")).toHaveLength(execCalls);
      expect(h.api.callsOf("AttachExec")).toHaveLength(0);
    },
  );

  test("keeps the previous grant ID after a malformed renewal", async () => {
    const h = setup();
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => ({
      grantId: call.index === 1 ? "" : `grant-${call.index}`,
      expiresIn: { seconds: 900n },
    }));
    const ids = new UuidV7Generator();
    const keeper = new GrantKeeper(
      {
        clock: h.clock,
        ids,
        dataPath: h.client.dataPath,
        apiOrigin: h.client.origin,
        relayFor: () => h.client.relay,
        sandboxes: h.client.sandboxes,
        activity: new ActivityRegistry(),
        logger: undefined,
        organizationId: ORG,
        sandboxId: SANDBOX,
      },
      RelayOperationKind.EXEC,
      ids.next(),
      undefined,
    );
    const acquire = () =>
      h.clock.run(keeper.acquire(RelayCallKind.ServerStream, undefined));

    const { id: previousId } = await acquire();
    keeper.discard();
    await expect(acquire()).rejects.toMatchObject({ code: Code.Internal });
    await expect(acquire()).resolves.toMatchObject({ id: "grant-2" });

    const auths = h.api.callsOf("AuthorizeRelay");
    expect(auths).toHaveLength(3);
    expect(auths[1]?.request).toMatchObject({ replacesGrantId: previousId });
    expect(auths[2]?.request).toMatchObject({ replacesGrantId: previousId });
  });

  test("waits at least the retry delay after AuthorizeRelay fails with resource_exhausted", async () => {
    const h = setup();
    const times: number[] = [];
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => {
      times.push(h.clock.now());
      if (call.index === 0) {
        throw ownsandError(Code.ResourceExhausted, "grant limit", {
          retryAfterMs: 20_000,
        });
      }
      return { grantId: "g", expiresIn: { seconds: 900n } };
    });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    const auths = h.api.callsOf("AuthorizeRelay").map((c) => c.request as any);
    expect(times[1]! - times[0]!).toBeGreaterThanOrEqual(20_000);
    expect(auths[1].authorizationId).toBe(auths[0].authorizationId);
  });

  test("retries a lost AuthorizeRelay response with the same authorization_id", async () => {
    const h = setup();
    const issued: string[] = [];
    h.api.unary(DataPathService, "AuthorizeRelay", (req, call) => {
      issued.push(req.authorizationId);
      if (call.index === 0) {
        // The control plane created the grant but the response was lost.
        throw new LostResponse();
      }
      return { grantId: "grant-a", expiresIn: { seconds: 900n } };
    });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(issued).toHaveLength(2);
    expect(issued[0]).toBe(issued[1]);
  });

  test.each([59_999, 60_000, 60_001])(
    "checks the authorization deadline when a grant arrives at %i ms before timer dispatch",
    async (replyAt) => {
      let now = 0;
      const logs: LogRecord[] = [];
      const h = setup((clock) => ({
        clock: {
          now: () => now,
          wallNow: () => clock.wallNow(),
          sleep: (ms, signal) => clock.sleep(ms, signal),
        },
        logger: (record) => logs.push(record),
      }));
      h.api.unary(DataPathService, "AuthorizeRelay", () => {
        // Advance monotonic time while the virtual timer remains pending.
        now = replyAt;
        return { grantId: "grant", expiresIn: { seconds: 900n } };
      });
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });

      const caller = new AbortController();
      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: caller.signal })
        .wait();

      if (replyAt < 60_000) {
        await expect(outcome).resolves.toMatchObject({
          kind: ExecResultKind.Exited,
        });
        const calls = h.api.callsOf("Exec");
        expect(calls).toHaveLength(1);
        expect(calls[0]!.headers.get("ownsand-relay-grant-id")).toBe("grant");
      } else {
        const error = await outcome.catch((error: unknown) => error);
        expect(error).toBeInstanceOf(DataPathError);
        expect(error).toMatchObject({
          message: "AuthorizeRelay got no response within the window",
          code: Code.Unavailable,
          outcomeUnknown: false,
        });
        expect(h.api.callsOf("Exec")).toHaveLength(0);
      }
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(
        logs.filter((record) => record.event === LogEvent.RelayGrant),
      ).toHaveLength(replyAt < 60_000 ? 1 : 0);
      expect(h.clock.now()).toBe(0);
    },
  );

  test.each([
    { replyAt: 59_999, code: Code.PermissionDenied, deadline: false },
    { replyAt: 60_000, code: Code.PermissionDenied, deadline: true },
    { replyAt: 60_001, code: Code.PermissionDenied, deadline: true },
    { replyAt: 60_000, code: Code.Unavailable, deadline: true },
    { replyAt: 60_001, code: Code.Unavailable, deadline: true },
  ])(
    "checks the authorization deadline when a $code error arrives at $replyAt ms before timer dispatch",
    async ({ replyAt, code, deadline }) => {
      let now = 0;
      const h = setup((clock) => ({
        clock: {
          now: () => now,
          wallNow: () => clock.wallNow(),
          sleep: (ms, signal) => clock.sleep(ms, signal),
        },
      }));
      h.api.unary(DataPathService, "AuthorizeRelay", () => {
        // Advance monotonic time while the virtual timer remains pending.
        now = replyAt;
        throw ownsandError(code, "late reply");
      });
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });

      const error = await h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait()
        .catch((error: unknown) => error);

      if (deadline) {
        expect(error).toBeInstanceOf(DataPathError);
        expect(error).toMatchObject({
          message: "AuthorizeRelay got no response within the window",
          code: Code.Unavailable,
          outcomeUnknown: false,
        });
      } else {
        // A terminal reply before the cutoff keeps its own code.
        expect(error).toBeInstanceOf(ConnectError);
        expect(error).not.toBeInstanceOf(DataPathError);
        expect((error as ConnectError).code).toBe(code);
      }
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(h.api.callsOf("Exec")).toHaveLength(0);
      expect(h.clock.now()).toBe(0);
    },
  );

  test("keeps the caller's cancellation over the deadline for a late error reply", async () => {
    let now = 0;
    const h = setup((clock) => ({
      clock: {
        now: () => now,
        wallNow: () => clock.wallNow(),
        sleep: (ms, signal) => clock.sleep(ms, signal),
      },
    }));
    const caller = new AbortController();
    h.api.unary(DataPathService, "AuthorizeRelay", () => {
      now = 60_001;
      caller.abort(new Error("caller cancelled"));
      throw ownsandError(Code.PermissionDenied, "late reply");
    });
    const error = await h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: caller.signal })
      .wait()
      .catch((error: unknown) => error);
    expect(error).not.toBeInstanceOf(DataPathError);
    expect(error).not.toMatchObject({
      message: "AuthorizeRelay got no response within the window",
    });
    expect(h.api.callsOf("Exec")).toHaveLength(0);
  });

  describe("a stalled AuthorizeRelay call", () => {
    /** A response that never arrives; the fake aborts it with its signal. */
    const stall = () => new Promise<never>(() => {});

    test("ends the operation with a DataPathError at the end of its own 60-second window, also without a signal", async () => {
      const h = setup();
      h.api.unary(DataPathService, "AuthorizeRelay", stall);
      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait()
        .catch((e) => e);
      let settled = false;
      outcome.then(() => (settled = true));
      await h.clock.advance(60_000 - 1);
      expect(settled).toBe(false);
      await h.clock.advance(1);
      const error = await outcome;
      expect(error).toBeInstanceOf(DataPathError);
      expect(error.code).toBe(Code.Unavailable);
      expect(error.outcomeUnknown).toBe(false);
      expect(h.clock.now()).toBe(60_000);
      // The deadline is not retried and sends no Connect timeout.
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(h.api.calls[0]!.headers.get("connect-timeout-ms")).toBeNull();
      expect(h.api.callsOf("Exec")).toHaveLength(0);
    });

    test("ends initial authorization while fetch still waits for headers", async () => {
      let requestSignal: AbortSignal | null | undefined;
      let attempts = 0;
      const h = setup({
        fetch: (input, init): Promise<Response> => {
          if (String(input).endsWith("/AuthorizeRelay")) {
            attempts++;
            requestSignal = init?.signal;
            return new Promise<Response>(() => {});
          }
          return h.api.fetch(input, init);
        },
      });

      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait();
      await expect(h.clock.run(outcome)).rejects.toMatchObject({
        code: Code.Unavailable,
        message: "AuthorizeRelay got no response within the window",
        outcomeUnknown: false,
      });
      expect(h.clock.now()).toBe(Timing.recoveryWindowMs);
      expect(requestSignal?.aborted).toBe(true);
      expect(attempts).toBe(1);
      expect(h.api.calls).toHaveLength(0);
    });

    test("ends a recovering operation with a DataPathError when the recovery window ends", async () => {
      const h = setup();
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        yield new Sleep(10_000);
        yield new Disconnect();
      });
      h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) =>
        call.index === 0
          ? { grantId: "g", expiresIn: { seconds: 900n } }
          : stall(),
      );
      const error = await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expect(error).toBeInstanceOf(DataPathError);
      expect(error.code).toBe(Code.Unavailable);
      // The window starts at the interruption (10 s) and lasts 60 s.
      expect(h.clock.now()).toBe(70_000);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
    });

    test("ends with the caller's abort error when the caller cancels first", async () => {
      const h = setup();
      h.api.unary(DataPathService, "AuthorizeRelay", stall);
      const abort = new AbortController();
      const reason = new Error("caller gave up");
      const outcome = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: abort.signal })
        .wait()
        .catch((e) => e);
      await h.clock.advance(10_000);
      abort.abort(reason);
      const error = await outcome;
      expect(error).toBe(reason);
      expect(h.clock.now()).toBe(10_000);
    });

    test("uses a grant that arrives within the window", async () => {
      const h = setup();
      h.api.unary(DataPathService, "AuthorizeRelay", async () => {
        await h.clock.sleep(5_000);
        return { grantId: "late", expiresIn: { seconds: 900n } };
      });
      h.api.stream(RelayService, "Exec", async function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });
      const result = await h.clock.run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      );
      expect(result.kind).toBe(ExecResultKind.Exited);
      expect(h.clock.now()).toBe(5_000);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(
        h.api.callsOf("Exec")[0]!.headers.get("ownsand-relay-grant-id"),
      ).toBe("late");
    });

    test("ends with the last error when an attempt fails as the window ends", async () => {
      const h = setup();
      h.api.unary(DataPathService, "AuthorizeRelay", async () => {
        // The response arrives with an error just before the window ends.
        await h.clock.sleep(59_900);
        throw ownsandError(Code.Unavailable, "sandbox unreachable");
      });
      const error = await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Unavailable);
      expect(h.clock.now()).toBe(59_900);
    });
  });

  test("retries a lost renewal response with the same authorization_id and replaces_grant_id", async () => {
    const h = setup();
    const requests: any[] = [];
    // Models the server: it installs the grant for an authorization id once and
    // replays that grant for an identical retry, even when the first response
    // was lost on the way back.
    const installed = new Map<string, string>();
    const replacements: { authorizationId: string; grantId: string }[] = [];
    const results: string[] = [];
    h.api.unary(DataPathService, "AuthorizeRelay", (req, call) => {
      requests.push(req);
      let grantId = installed.get(req.authorizationId);
      if (grantId === undefined) {
        grantId = `grant-${installed.size}`;
        installed.set(req.authorizationId, grantId);
        if (req.replacesGrantId !== undefined) {
          replacements.push({ authorizationId: req.authorizationId, grantId });
        }
      }
      // The renewal is installed before its response is lost.
      if (call.index === 1) {
        throw new LostResponse();
      }
      results.push(grantId);
      return { grantId, expiresIn: { seconds: 900n } };
    });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      for (let i = 0; i < 13; i++) {
        yield new Sleep(MIN);
        yield execMsg(ev.keepalive());
      }
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(requests).toHaveLength(3);
    expect(requests[2].authorizationId).toBe(requests[1].authorizationId);
    expect(requests[2].replacesGrantId).toBe("grant-0");
    expect(requests[1].replacesGrantId).toBe("grant-0");
    // Exactly one replacement was installed for the renewal authorization id,
    // and the retry returned that recorded grant.
    expect(replacements).toEqual([
      { authorizationId: requests[1].authorizationId, grantId: "grant-1" },
    ]);
    expect(results).toEqual(["grant-0", "grant-1"]);
    // Every later call carries the replacement grant.
    const attaches = h.api.callsOf("AttachExec");
    expect(attaches.length).toBeGreaterThan(0);
    for (const attach of attaches) {
      expect(attach.headers.get("ownsand-relay-grant-id")).toBe("grant-1");
    }
  });

  test.each([
    ["AGENT_CHANNEL_LOST", SessionEndReason.AGENT_CHANNEL_LOST],
    ["GRANT_INVALID", SessionEndReason.GRANT_INVALID],
    ["GRANT_REPLACED", SessionEndReason.GRANT_REPLACED],
  ])("recovers with back-off after %s", async (_name, reason) => {
    const h = setup();
    // Record the virtual time of every AuthorizeRelay attempt. This replaces
    // the harness handler and keeps its behavior: one grant per authorization.
    const attemptTimes: number[] = [];
    const grantByAuthorization = new Map<string, string>();
    h.api.unary(DataPathService, "AuthorizeRelay", (req) => {
      attemptTimes.push(h.clock.now());
      let grant = grantByAuthorization.get(req.authorizationId);
      if (grant === undefined) {
        grant = `grant-${grantByAuthorization.size + 1}`;
        grantByAuthorization.set(req.authorizationId, grant);
      }
      return {
        grantId: grant,
        expiresIn: { seconds: 900n },
        expireTime: { seconds: 0n },
      };
    });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      throw ownsandError(Code.Unavailable, "session ended", {
        sessionEndReason: reason,
      });
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      if (call.index < 3) {
        throw ownsandError(Code.Unavailable, "no relay connection");
      }
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(5);
    // The recovery back-off starts at 250 ms and doubles up to 5 s.
    expect(attemptTimes).toHaveLength(5);
    const gaps = attemptTimes.slice(1).map((at, i) => at - attemptTimes[i]);
    expect(gaps).toEqual([250, 500, 1000, 2000]);
  });

  test("backs off an AuthorizeRelay retry from 250 ms up to 5 s", async () => {
    const h = setup();
    const attemptTimes: number[] = [];
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => {
      attemptTimes.push(h.clock.now());
      if (call.index < 6) {
        throw ownsandError(Code.Unavailable, "sandbox unreachable");
      }
      return { grantId: "g", expiresIn: { seconds: 900n } };
    });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    const gaps = attemptTimes.slice(1).map((at, i) => at - attemptTimes[i]!);
    expect(gaps).toEqual([250, 500, 1000, 2000, 4000, 5000]);
  });

  test("keeps retrying while the sandbox is UNREACHABLE during a control plane deployment, then gives up after 60 seconds", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    let reachableAt = 40_000;
    const attemptTimes: number[] = [];
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => {
      attemptTimes.push(h.clock.now());
      if (call.index > 0 && h.clock.now() < reachableAt) {
        throw ownsandError(Code.Unavailable, "sandbox unreachable");
      }
      return { grantId: `g${call.index}`, expiresIn: { seconds: 900n } };
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThanOrEqual(40_000);
    // Recovery needs several back-offs past 30 s: attempts at 33 s and 38 s
    // still fail and the one at 43 s is the first to succeed.
    expect(attemptTimes.filter((at) => at > 30_000)).toEqual([
      33_000, 38_000, 43_000,
    ]);
    expect(h.clock.now()).toBe(43_000);

    const h2 = setup();
    h2.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    reachableAt = Number.POSITIVE_INFINITY;
    const denyTimes: number[] = [];
    h2.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => {
      if (call.index > 0) {
        denyTimes.push(h2.clock.now());
        throw ownsandError(
          Code.Unavailable,
          `sandbox unreachable (attempt ${call.index})`,
        );
      }
      return { grantId: "g", expiresIn: { seconds: 900n } };
    });
    const error = await h2.clock
      .run(
        h2.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.Unavailable);
    expect(error.rawMessage).toBe(
      `sandbox unreachable (attempt ${denyTimes.length})`,
    );
    // Back-off: 250 ms doubling to a 5 s cap. The last attempt is the one
    // after which less than one more back-off (5 s) fits in the 60 s window,
    // so the retry stops there and rethrows that attempt's Unavailable error.
    expect(denyTimes).toEqual([
      250, 500, 1000, 2000, 4000, 8000, 13_000, 18_000, 23_000, 28_000, 33_000,
      38_000, 43_000, 48_000, 53_000, 58_000,
    ]);
    expect(h2.clock.now()).toBe(58_000);
    expect(h2.clock.now()).toBeGreaterThanOrEqual(60_000 - 5000);
    expect(h2.clock.now()).toBeLessThanOrEqual(60_000);
  });

  test("ends at once when the credential was revoked", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Disconnect();
    });
    h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => {
      if (call.index > 0) {
        throw new ConnectError("api key revoked", Code.Unauthenticated);
      }
      return { grantId: "g", expiresIn: { seconds: 900n } };
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error.code).toBe(Code.Unauthenticated);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
  });

  test("an explicit aborted status with an ErrorDetail is terminal; without one it is an interruption", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (_req, call) {
      if (call.index === 0) {
        throw new ConnectError("connection closed", Code.Aborted);
      }
      throw ownsandError(Code.Aborted, "explicit");
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      throw new ConnectError("no exec", Code.NotFound);
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error.code).toBe(Code.Aborted);
    expect(h.api.callsOf("Exec")).toHaveLength(2);
  });

  test.each([
    [
      "a missing end-of-stream message",
      true,
      { delayMs: 250, authorizationCount: 2, grantId: "grant-2" },
    ],
    [
      "a clean end-of-stream message",
      false,
      { delayMs: 0, authorizationCount: 1, grantId: "grant-1" },
    ],
  ])("continues an Exec stream after %s", async (_name, truncate, expected) => {
    const h = setup();
    let execEndedAt = Number.NaN;
    let attachStartedAt = Number.NaN;
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      execEndedAt = h.clock.now();
      if (truncate) yield new Eof();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      attachStartedAt = h.clock.now();
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );

    expect(result).toMatchObject({ kind: ExecResultKind.Exited, exitCode: 0n });
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    const attaches = h.api.callsOf("AttachExec");
    expect(attaches).toHaveLength(1);
    const authorizations = h.api.callsOf("AuthorizeRelay");
    expect({
      delayMs: attachStartedAt - execEndedAt,
      authorizationCount: authorizations.length,
      grantId: attaches[0]?.headers.get("ownsand-relay-grant-id"),
    }).toEqual(expected);
    if (truncate) {
      expect(authorizations[1]?.request).toMatchObject({
        replacesGrantId: "grant-1",
      });
    }
  });

  test("continues an Exec stream after the body ends inside an envelope header", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.stdout(0, "abc"));
      // The body ends after three bytes of the next envelope header, without
      // an end-of-stream message.
      yield new Truncate(execMsg(ev.stdout(3, "def")), 3);
    });
    h.api.stream(RelayService, "AttachExec", async function* (req) {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.stdout(Number(req.stdoutOffset), "def"));
      yield attachMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const events = await h.clock.run(collect(handle));
    const result = await handle.wait();
    expect(stdoutText(events)).toBe("abcdef");
    expect(result).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
    });
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    const attaches = h.api.callsOf("AttachExec");
    expect(attaches).toHaveLength(1);
    expect((attaches[0]!.request as AttachExecRequest).stdoutOffset).toBe(3n);
    expect(attaches[0]!.headers.get("ownsand-relay-grant-id")).toBe("grant-2");
    const authorizations = h.api
      .callsOf("AuthorizeRelay")
      .map((call) => call.request as AuthorizeRelayRequest);
    expect(authorizations).toHaveLength(2);
    expect(authorizations[1]!.replacesGrantId).toBe("grant-1");
  });

  test("attaches to an exec it did not start with an ATTACH_EXEC grant without a digest", async () => {
    const h = setup();
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.stdout(5, "tail"));
      yield attachMsg(ev.exited(0));
    });
    const execId = "0192f4b6-8000-7000-8000-000000000001";
    const events = await h.clock.run(
      collect(
        h.client.sandbox(SANDBOX).attachExec(execId, { stdoutOffset: 5n }),
      ),
    );
    expect(stdoutText(events)).toBe("tail");
    const auth = h.api.callsOf("AuthorizeRelay")[0]!.request as any;
    expect(auth.operationKind).toBe(RelayOperationKind.ATTACH_EXEC);
    expect(auth.operationId).toBe(execId);
    expect(auth.requestDigest).toHaveLength(0);
  });

  test.each([
    ["an empty exec ID", "", {}, "exec_id", "is required"],
    [
      "a malformed exec ID",
      "not-a-uuid",
      {},
      "exec_id",
      "must be a canonical UUID v7",
    ],
    [
      "a UUID v4",
      "0192f4b6-8000-4000-8000-000000000001",
      {},
      "exec_id",
      "must be a canonical UUID v7",
    ],
    [
      "an uppercase exec ID",
      "0192F4B6-8000-7000-8000-00000000000A",
      {},
      "exec_id",
      "must be a canonical lowercase UUID v7",
    ],
    [
      "a negative stdout offset",
      "0192f4b6-8000-7000-8000-000000000001",
      { stdoutOffset: -1n },
      "stdout_offset",
      "must not be negative",
    ],
    [
      "a negative stderr offset",
      "0192f4b6-8000-7000-8000-000000000001",
      { stderrOffset: -1n },
      "stderr_offset",
      "must not be negative",
    ],
    [
      "two negative offsets (stdout is reported first)",
      "0192f4b6-8000-7000-8000-000000000001",
      { stdoutOffset: -1n, stderrOffset: -1n },
      "stdout_offset",
      "must not be negative",
    ],
    [
      "a bad exec ID and a negative offset (the exec ID is reported first)",
      "x",
      { stdoutOffset: -1n },
      "exec_id",
      "must be a canonical UUID v7",
    ],
  ])(
    "rejects %s in attachExec synchronously before any request",
    (_name, execId, options, field, rule) => {
      const h = setup();
      let error: unknown;
      try {
        h.client.sandbox(SANDBOX).attachExec(execId, options);
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(OwnSandValidationError);
      expect((error as OwnSandValidationError).field).toBe(field);
      expect((error as OwnSandValidationError).message).toContain(rule);
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test("attaches with offset zero explicitly and with large offsets", async () => {
    const h = setup();
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    await h.clock.run(
      collect(
        h.client
          .sandbox(SANDBOX)
          .attachExec("0192f4b6-8000-7000-8000-000000000001", {
            stdoutOffset: 0n,
            stderrOffset: 2n ** 40n,
          }),
      ),
    );
    const req = h.api.callsOf("AttachExec")[0]!.request as any;
    expect(req.stdoutOffset).toBe(0n);
    expect(req.stderrOffset).toBe(2n ** 40n);
  });

  test("recovers 11 interrupted operations of one principal at once", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Sleep(1000);
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      if (call.index < 11) {
        throw ownsandError(Code.Unavailable, "control plane restarting");
      }
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const results = await h.clock.run(
      Promise.all(
        Array.from({ length: 11 }, () =>
          sandbox.exec({ command: ["x"] }).wait(),
        ),
      ),
    );
    expect(results.every((r) => r.kind === ExecResultKind.Exited)).toBe(true);
    expect(h.api.callsOf("Exec")).toHaveLength(11);
  });

  test("continues a silent exec late after more than 14 minutes and an interruption", async () => {
    const h = setup();
    function* silentMinutes(minutes: number, msg: typeof execMsg) {
      for (let i = 0; i < minutes; i++) {
        yield new Sleep(MIN);
        yield msg(ev.keepalive());
      }
    }
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield* silentMinutes(13, execMsg);
      yield new Disconnect();
    });
    h.api.stream(RelayService, "AttachExec", async function* (_req, call) {
      yield attachMsg(ev.accepted());
      if (call.index === 0) {
        yield* silentMinutes(13, attachMsg);
        return;
      }
      yield attachMsg(ev.exited(0));
    });
    const result = await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.clock.now()).toBeGreaterThan(26 * MIN);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(2);
  });

  test("validates the exec request before sending it", async () => {
    const h = setup();
    const sandbox = h.client.sandbox(SANDBOX);
    expect(() => sandbox.exec({ command: [] })).toThrow("command");
    expect(() =>
      sandbox.exec({ command: ["x", "y".repeat(300 * 1024)] }),
    ).toThrow("command");
    expect(() => sandbox.exec({ command: ["x"], timeoutMs: -1 })).toThrow(
      "timeout",
    );
    expect(() => sandbox.exec({ command: ["x"], timeoutMs: 1e-7 })).toThrow(
      "timeout",
    );
    expect(h.api.calls).toHaveLength(0);
  });

  test.each([
    ["a leading hole", () => new Array<string>(1), "needs a program"],
    [
      "a hole after a valid program",
      () => {
        const command = ["x"];
        command.length = 2;
        return command;
      },
      "elements must be strings",
    ],
    [
      "a non-string element",
      () => ["x", 1 as unknown as string],
      "elements must be strings",
    ],
  ])(
    "rejects %s in a command synchronously with a validation error and no request",
    (_name, makeCommand, rule) => {
      const h = setup();
      const command = makeCommand();
      let error: unknown;
      try {
        h.client.sandbox(SANDBOX).exec({ command });
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(OwnSandValidationError);
      expect((error as OwnSandValidationError).field).toBe("command");
      expect((error as OwnSandValidationError).message).toContain(rule);
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test("rejects a timeout above the protobuf Duration maximum before sending", async () => {
    const h = setup();
    const sandbox = h.client.sandbox(SANDBOX);
    // 315576000000 seconds is the longest protobuf Duration.
    for (const timeoutMs of [315_576_000_001_000, 3.2e14, 1e300]) {
      expect(() => sandbox.exec({ command: ["x"], timeoutMs })).toThrow(
        "is not a valid duration",
      );
    }
    expect(h.api.calls).toHaveLength(0);
  });

  test("accepts a timeout of exactly the protobuf Duration maximum", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(
      sandbox.exec({ command: ["x"], timeoutMs: 315_576_000_000_000 }).wait(),
    );
    const timeout = (h.api.callsOf("Exec")[0]!.request as any).timeout;
    expect(timeout.seconds).toBe(315_576_000_000n);
    expect(timeout.nanos).toBe(0);
  });

  test("accepts a timeout within the last second of the protobuf Duration maximum", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(
      sandbox.exec({ command: ["x"], timeoutMs: 315_576_000_000_500 }).wait(),
    );
    const timeout = (h.api.callsOf("Exec")[0]!.request as any).timeout;
    expect(timeout.seconds).toBe(315_576_000_000n);
    expect(timeout.nanos).toBe(500_000_000);
  });

  test("sends a fractional millisecond timeout at nanosecond precision", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(
      sandbox.exec({ command: ["x"], timeoutMs: 1500.5 }).wait(),
    );
    const timeout = (h.api.callsOf("Exec")[0]!.request as any).timeout;
    expect(timeout.seconds).toBe(1n);
    expect(timeout.nanos).toBe(500_000_000 + 500_000);
  });
});

/** Wraps a clock and counts the sleeps that have not settled yet. */
function countingClock(inner: VirtualClock): Clock & { pending: () => number } {
  let pending = 0;
  return {
    now: () => inner.now(),
    wallNow: () => inner.wallNow(),
    pending: () => pending,
    sleep(ms, signal) {
      pending++;
      return inner.sleep(ms, signal).finally(() => {
        pending--;
      });
    },
  };
}

/**
 * A clock that can hold back the rejection of an aborted sleep. The stream
 * watcher sleeps on the clock and the stream cleanup awaits it, so holding the
 * rejection gates the cleanup that runs after the terminal event.
 */
function cleanupGatedClock(inner: VirtualClock) {
  let gate: Promise<void> | undefined;
  const clock: Clock = {
    now: () => inner.now(),
    wallNow: () => inner.wallNow(),
    async sleep(ms, signal) {
      try {
        await inner.sleep(ms, signal);
      } catch (error) {
        await gate;
        throw error;
      }
    },
  };
  return {
    clock,
    /** Holds back aborted sleeps until the returned function is called. */
    hold(): () => void {
      const { promise, resolve } = Promise.withResolvers<void>();
      gate = promise;
      return resolve;
    },
  };
}

describe("a relay exec result that arrives during terminal cleanup", () => {
  const execId = "0192f4b6-8000-7000-8000-000000000001";

  function start(operation: "exec" | "attachExec") {
    let gated!: ReturnType<typeof cleanupGatedClock>;
    const h = setup((clock) => {
      gated = cleanupGatedClock(clock);
      return { clock: gated.clock };
    });
    if (operation === "exec") {
      h.api.stream(RelayService, "Exec", function* (req) {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started(req.execId));
        yield execMsg(ev.exited(0));
      });
    } else {
      h.api.stream(RelayService, "AttachExec", function* () {
        yield attachMsg(ev.accepted());
        yield attachMsg(ev.started(execId));
        yield attachMsg(ev.exited(0));
      });
    }
    const caller = new AbortController();
    const handle =
      operation === "exec"
        ? h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"], signal: caller.signal })
        : h.client
            .sandbox(SANDBOX)
            .attachExec(execId, { signal: caller.signal });
    return { h, gated, caller, handle };
  }

  for (const operation of ["exec", "attachExec"] as const) {
    test(`rejects a pending ${operation} wait() canceled during the cleanup with the abort reason`, async () => {
      const { h, gated, caller, handle } = start(operation);
      const release = gated.hold();
      await h.clock.settle();
      const reason = new Error("caller canceled during the cleanup");
      const waited = handle.wait().then(
        (value) => ({ value }),
        (error: unknown) => ({ error }),
      );
      await h.clock.settle();
      caller.abort(reason);
      release();
      expect(await h.clock.run(waited)).toEqual({ error: reason });
      // The failure is final: a later wait() reports the same reason.
      await expect(handle.wait()).rejects.toBe(reason);
    });

    test(`returns the ${operation} result when the cleanup completes without cancellation`, async () => {
      const { h, gated, handle } = start(operation);
      const release = gated.hold();
      await h.clock.settle();
      const waited = handle.wait();
      await h.clock.settle();
      release();
      expect(await h.clock.run(waited)).toMatchObject({
        kind: ExecResultKind.Exited,
        exitCode: 0n,
      });
    });

    test(`keeps the ${operation} result that a wait() delivered before the cancellation`, async () => {
      const { h, caller, handle } = start(operation);
      await h.clock.settle();
      const result = await h.clock.run(handle.wait());
      expect(result).toMatchObject({
        kind: ExecResultKind.Exited,
        exitCode: 0n,
      });
      caller.abort(new Error("caller canceled after the result"));
      expect(await handle.wait()).toBe(result);
    });
  }
});

describe("exec handle iteration that ends early", () => {
  /** Yields one stdout chunk and then hangs, like an agent that went silent. */
  function silentAfterFirstChunk(h: ReturnType<typeof setup>) {
    const seen: { signal?: AbortSignal } = {};
    h.api.stream(RelayService, "Exec", async function* (req, call) {
      seen.signal = call.signal;
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.stdout(0, "a"));
      yield new Hang();
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.stdout(1, "b"));
      yield attachMsg(ev.exited(0));
    });
    return seen;
  }

  for (const how of ["break", "throw"] as const) {
    test(`aborts the call after the idle limit and leaves no timer or listener after a ${how} in the loop`, async () => {
      let counted: ReturnType<typeof countingClock> | undefined;
      const h = setup((clock) => {
        counted = countingClock(clock);
        return { clock: counted };
      });
      const seen = silentAfterFirstChunk(h);
      const caller = new AbortController();
      const listenersBefore = getEventListeners(caller.signal, "abort").length;
      const handle = h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"], signal: caller.signal });
      await h.clock.run(
        (async () => {
          try {
            for await (const e of handle) {
              if (e.type !== ExecEventType.Stdout) continue;
              if (how === "break") break;
              throw new Error("boom");
            }
          } catch (error) {
            expect((error as Error).message).toBe("boom");
          }
        })(),
      );
      // Not idle yet: the event was released at 0 ms.
      await h.clock.advance(Timing.streamIdleMs - 1_000);
      expect(seen.signal?.aborted).toBe(false);
      await h.clock.advance(2_000);
      expect(seen.signal?.aborted).toBe(true);
      expect(counted!.pending()).toBe(0);
      expect(getEventListeners(caller.signal, "abort")).toHaveLength(
        listenersBefore,
      );
    });
  }

  test("break followed by an immediate wait() resumes the same stream", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", async function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.stdout(0, "a"));
      yield execMsg(ev.stdout(1, "b"));
      yield execMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    await h.clock.run(
      (async () => {
        for await (const e of handle) {
          if (e.type === ExecEventType.Stdout) break;
        }
      })(),
    );
    const result = await h.clock.run(handle.wait());
    expect(result).toMatchObject({ kind: ExecResultKind.Exited, exitCode: 0n });
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);
  });

  test("wait() after the idle limit released the stream continues with AttachExec from the delivered offsets", async () => {
    const h = setup();
    const seen = silentAfterFirstChunk(h);
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    await h.clock.run(
      (async () => {
        for await (const e of handle) {
          if (e.type === ExecEventType.Stdout) break;
        }
      })(),
    );
    await h.clock.advance(Timing.streamIdleMs + 1_000);
    expect(seen.signal?.aborted).toBe(true);
    const result = await h.clock.run(handle.wait());
    expect(result).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      complete: true,
    });
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(1);
    const attach = h.api.callsOf("AttachExec")[0]!.request as any;
    expect(attach.stdoutOffset).toBe(1n);
    expect(attach.stderrOffset).toBe(0n);
  });

  test("wait() shortly before the idle limit does not postpone the cutoff and continues with AttachExec", async () => {
    const h = setup();
    const seen = silentAfterFirstChunk(h);
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    await h.clock.run(
      (async () => {
        for await (const e of handle) {
          if (e.type === ExecEventType.Stdout) break;
        }
      })(),
    );
    await h.clock.advance(Timing.streamIdleMs - 1_000);
    expect(seen.signal?.aborted).toBe(false);
    const waiting = handle.wait();
    await h.clock.advance(999);
    expect(seen.signal?.aborted).toBe(false);
    await h.clock.advance(1);
    // The cutoff stays at the idle limit after the release (not 179 s).
    expect(seen.signal?.aborted).toBe(true);
    expect(await h.clock.run(waiting)).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
      complete: true,
    });
    const attach = h.api.callsOf("AttachExec")[0]!.request as any;
    expect(attach.stdoutOffset).toBe(1n);
    expect(attach.stderrOffset).toBe(0n);
  });

  test("the caller aborting its own signal after a break ends the watcher and leaves no timer", async () => {
    let counted: ReturnType<typeof countingClock> | undefined;
    const h = setup((clock) => {
      counted = countingClock(clock);
      return { clock: counted };
    });
    const seen = silentAfterFirstChunk(h);
    const caller = new AbortController();
    const listenersBefore = getEventListeners(caller.signal, "abort").length;
    const handle = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: caller.signal });
    await h.clock.run(
      (async () => {
        for await (const e of handle) {
          if (e.type === ExecEventType.Stdout) break;
        }
      })(),
    );
    expect(counted!.pending()).toBeGreaterThan(0);
    caller.abort(new Error("caller stop"));
    await h.clock.settle();
    expect(seen.signal?.aborted).toBe(true);
    expect(counted!.pending()).toBe(0);
    expect(getEventListeners(caller.signal, "abort")).toHaveLength(
      listenersBefore,
    );
  });

  test("a consumer that still holds an event keeps the idle clock paused", async () => {
    const h = setup();
    const seen = silentAfterFirstChunk(h);
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
    const iterator = handle[Symbol.asyncIterator]();
    await h.clock.run(
      (async () => {
        for (;;) {
          const next = await iterator.next();
          if (next.done) {
            throw new Error("Exec ended before the first stdout event");
          }
          if (next.value.type === ExecEventType.Stdout) return;
        }
      })(),
    );
    await h.clock.advance(10 * Timing.streamIdleMs);
    expect(seen.signal?.aborted).toBe(false);
    await iterator.return(undefined);
    await h.clock.advance(Timing.streamIdleMs + 1_000);
    expect(seen.signal?.aborted).toBe(true);
  });
});

describe("an exec attempt that the idle limit cancelled", () => {
  /**
   * A relay exec that delivers one output byte. Then the monotonic reading
   * passes the idle cutoff, without the virtual timers, and the stream still
   * produces `late`: a terminal frame or, when empty, its clean end.
   */
  function lateSetup(late: Parameters<typeof execMsg>[0][]) {
    const skew = { ms: 0 };
    const h = setup((clock) => ({
      clock: {
        now: () => clock.now() + skew.ms,
        wallNow: () => clock.wallNow(),
        sleep: (ms, signal) => clock.sleep(ms, signal),
      },
    }));
    h.api.stream(RelayService, "Exec", async function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.stdout(0, "a"));
      // The SDK waits for the next frame when the cutoff passes.
      yield new Sleep(1);
      skew.ms = Timing.streamIdleMs;
      yield* late.map(execMsg);
    });
    h.api.stream(RelayService, "AttachExec", async function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.stdout(1, "b"));
      yield attachMsg(ev.exited(0));
    });
    return h;
  }

  test.each([
    { name: "a late terminal frame", late: [ev.exited(7)] },
    { name: "a late output frame", late: [ev.stdout(1, "x")] },
    { name: "a clean end", late: [] },
  ])(
    "$name is not used; AttachExec continues from the delivered offsets",
    async ({ late }) => {
      const h = lateSetup(late);
      const handle = h.client.sandbox(SANDBOX).exec({ command: ["x"] });
      const events = await h.clock.run(collect(handle));
      expect(stdoutText(events)).toBe("ab");
      expect(await handle.wait()).toMatchObject({
        kind: ExecResultKind.Exited,
        exitCode: 0n,
        complete: true,
      });
      const attaches = h.api.callsOf("AttachExec");
      expect(attaches).toHaveLength(1);
      expect(attaches[0]!.request).toMatchObject({
        stdoutOffset: 1n,
        stderrOffset: 0n,
      });
      // The stalled attempt is a recovery failure and not a rotation, so the
      // grant is renewed.
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
    },
  );
});

describe("a pending accessToken callback", () => {
  /** A token source whose promise the test settles by hand. */
  function deferredToken() {
    const { promise, resolve } = Promise.withResolvers<string>();
    let calls = 0;
    return {
      accessToken: () => {
        calls++;
        return promise;
      },
      resolve,
      calls: () => calls,
    };
  }

  function relayHarness(accessToken: () => string | Promise<string>) {
    // setup() spreads these options after apiKey, so clear the API key.
    const h = setup({ apiKey: undefined, accessToken });
    h.api.stream(RelayService, "Exec", async function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    return h;
  }

  test("ends the operation with the caller's abort reason without waiting for the callback", async () => {
    const token = deferredToken();
    const h = relayHarness(token.accessToken);
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: caller.signal })
      .wait()
      .catch((e) => e);
    await h.clock.advance(10_000);
    expect(token.calls()).toBe(1);
    caller.abort(reason);
    // The callback is still pending: the abort alone ends the operation.
    expect(await outcome).toBe(reason);
    expect(h.clock.now()).toBe(10_000);
    expect(h.api.calls).toHaveLength(0);
  });

  test("ends the operation with the existing deadline error and sends no request when the 60-second window ends", async () => {
    const token = deferredToken();
    const h = relayHarness(token.accessToken);
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"] })
      .wait()
      .catch((e) => e);
    let settled = false;
    outcome.then(() => (settled = true));
    await h.clock.advance(60_000 - 1);
    expect(settled).toBe(false);
    await h.clock.advance(1);
    const error = await outcome;
    expect(error).toBeInstanceOf(DataPathError);
    expect(error.code).toBe(Code.Unavailable);
    expect(h.clock.now()).toBe(60_000);
    expect(h.api.calls).toHaveLength(0);
    // A token that arrives after the deadline starts no request.
    token.resolve("late-token");
    await h.clock.settle();
    expect(h.api.calls).toHaveLength(0);
  });

  test("starts no request when the callback resolves after the caller aborted", async () => {
    const token = deferredToken();
    const h = relayHarness(token.accessToken);
    const caller = new AbortController();
    const reason = new Error("caller gave up");
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"], signal: caller.signal })
      .wait()
      .catch((e) => e);
    await h.clock.advance(1_000);
    caller.abort(reason);
    expect(await outcome).toBe(reason);
    token.resolve("late-token");
    await h.clock.settle();
    expect(h.api.calls).toHaveLength(0);
  });

  test("uses a token that resolves within the window as the bearer secret", async () => {
    const token = deferredToken();
    const h = relayHarness(token.accessToken);
    const outcome = h.client
      .sandbox(SANDBOX)
      .exec({ command: ["x"] })
      .wait();
    await h.clock.advance(5_000);
    expect(h.api.calls).toHaveLength(0);
    token.resolve("good-token");
    const result = await h.clock.run(outcome);
    expect(result.kind).toBe(ExecResultKind.Exited);
    const [auth] = h.api.callsOf("AuthorizeRelay");
    const [exec] = h.api.callsOf("Exec");
    expect(auth!.headers.get("authorization")).toBe("Bearer good-token");
    expect(exec!.headers.get("authorization")).toBe("Bearer good-token");
    expect(token.calls()).toBe(2);
  });
});

/** Runs fn after ms of virtual time. */
function setTimeoutVirtual(
  h: { clock: { sleep(ms: number): Promise<void> } },
  ms: number,
  fn: () => void,
): void {
  void h.clock.sleep(ms).then(fn);
}
