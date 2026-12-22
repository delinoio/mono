// SPDX-License-Identifier: Apache-2.0
import { getEventListeners } from "node:events";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import { ErrorDetailSchema } from "@delino/ownsand-protos/v1/common_pb";
import {
  ExecResponseSchema,
  RelayService,
} from "@delino/ownsand-protos/v1/relay_pb";
import {
  GetSandboxRequestSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  Disconnect,
  Eof,
  FakeApi,
  Hang,
  LostResponse,
  ownsandError,
  Sleep,
  Trickle,
} from "./fake-api.ts";
import { ev, execMsg, setup } from "./harness.ts";
import { VirtualClock } from "./virtual-clock.ts";
import { retryAfterMs } from "../errors.ts";

const EXEC_URL = `https://ownsand.api.test/${RelayService.typeName}/Exec`;
// One enveloped, empty request message.
const REQUEST_BODY = new Uint8Array([0, 0, 0, 0, 0]);
const GET_SANDBOX_URL = `https://ownsand.api.test/${SandboxService.typeName}/GetSandbox`;

/** Calls GetSandbox with an empty request, a valid empty message. */
function getSandbox({ api }: { api: FakeApi }, signal?: AbortSignal) {
  return api.fetch(GET_SANDBOX_URL, {
    method: "POST",
    headers: { "content-type": "application/proto" },
    body: new Uint8Array(0),
    signal,
  });
}

/** Starts the Exec stream with an optional signal. */
function openExec(h: ReturnType<typeof setup>, signal?: AbortSignal) {
  return h.api.fetch(EXEC_URL, {
    method: "POST",
    headers: { "content-type": "application/connect+proto" },
    body: REQUEST_BODY,
    signal,
  });
}

type Read = {
  at: number;
  flags: number | undefined;
  /** The Exec event case carried by the envelope payload, if any. */
  event: string | undefined;
};

/** Starts the Exec stream and returns a reader plus its abort controller. */
async function open(h: ReturnType<typeof setup>) {
  const controller = new AbortController();
  const response = await openExec(h, controller.signal);
  const reader = response.body!.getReader();
  const readFrame = async (): Promise<Read> => {
    const { value, done } = await reader.read();
    if (done) {
      return { at: h.clock.now(), flags: undefined, event: undefined };
    }
    const response = fromBinary(ExecResponseSchema, value!.subarray(5));
    return {
      at: h.clock.now(),
      flags: value![0],
      event: response.event?.event.case,
    };
  };
  const readEndStream = async () => {
    const { value } = await reader.read();
    if (!value) {
      throw new Error("Expected an end-of-stream envelope");
    }
    const payload = value.subarray(5);
    expect(value[0]).toBe(2);
    const header = new DataView(
      value.buffer,
      value.byteOffset,
      value.byteLength,
    );
    expect(header.getUint32(1)).toBe(payload.byteLength);
    return {
      at: h.clock.now(),
      payload: JSON.parse(new TextDecoder().decode(payload)) as unknown,
    };
  };
  return { controller, reader, readFrame, readEndStream };
}

describe("FakeApi unary errors", () => {
  const cases: [Code, number, string][] = [
    [Code.Canceled, 499, "canceled"],
    [Code.Unknown, 500, "unknown"],
    [Code.InvalidArgument, 400, "invalid_argument"],
    [Code.DeadlineExceeded, 504, "deadline_exceeded"],
    [Code.NotFound, 404, "not_found"],
    [Code.AlreadyExists, 409, "already_exists"],
    [Code.PermissionDenied, 403, "permission_denied"],
    [Code.ResourceExhausted, 429, "resource_exhausted"],
    [Code.FailedPrecondition, 400, "failed_precondition"],
    [Code.Aborted, 409, "aborted"],
    [Code.OutOfRange, 400, "out_of_range"],
    [Code.Unimplemented, 501, "unimplemented"],
    [Code.Internal, 500, "internal"],
    [Code.Unavailable, 503, "unavailable"],
    [Code.DataLoss, 500, "data_loss"],
    [Code.Unauthenticated, 401, "unauthenticated"],
  ];

  test.each(cases)(
    "maps Connect error code %s to HTTP %s with wire name %s",
    async (code, status, wireName) => {
      const api = new FakeApi(new VirtualClock());
      api.unary(SandboxService, "GetSandbox", () => {
        throw new ConnectError("fixture error", code);
      });

      const response = await getSandbox({ api });

      expect(response.status).toBe(status);
      expect(await response.json()).toEqual({
        code: wireName,
        message: "fixture error",
      });
    },
  );

  test("returns HTTP 501 for a unary route without a fixture handler", async () => {
    const api = new FakeApi(new VirtualClock());

    const response = await getSandbox({ api });

    expect(response.status).toBe(501);
    expect(await response.json()).toMatchObject({ code: "unimplemented" });
  });

  test("encodes a signed retry duration with matching signs", () => {
    const error = ownsandError(Code.ResourceExhausted, "retry", {
      retryAfterMs: -1500,
    });
    expect(error.findDetails(ErrorDetailSchema)[0]?.retryAfter).toMatchObject({
      seconds: -1n,
      nanos: -500_000_000,
    });
    expect(retryAfterMs(error)).toBe(-1500);
  });

  test("rounds a retry delay to the nearest millisecond", () => {
    const error = new ConnectError("retry", Code.ResourceExhausted, undefined, [
      {
        desc: ErrorDetailSchema,
        value: { retryAfter: { seconds: 1n, nanos: 999_600_000 } },
      },
    ]);
    expect(retryAfterMs(error)).toBe(2000);
    expect(retryAfterMs(new ConnectError("no delay"))).toBe(0);
  });

  test("preserves the encoded OwnSand error detail", async () => {
    const api = new FakeApi(new VirtualClock());
    api.unary(SandboxService, "GetSandbox", () => {
      throw ownsandError(Code.Aborted, "retry", { retryAfterMs: 1250 });
    });

    const response = await getSandbox({ api });
    const body = await response.json();

    expect(response.status).toBe(409);
    expect(body).toEqual({
      code: "aborted",
      message: "retry",
      details: [
        { type: ErrorDetailSchema.typeName, value: expect.any(String) },
      ],
    });
    expect(
      fromBinary(
        ErrorDetailSchema,
        Buffer.from(body.details[0].value, "base64"),
      ),
    ).toMatchObject({
      code: Code.Aborted,
      message: "retry",
      retryAfter: { seconds: 1n, nanos: 250_000_000 },
    });
  });
});

describe("VirtualClock", () => {
  test("preserves both overlapping advances without timers", async () => {
    const clock = new VirtualClock();

    const first = clock.advance(100).then(() => clock.now());
    const second = clock.advance(10).then(() => clock.now());

    expect(await Promise.all([first, second])).toEqual([100, 110]);
    expect(clock.now()).toBe(110);
  });

  test("fires timers in order during overlapping advances", async () => {
    const clock = new VirtualClock();
    const events: [string, number][] = [];
    const laterTimer = clock
      .sleep(50)
      .then(() => events.push(["timer", clock.now()]));
    const earlierTimer = clock
      .sleep(5)
      .then(() => events.push(["timer", clock.now()]));

    const first = clock
      .advance(10)
      .then(() => events.push(["advance", clock.now()]));
    const second = clock
      .advance(100)
      .then(() => events.push(["advance", clock.now()]));
    await Promise.all([laterTimer, earlierTimer, first, second]);

    expect(events).toEqual([
      ["timer", 5],
      ["advance", 10],
      ["timer", 50],
      ["advance", 110],
    ]);
    expect(clock.now()).toBe(110);
  });
});

describe("FakeApi stream scripts", () => {
  test("delivers the next message after consecutive Sleep steps", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      yield new Sleep(100);
      yield new Sleep(100);
      yield execMsg(ev.exited(0));
    });
    const { readFrame, readEndStream } = await open(h);

    const reads: Read[] = [];
    // accepted, started, then exited.
    for (let i = 0; i < 3; i++) {
      reads.push(await h.clock.run(readFrame()));
    }
    expect(reads.map((r) => r.flags)).toEqual([0, 0, 0]);
    expect(reads.map((r) => r.event)).toEqual([
      "accepted",
      "started",
      "exited",
    ]);
    expect(reads.map((r) => r.at)).toEqual([0, 0, 200]);
    expect(await h.clock.run(readEndStream())).toEqual({
      at: 200,
      payload: {},
    });
    expect(await h.clock.run(readFrame())).toMatchObject({
      flags: undefined,
    });
  });

  test("delivers the first message after consecutive Sleep steps", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(50);
      yield new Sleep(50);
      yield new Sleep(50);
      yield execMsg(ev.accepted());
    });
    const { readFrame } = await open(h);

    const first = await h.clock.run(readFrame());
    expect(first).toEqual({ at: 150, flags: 0, event: "accepted" });
  });

  test("keeps a single Sleep, Eof and Disconnect working", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(30);
      yield execMsg(ev.accepted());
      yield new Sleep(30);
      yield new Eof();
    });
    const eof = await open(h);
    expect(await h.clock.run(eof.readFrame())).toEqual({
      at: 30,
      flags: 0,
      event: "accepted",
    });
    expect(await h.clock.run(eof.readFrame())).toEqual({
      at: 60,
      flags: undefined,
      event: undefined,
    });

    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(10);
      yield new Sleep(10);
      yield new Disconnect();
    });
    const dropped = await open(h);
    await expect(h.clock.run(dropped.readFrame())).rejects.toThrow(
      "terminated",
    );
  });

  describe.each([
    ["EOF", Eof],
    ["disconnect", Disconnect],
  ] as const)("scripted %s", (_name, TerminalStep) => {
    async function expectTerminalRead(
      read: Promise<ReadableStreamReadResult<Uint8Array>>,
    ) {
      if (TerminalStep === Eof) {
        await expect(read).resolves.toEqual({ done: true, value: undefined });
      } else {
        await expect(read).rejects.toBeInstanceOf(TypeError);
        await expect(read).rejects.toMatchObject({
          message: "terminated: other side closed",
        });
      }
    }

    test("closes the script without advancing past the terminal step", async () => {
      const h = setup();
      let advancedScript = false;
      let cleanups = 0;
      h.api.stream(RelayService, "Exec", function* () {
        try {
          yield execMsg(ev.accepted());
          yield new TerminalStep();
          advancedScript = true;
        } finally {
          cleanups++;
        }
      });
      const { reader, readFrame } = await open(h);

      expect((await h.clock.run(readFrame())).flags).toBe(0);
      await expectTerminalRead(h.clock.run(reader.read()));
      await h.clock.settle();

      expect(advancedScript).toBe(false);
      expect(cleanups).toBe(1);
    });

    test.each([
      ["returns", false],
      ["throws", true],
    ] as const)(
      "ends the body before an async finalizer %s",
      async (_outcome, throws) => {
        const h = setup();
        const gate = Promise.withResolvers<void>();
        let advancedScript = false;
        let cleanups = 0;
        h.api.stream(RelayService, "Exec", async function* () {
          try {
            yield execMsg(ev.accepted());
            yield new TerminalStep();
            advancedScript = true;
          } finally {
            await gate.promise;
            cleanups++;
            if (throws) throw new Error("script cleanup failed");
          }
        });
        const unhandled: unknown[] = [];
        const onUnhandled = (reason: unknown) => unhandled.push(reason);
        process.on("unhandledRejection", onUnhandled);
        try {
          const { reader, readFrame } = await open(h);
          expect((await h.clock.run(readFrame())).flags).toBe(0);
          await expectTerminalRead(h.clock.run(reader.read()));
          expect(cleanups).toBe(0);

          gate.resolve();
          await h.clock.settle();

          expect(advancedScript).toBe(false);
          expect(cleanups).toBe(1);
          await expectTerminalRead(h.clock.run(reader.read()));
          expect(unhandled).toEqual([]);
        } finally {
          gate.resolve();
          process.off("unhandledRejection", onUnhandled);
        }
      },
    );
  });

  test("turns a script error after consecutive Sleep steps into an end-of-stream error", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(10);
      yield new Sleep(10);
      throw new Error("boom");
    });
    const { readEndStream } = await open(h);

    expect(await h.clock.run(readEndStream())).toEqual({
      at: 20,
      payload: { error: { code: "unknown", message: "boom" } },
    });
  });

  test("stops the sleep loop when the call is aborted during a Sleep", async () => {
    const h = setup();
    let reachedAfterSleeps = false;
    let cleanups = 0;
    h.api.stream(RelayService, "Exec", function* () {
      try {
        yield execMsg(ev.accepted());
        yield new Sleep(100);
        yield new Sleep(100);
        reachedAfterSleeps = true;
        yield execMsg(ev.exited(0));
      } finally {
        cleanups++;
      }
    });
    const { controller, readFrame } = await open(h);

    expect((await h.clock.run(readFrame())).flags).toBe(0);
    const pending = readFrame();
    pending.catch(() => {});
    await h.clock.advance(50);
    const reason = new Error("caller canceled");
    controller.abort(reason);
    // The pending read rejects with the abort reason instead of hanging.
    await expect(pending).rejects.toBe(reason);
    // The script must not run past the sleeps once the call is aborted.
    await h.clock.advance(1_000);
    expect(reachedAfterSleeps).toBe(false);
    expect(cleanups).toBe(1);
  });

  test("errors the body of an aborted Sleep for a later read too", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(100);
      yield execMsg(ev.accepted());
    });
    const { controller, reader, readFrame } = await open(h);

    const pending = readFrame();
    pending.catch(() => {});
    const reason = new Error("caller canceled");
    controller.abort(reason);
    await expect(pending).rejects.toBe(reason);
    await expect(reader.read()).rejects.toBe(reason);
  });

  test.each(["yields", "throws"] as const)(
    "rejects reads before a pending script %s",
    async (outcome) => {
      const h = setup();
      const entered = Promise.withResolvers<void>();
      const gate = Promise.withResolvers<void>();
      let cleanups = 0;
      let advancedScript = false;
      h.api.stream(RelayService, "Exec", async function* () {
        try {
          entered.resolve();
          await gate.promise;
          if (outcome === "throws") throw new Error("late script failure");
          yield execMsg(ev.accepted());
          advancedScript = true;
        } finally {
          cleanups++;
        }
      });
      const unhandled: unknown[] = [];
      const onUnhandled = (reason: unknown) => unhandled.push(reason);
      process.on("unhandledRejection", onUnhandled);
      try {
        const { controller, reader } = await open(h);
        const pending = reader.read();
        await h.clock.run(entered.promise);

        const reason = new Error("caller canceled");
        controller.abort(reason);

        await expect(h.clock.run(pending, 0)).rejects.toBe(reason);
        await expect(h.clock.run(reader.read(), 0)).rejects.toBe(reason);
        expect(cleanups).toBe(0);

        gate.resolve();
        await h.clock.settle();

        await expect(h.clock.run(reader.read(), 0)).rejects.toBe(reason);
        expect(advancedScript).toBe(false);
        expect(cleanups).toBe(1);
        expect(unhandled).toEqual([]);
      } finally {
        gate.resolve();
        await h.clock.settle();
        process.off("unhandledRejection", onUnhandled);
      }
    },
  );

  test.each(["yields", "throws", "throws during cleanup"] as const)(
    "settles reader cancel before a pending script %s",
    async (outcome) => {
      const h = setup();
      const entered = Promise.withResolvers<void>();
      const gate = Promise.withResolvers<void>();
      let cleanups = 0;
      let advancedScript = false;
      h.api.stream(RelayService, "Exec", async function* () {
        try {
          entered.resolve();
          await gate.promise;
          if (outcome === "throws") throw new Error("late script failure");
          yield execMsg(ev.accepted());
          advancedScript = true;
        } finally {
          cleanups++;
          if (outcome === "throws during cleanup") {
            throw new Error("script cleanup failed");
          }
        }
      });
      const unhandled: unknown[] = [];
      const onUnhandled = (reason: unknown) => unhandled.push(reason);
      process.on("unhandledRejection", onUnhandled);
      try {
        const { controller, reader } = await open(h);
        const pending = reader.read();
        await h.clock.run(entered.promise);

        await expect(h.clock.run(reader.cancel(), 0)).resolves.toBeUndefined();
        await expect(h.clock.run(pending, 0)).resolves.toEqual({
          done: true,
          value: undefined,
        });
        expect(cleanups).toBe(0);
        expect(controller.signal.aborted).toBe(false);

        gate.resolve();
        await h.clock.settle();

        expect(advancedScript).toBe(false);
        expect(cleanups).toBe(1);
        await expect(reader.read()).resolves.toEqual({
          done: true,
          value: undefined,
        });
        expect(unhandled).toEqual([]);
      } finally {
        gate.resolve();
        await h.clock.settle();
        process.off("unhandledRejection", onUnhandled);
      }
    },
  );

  test("writes the Connect end envelope when a pending script completes", async () => {
    const h = setup();
    const entered = Promise.withResolvers<void>();
    const gate = Promise.withResolvers<void>();
    h.api.stream(RelayService, "Exec", async function* () {
      entered.resolve();
      await gate.promise;
    });
    const { reader } = await open(h);
    const pending = reader.read();
    try {
      await h.clock.run(entered.promise);
    } finally {
      gate.resolve();
    }

    const { done, value } = await h.clock.run(pending);
    expect(done).toBe(false);
    expect(value?.[0]).toBe(2);
    expect(new TextDecoder().decode(value?.subarray(5))).toBe("{}");
    await expect(reader.read()).resolves.toEqual({
      done: true,
      value: undefined,
    });
  });

  test("stops the sleep loop when the reader cancels during a Sleep", async () => {
    const h = setup();
    let reachedAfterSleeps = false;
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(100);
      yield new Sleep(100);
      reachedAfterSleeps = true;
      yield execMsg(ev.accepted());
    });
    const { reader, readFrame } = await open(h);

    const pending = readFrame();
    await h.clock.advance(50);
    await reader.cancel();
    await h.clock.advance(1_000);
    expect(reachedAfterSleeps).toBe(false);
    await pending;
  });

  test("releases Hang when only the reader cancels", async () => {
    const h = setup();
    let enteredHang = false;
    let advancedScript = false;
    let cleanups = 0;
    h.api.stream(RelayService, "Exec", function* () {
      try {
        enteredHang = true;
        yield new Hang();
        advancedScript = true;
        yield execMsg(ev.accepted());
      } finally {
        cleanups++;
      }
    });
    const { controller, reader } = await open(h);
    const pending = reader.read();
    await h.clock.settle();
    expect(enteredHang).toBe(true);

    await reader.cancel();

    await expect(pending).resolves.toEqual({ done: true, value: undefined });
    expect(h.clock.now()).toBe(0);
    expect(controller.signal.aborted).toBe(false);
    expect(getEventListeners(controller.signal, "abort")).toHaveLength(0);
    expect(advancedScript).toBe(false);
    expect(cleanups).toBe(1);
  });

  test("aborts the handler's CallContext.signal when only the reader cancels", async () => {
    const h = setup();
    let entered = false;
    let observed: AbortSignal | undefined;
    let cleanups = 0;
    h.api.stream(RelayService, "Exec", async function* (_request, call) {
      observed = call.signal;
      try {
        entered = true;
        await new Promise<void>((resolve) => {
          call.signal.addEventListener("abort", () => resolve(), {
            once: true,
          });
        });
        yield execMsg(ev.accepted());
      } finally {
        cleanups++;
      }
    });
    const { controller, reader } = await open(h);
    const pending = reader.read();
    await h.clock.settle();
    expect(entered).toBe(true);
    expect(observed?.aborted).toBe(false);

    await reader.cancel();

    await expect(pending).resolves.toEqual({ done: true, value: undefined });
    expect(observed?.aborted).toBe(true);
    expect(controller.signal.aborted).toBe(false);
    expect(cleanups).toBe(1);
  });

  test("removes a Trickle delay when only the reader cancels", async () => {
    const h = setup();
    let advancedScript = false;
    let cleanups = 0;
    h.api.stream(RelayService, "Exec", function* () {
      try {
        yield new Trickle(execMsg(ev.accepted()), 3, 100);
        advancedScript = true;
        yield execMsg(ev.exited(0));
      } finally {
        cleanups++;
      }
    });
    const { controller, reader } = await open(h);
    expect((await reader.read()).done).toBe(false);
    const pending = reader.read();
    // A positive timer exists, but a zero budget keeps it from firing.
    await expect(h.clock.run(pending, 0)).rejects.toThrow("time limit reached");

    await reader.cancel();

    await expect(pending).resolves.toEqual({ done: true, value: undefined });
    await expect(h.clock.run(new Promise(() => {}), 0)).rejects.toThrow(
      "no timer is pending",
    );
    expect(h.clock.now()).toBe(0);
    expect(controller.signal.aborted).toBe(false);
    expect(getEventListeners(controller.signal, "abort")).toHaveLength(0);
    expect(cleanups).toBe(1);

    await h.clock.advance(500);
    await expect(reader.read()).resolves.toEqual({
      done: true,
      value: undefined,
    });
    expect(advancedScript).toBe(false);
    expect(cleanups).toBe(1);
  });

  test("rejects a read with the request's exact reason during a Trickle delay", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Trickle(execMsg(ev.accepted()), 3, 100);
    });
    const { controller, reader } = await open(h);
    expect((await reader.read()).done).toBe(false);
    const pending = reader.read();
    await expect(h.clock.run(pending, 0)).rejects.toThrow("time limit reached");
    const reason = new Error("caller canceled");

    controller.abort(reason);

    await expect(pending).rejects.toBe(reason);
    await expect(reader.read()).rejects.toBe(reason);
  });

  test.each([0, -1, -3, 1.5, 0.5, Number.NaN, Infinity, -Infinity, 2 ** 53])(
    "rejects the Trickle piece count %s before the stream starts",
    (pieces) => {
      expect(() => new Trickle(execMsg(ev.accepted()), pieces, 100)).toThrow(
        RangeError,
      );
      expect(() => new Trickle(execMsg(ev.accepted()), pieces, 100)).toThrow(
        "Trickle pieces must be a positive integer",
      );
    },
  );

  test("keeps the piece delays of a valid Trickle", async () => {
    const h = setup();
    const message = execMsg(ev.accepted());
    const exec = RelayService.methods.find((m) => m.name === "Exec")!;
    const total = toBinary(exec.output, message as never).length;
    h.api.stream(RelayService, "Exec", function* () {
      yield new Trickle(message, 3, 100);
    });
    const { reader } = await open(h);

    const reads: { at: number; length: number }[] = [];
    for (let i = 0; i < 3; i++) {
      const { value } = await h.clock.run(reader.read());
      reads.push({ at: h.clock.now(), length: value!.length });
    }
    expect(reads.map((r) => r.at)).toEqual([0, 100, 200]);
    // The pieces carry the 5-byte envelope header plus the whole message.
    expect(reads.reduce((n, r) => n + r.length, 0)).toBe(5 + total);
  });

  test("errors an undrained stream when the call aborts and starts handler cleanup", async () => {
    const h = setup();
    let advancedScript = false;
    let cleanups = 0;
    h.api.stream(RelayService, "Exec", function* () {
      try {
        yield execMsg(ev.accepted());
        advancedScript = true;
        yield execMsg(ev.exited(0));
      } finally {
        cleanups++;
      }
    });
    const { controller, reader } = await open(h);
    // The first frame fills the queue, so the stream does not pull again and
    // the handler stays suspended after its first yield.
    await h.clock.settle();
    expect(cleanups).toBe(0);

    const reason = new Error("caller canceled");
    controller.abort(reason);
    await h.clock.settle();

    // Cleanup starts although the consumer never drained the queue.
    expect(cleanups).toBe(1);
    // The next read rejects with the abort reason, not the buffered frame.
    await expect(reader.read()).rejects.toBe(reason);
    await expect(reader.read()).rejects.toBe(reason);
    expect(advancedScript).toBe(false);
    expect(cleanups).toBe(1);
  });

  test("removes the abort observer when the reader cancels an undrained stream", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const { controller, reader } = await open(h);
    await h.clock.settle();

    await reader.cancel();

    expect(getEventListeners(controller.signal, "abort")).toHaveLength(0);
  });

  for (const { name, step } of [
    {
      name: "an ordinary",
      step: (message: ReturnType<typeof execMsg>) => message,
    },
    {
      name: "a Trickle",
      step: (message: ReturnType<typeof execMsg>) =>
        new Trickle(message, 2, 10),
    },
  ]) {
    test(`releases the script when ${name} frame cannot be encoded`, async () => {
      const h = setup();
      let cleanups = 0;
      h.api.stream(RelayService, "Exec", function* () {
        try {
          // The offset is out of the int64 range, so encoding throws.
          yield step(execMsg(ev.stdout(2 ** 70, "out")));
        } finally {
          cleanups++;
        }
      });
      const { controller, reader } = await open(h);

      await expect(reader.read()).rejects.toThrow("int64");
      await h.clock.settle();

      expect(cleanups).toBe(1);
      expect(getEventListeners(controller.signal, "abort")).toHaveLength(0);
    });
  }

  test("still ends a Hang step when the call is aborted", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* () {
      yield new Sleep(10);
      yield new Hang();
    });
    const { controller, readFrame } = await open(h);

    const pending = readFrame();
    pending.catch(() => {});
    await h.clock.advance(20);
    controller.abort(new Error("caller canceled"));
    await expect(pending).rejects.toThrow("caller canceled");
  });
});

describe("FakeApi Request input", () => {
  function encodeRequest(sandboxId: string) {
    return new Uint8Array(
      toBinary(
        GetSandboxRequestSchema,
        create(GetSandboxRequestSchema, { sandboxId }),
      ),
    );
  }

  function request(signal?: AbortSignal) {
    return new Request(GET_SANDBOX_URL, {
      method: "POST",
      body: encodeRequest("original"),
      headers: { "x-original": "request" },
      signal,
    });
  }

  test("inherits the encoded body, headers, and caller cancellation", async () => {
    const h = setup();
    const controller = new AbortController();
    const dispatched = Promise.withResolvers<void>();
    h.api.unary(SandboxService, "GetSandbox", (message, call) => {
      expect(message.sandboxId).toBe("original");
      expect(call.headers.get("x-original")).toBe("request");
      expect(call.signal.aborted).toBe(false);
      dispatched.resolve();
      return new Promise(() => {});
    });

    const pending = h.api.fetch(request(controller.signal));
    await Promise.race([
      dispatched.promise,
      pending.then(() => {
        throw new Error("Expected the handler to wait for cancellation");
      }),
    ]);
    const reason = new Error("caller canceled");
    controller.abort(reason);

    await expect(pending).rejects.toBe(reason);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
  });

  test("rejects with the abort reason when a synchronous handler aborts and then answers", async () => {
    const h = setup();
    const controller = new AbortController();
    const reason = new Error("aborted by the handler");
    h.api.unary(SandboxService, "GetSandbox", () => {
      controller.abort(reason);
      return { sandbox: {} };
    });

    await expect(h.api.fetch(request(controller.signal))).rejects.toBe(reason);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
  });

  test.each([
    ["a ConnectError", new ConnectError("bad", Code.InvalidArgument)],
    ["a LostResponse", new LostResponse("lost")],
  ])(
    "rejects with the abort reason when a synchronous handler aborts and then throws %s",
    async (_, thrown) => {
      const h = setup();
      const controller = new AbortController();
      const reason = new Error("aborted by the handler");
      h.api.unary(SandboxService, "GetSandbox", () => {
        controller.abort(reason);
        throw thrown;
      });

      await expect(h.api.fetch(request(controller.signal))).rejects.toBe(
        reason,
      );
      expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
      expect(getEventListeners(controller.signal, "abort")).toHaveLength(0);
    },
  );

  test("applies init overrides before checking for cancellation or dispatching", async () => {
    const h = setup();
    const reason = new Error("caller canceled");
    const aborted = AbortSignal.abort(reason);
    const indexes: number[] = [];
    h.api.unary(SandboxService, "GetSandbox", (message, call) => {
      indexes.push(call.index);
      expect(message.sandboxId).toBe("replacement");
      expect(call.headers.get("x-override")).toBe("init");
      expect(call.headers.has("x-original")).toBe(false);
      expect(call.signal.aborted).toBe(false);
      return { sandbox: {} };
    });

    await expect(h.api.fetch(request(aborted))).rejects.toBe(reason);
    await expect(h.api.fetch(request(), { signal: aborted })).rejects.toBe(
      reason,
    );
    expect(indexes).toEqual([]);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(0);

    const response = await h.api.fetch(request(aborted), {
      body: encodeRequest("replacement"),
      headers: { "x-override": "init" },
      signal: new AbortController().signal,
    });

    expect(response.status).toBe(200);
    expect(indexes).toEqual([0]);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
  });
});

describe("FakeApi cancellation before dispatch", () => {
  test("rejects an already aborted unary call without dispatching it", async () => {
    const h = setup();
    const indexes: number[] = [];
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      indexes.push(call.index);
      return { sandbox: {} };
    });
    const reason = new Error("caller canceled");

    await expect(getSandbox(h, AbortSignal.abort(reason))).rejects.toBe(reason);

    expect(indexes).toEqual([]);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(0);
    expect(h.api.fetchedUrls).toEqual([GET_SANDBOX_URL]);

    // The canceled call consumed no index: the next call is the first one.
    const response = await getSandbox(h);
    expect(response.status).toBe(200);
    expect(indexes).toEqual([0]);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
  });

  test("rejects an already aborted streaming call without dispatching it", async () => {
    const h = setup();
    const indexes: number[] = [];
    h.api.stream(RelayService, "Exec", function* (_req, call) {
      indexes.push(call.index);
      yield execMsg(ev.accepted());
    });
    const reason = new Error("caller canceled");

    await expect(openExec(h, AbortSignal.abort(reason))).rejects.toBe(reason);

    expect(indexes).toEqual([]);
    expect(h.api.callsOf("Exec")).toHaveLength(0);
    expect(h.api.fetchedUrls).toEqual([EXEC_URL]);

    // The next live call starts the script at index 0 and streams normally.
    const response = await openExec(h);
    const reader = response.body!.getReader();
    const first = await h.clock.run(reader.read());
    expect(first.value![0]).toBe(0);
    expect(indexes).toEqual([0]);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
  });

  test("dispatches nothing when a unary call aborts during the body read", async () => {
    const h = setup();
    const indexes: number[] = [];
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      indexes.push(call.index);
      return { sandbox: {} };
    });
    const controller = new AbortController();
    const reason = new Error("aborted while reading the body");

    const pending = getSandbox(h, controller.signal);
    // The body read has not finished yet: fetch is suspended at it.
    controller.abort(reason);

    await expect(pending).rejects.toBe(reason);
    expect(indexes).toEqual([]);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(0);

    await getSandbox(h);
    expect(indexes).toEqual([0]);
  });

  test("dispatches nothing when a streaming call aborts during the body read", async () => {
    const h = setup();
    const indexes: number[] = [];
    h.api.stream(RelayService, "Exec", function* (_req, call) {
      indexes.push(call.index);
      yield execMsg(ev.accepted());
    });
    const controller = new AbortController();
    const reason = new Error("aborted while reading the body");

    const pending = openExec(h, controller.signal);
    controller.abort(reason);

    await expect(pending).rejects.toBe(reason);
    expect(indexes).toEqual([]);
    expect(h.api.callsOf("Exec")).toHaveLength(0);
  });

  describe("stalled request body", () => {
    /** A body that never produces a chunk; records how it was released. */
    function stalledBody() {
      const state = { canceledWith: undefined as unknown, canceled: false };
      const stream = new ReadableStream<Uint8Array>({
        cancel(reason) {
          state.canceled = true;
          state.canceledWith = reason;
        },
      });
      return { stream, state };
    }

    type Form = "init" | "request";

    function fetchWithBody(
      h: ReturnType<typeof setup>,
      form: Form,
      body: ReadableStream<Uint8Array>,
      signal: AbortSignal,
    ) {
      const init = {
        method: "POST",
        headers: { "content-type": "application/proto" },
        body,
        duplex: "half",
        signal,
      };
      return form === "init"
        ? h.api.fetch(GET_SANDBOX_URL, init as RequestInit)
        : h.api.fetch(new Request(GET_SANDBOX_URL, init as RequestInit));
    }

    test.each(["init", "request"] as const)(
      "rejects with the abort reason while a stalled body is open (%s)",
      async (form) => {
        const h = setup();
        const indexes: number[] = [];
        h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
          indexes.push(call.index);
          return { sandbox: {} };
        });
        const controller = new AbortController();
        const reason = new Error("aborted with a stalled body");
        const { stream, state } = stalledBody();

        const pending = fetchWithBody(h, form, stream, controller.signal);
        const outcome = pending.then(
          () => "resolved",
          (error: unknown) => error,
        );
        // Let fetch reach the body read before aborting.
        await new Promise((resolve) => setTimeout(resolve, 0));
        controller.abort(reason);

        expect(await outcome).toBe(reason);
        expect(indexes).toEqual([]);
        expect(h.api.callsOf("GetSandbox")).toHaveLength(0);
        expect(state.canceled).toBe(true);
        expect(state.canceledWith).toBe(reason);

        await getSandbox(h);
        expect(indexes).toEqual([0]);
      },
    );

    describe("when the source cancel never settles", () => {
      /** A stalled body whose cancel() stays pending until released. */
      function stuckCancelBody() {
        const cancelGate = Promise.withResolvers<void>();
        const state = {
          canceledWith: undefined as unknown,
          canceled: false,
          // Whether the source cancel was still unsettled at each releaseLock.
          lockReleases: [] as boolean[],
        };
        const stream = new ReadableStream<Uint8Array>({
          cancel(reason) {
            state.canceled = true;
            state.canceledWith = reason;
            return cancelGate.promise;
          },
        });
        return { stream, state, cancelGate };
      }

      async function expectRejectsPromptly(
        pending: Promise<unknown>,
        reason: unknown,
      ) {
        // The race keeps a stalled fetch from hanging the test run.
        const stalled = Symbol("still pending");
        const outcome = await Promise.race([
          pending.then(
            () => "resolved" as const,
            (error: unknown) => error,
          ),
          new Promise((resolve) => setTimeout(() => resolve(stalled), 200)),
        ]);
        expect(outcome).toBe(reason);
      }

      test.each([
        ["unary", "init"],
        ["unary", "request"],
        ["stream", "init"],
        ["stream", "request"],
      ] as const)(
        "rejects promptly, releases the lock and handles a late cancel rejection (%s, %s)",
        async (kind, form) => {
          const h = setup();
          h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
          h.api.stream(RelayService, "Exec", function* () {
            yield execMsg(ev.accepted());
          });
          const controller = new AbortController();
          const reason = new Error("aborted with a stuck cancel");
          const { stream, state, cancelGate } = stuckCancelBody();
          const url = kind === "unary" ? GET_SANDBOX_URL : EXEC_URL;
          const init = {
            method: "POST",
            headers: {
              "content-type":
                kind === "unary"
                  ? "application/proto"
                  : "application/connect+proto",
            },
            body: stream,
            duplex: "half",
            signal: controller.signal,
          } as RequestInit;
          const unhandled: unknown[] = [];
          const onUnhandled = (error: unknown) => unhandled.push(error);
          process.on("unhandledRejection", onUnhandled);
          // The reader is internal to the fake, so observe its release
          // directly.
          const proto = ReadableStreamDefaultReader.prototype;
          const releaseLock = proto.releaseLock;
          let cancelSettled = false;
          cancelGate.promise.then(
            () => (cancelSettled = true),
            () => (cancelSettled = true),
          );
          proto.releaseLock = function (this: ReadableStreamDefaultReader) {
            state.lockReleases.push(!cancelSettled);
            return releaseLock.call(this);
          };
          try {
            const pending =
              form === "init"
                ? h.api.fetch(url, init)
                : h.api.fetch(new Request(url, init));
            // Let fetch reach the body read before aborting.
            await new Promise((resolve) => setTimeout(resolve, 0));
            controller.abort(reason);

            await expectRejectsPromptly(pending, reason);
            expect(state.canceled).toBe(true);
            expect(state.canceledWith).toBe(reason);
            // The lock was released while the source cancel was still pending.
            expect(state.lockReleases).toEqual([true]);
            expect(
              h.api.callsOf(kind === "unary" ? "GetSandbox" : "Exec"),
            ).toHaveLength(0);

            // The source cancel settles late with a rejection.
            cancelGate.reject(new Error("source cancel failed"));
            await new Promise((resolve) => setTimeout(resolve, 10));
            expect(unhandled).toEqual([]);
          } finally {
            proto.releaseLock = releaseLock;
            cancelGate.resolve();
            process.off("unhandledRejection", onUnhandled);
          }
        },
      );
    });

    test("still dispatches a body that is already readable", async () => {
      const h = setup();
      const indexes: number[] = [];
      h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
        indexes.push(call.index);
        return { sandbox: {} };
      });
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          controller.close();
        },
      });

      const response = await fetchWithBody(
        h,
        "init",
        stream,
        new AbortController().signal,
      );

      expect(response.status).toBe(200);
      expect(indexes).toEqual([0]);
    });
  });
});
