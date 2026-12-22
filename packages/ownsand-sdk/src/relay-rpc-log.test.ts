// SPDX-License-Identifier: Apache-2.0
import { type CallOptions, Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import { LogEvent, type LogRecord } from "./logger.ts";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { ExecFailureReason } from "@delino/ownsand-protos/v1/data_frame_pb";
import { SandboxEndReason } from "@delino/ownsand-protos/v1/common_pb";
import { Hang, Sleep } from "./testing/fake-api.ts";
import {
  attachMsg,
  ev,
  execMsg,
  file,
  SANDBOX,
  setup,
} from "./testing/harness.ts";

const READ = "delino.ownsand.v1.RelayService/ReadFile";
const EXEC = "delino.ownsand.v1.RelayService/Exec";
const ATTACH = "delino.ownsand.v1.RelayService/AttachExec";
const EXEC_ID = "0192f4b6-7c3a-7def-8abc-0123456789ac";

/** The unary record of the grant that a sandbox operation asks for first. */
const AUTHORIZED = {
  event: LogEvent.Rpc,
  rpc: "delino.ownsand.v1.DataPathService/AuthorizeRelay",
  durationMs: 0,
  code: "ok",
};

/** A client whose logger collects the `rpc` records of the relay streams. */
function loggedSetup() {
  const records: LogRecord[] = [];
  const h = setup({ logger: (r) => records.push(r) });
  // Every `rpc` record, not only the ones of the expected RPC: an extra
  // record with another or no name must fail the fixture.
  const rpcs = (): LogRecord[] =>
    records.filter((r) => r.event === LogEvent.Rpc);
  return { h, rpcs };
}

describe("relay stream rpc records", () => {
  describe("a stream that the consumer completes", () => {
    test("ReadFile logs exactly one ok record after the end event", async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(0, "hello");
        yield new Sleep(250);
        yield file.end(5);
      });
      await h.clock.run(h.client.sandbox(SANDBOX).readFileBytes("/f"));
      await h.clock.settle();
      expect(rpcs()).toEqual([
        AUTHORIZED,
        { event: LogEvent.Rpc, rpc: READ, durationMs: 250, code: "ok" },
      ]);
    });

    test("Exec logs exactly one ok record for each terminal event", async () => {
      const failed = execMsg({
        case: "failed",
        value: { reason: 0, message: "no such file" },
      } as never);
      const ended = execMsg({
        case: "sandboxEnded",
        value: { reason: SandboxEndReason.UNSPECIFIED },
      } as never);
      for (const terminal of [execMsg(ev.exited(0)), failed, ended]) {
        const { h, rpcs } = loggedSetup();
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.started());
          yield new Sleep(120);
          yield terminal;
        });
        await h.clock.run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        );
        await h.clock.settle();
        expect(rpcs()).toEqual([
          AUTHORIZED,
          { event: LogEvent.Rpc, rpc: EXEC, durationMs: 120, code: "ok" },
        ]);
      }
    });

    test("AttachExec logs exactly one ok record after the exit", async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "AttachExec", function* () {
        yield attachMsg(ev.accepted());
        yield attachMsg(ev.started());
        yield new Sleep(80);
        yield attachMsg(ev.exited(0));
      });
      await h.clock.run(h.client.sandbox(SANDBOX).attachExec(EXEC_ID).wait());
      await h.clock.settle();
      expect(rpcs()).toEqual([
        AUTHORIZED,
        { event: LogEvent.Rpc, rpc: ATTACH, durationMs: 80, code: "ok" },
      ]);
    });
  });

  describe("a stream that ends before a terminal event", () => {
    test("a caller abort logs Canceled", async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(0, "hello");
        yield new Hang();
      });
      const controller = new AbortController();
      const reason = new Error("caller gave up");
      const iterator = h.client
        .sandbox(SANDBOX)
        .readFile("/f", { signal: controller.signal })
        [Symbol.asyncIterator]();
      expect((await h.clock.run(iterator.next())).done).toBe(false);
      const pending = iterator.next().then(
        () => undefined,
        (error: unknown) => error,
      );
      await h.clock.settle();
      controller.abort(reason);
      expect(await h.clock.run(pending)).toBe(reason);
      await h.clock.settle();
      expect(rpcs()).toEqual([
        AUTHORIZED,
        { event: LogEvent.Rpc, rpc: READ, durationMs: 0, code: "Canceled" },
      ]);
    });

    test("a consumer that stops before the terminal event logs Canceled", async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(0, "hello");
        yield file.chunk(5, "world");
        yield file.end(10);
      });
      await h.clock.run(
        (async () => {
          for await (const _ of h.client.sandbox(SANDBOX).readFile("/f")) {
            break;
          }
        })(),
      );
      await h.clock.settle();
      expect(rpcs()).toEqual([
        AUTHORIZED,
        { event: LogEvent.Rpc, rpc: READ, durationMs: 0, code: "Canceled" },
      ]);
    });

    test("a server error logs its Connect code", async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.started());
        throw new ConnectError("denied", Code.PermissionDenied);
      });
      await expect(
        h.clock.run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        ),
      ).rejects.toBeInstanceOf(Error);
      await h.clock.settle();
      expect(rpcs()).toEqual([
        AUTHORIZED,
        {
          event: LogEvent.Rpc,
          rpc: EXEC,
          durationMs: 0,
          code: "PermissionDenied",
        },
      ]);
    });
  });
});

describe("direct relay stream rpc records", () => {
  describe("ReadFile while waiting for an access token", () => {
    async function startRead(options: CallOptions) {
      const entered = Promise.withResolvers<void>();
      const token = Promise.withResolvers<string>();
      const records: LogRecord[] = [];
      let fetches = 0;
      const { client, clock } = setup({
        apiKey: undefined,
        accessToken: () => {
          entered.resolve();
          return token.promise;
        },
        logger: (record) => records.push(record),
        fetch: async () => {
          fetches++;
          throw new Error("unexpected fetch");
        },
      });
      const outcome = client.relay
        .readFile({ sandboxId: SANDBOX, path: "/f" }, options)
        [Symbol.asyncIterator]()
        .next()
        .catch((error: unknown) => error);
      await entered.promise;
      expect(records).toEqual([]);
      const expectRecord = (code: string) => {
        expect(records).toEqual([
          { event: LogEvent.Rpc, rpc: READ, durationMs: 0, code },
        ]);
        expect(fetches).toBe(0);
      };
      return { outcome, token, clock, expectRecord };
    }

    test.each([
      { name: "default abort", reason: undefined, code: Code.Canceled },
      {
        name: "plain Error abort",
        reason: new Error("synthetic plain abort reason"),
        code: Code.Canceled,
      },
      {
        name: "typed Connect abort",
        reason: new ConnectError("synthetic typed abort reason", Code.Aborted),
        code: Code.Aborted,
      },
    ])("logs the caller's Connect code for $name", async ({ reason, code }) => {
      const controller = new AbortController();
      const { outcome, token, clock, expectRecord } = await startRead({
        signal: controller.signal,
      });
      controller.abort(reason);
      const error = await outcome;
      expect(error).toBeInstanceOf(ConnectError);
      expect(error).toMatchObject({ code });
      expectRecord(Code[code]);

      token.resolve("synthetic late token");
      await clock.settle();
      expectRecord(Code[code]);
    });

    test("logs DeadlineExceeded when the Connect deadline wins", async () => {
      rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        const caller = new AbortController();
        const timeoutMs = 100;
        const { outcome, token, clock, expectRecord } = await startRead({
          signal: caller.signal,
          timeoutMs,
        });
        rs.advanceTimersByTime(timeoutMs);
        caller.abort(new ConnectError("late caller abort", Code.Aborted));

        const error = await outcome;
        expect(error).toBeInstanceOf(ConnectError);
        expect(error).toMatchObject({ code: Code.DeadlineExceeded });
        expectRecord("DeadlineExceeded");

        token.resolve("synthetic late token");
        await clock.settle();
        expectRecord("DeadlineExceeded");
      } finally {
        rs.useRealTimers();
      }
    });

    test("logs unknown when the token callback rejects with an active signal", async () => {
      const controller = new AbortController();
      const { outcome, token, expectRecord } = await startRead({
        signal: controller.signal,
      });
      token.reject(new Error("synthetic token rejection"));
      const error = await outcome;
      expect(error).toBeInstanceOf(ConnectError);
      expect(error).toMatchObject({ code: Code.Unknown });
      expectRecord("unknown");
    });
  });

  test("breaking after ReadFile end logs one ok record", async () => {
    const { h, rpcs } = loggedSetup();
    h.api.stream(RelayService, "ReadFile", function* () {
      yield file.accepted();
      yield file.chunk(0, "hello");
      yield new Sleep(250);
      yield file.end(5);
      yield new Hang();
    });
    await h.clock.run(
      (async () => {
        for await (const response of h.client.relay.readFile({
          sandboxId: SANDBOX,
          path: "/f",
        })) {
          if (response.event?.event.case === "end") {
            break;
          }
        }
      })(),
    );
    expect(rpcs()).toEqual([
      { event: LogEvent.Rpc, rpc: READ, durationMs: 250, code: "ok" },
    ]);
  });

  const terminalEvents = [
    ev.exited(0),
    {
      case: "failed",
      value: { reason: ExecFailureReason.UNSPECIFIED, message: "no such file" },
    },
    {
      case: "sandboxEnded",
      value: { reason: SandboxEndReason.UNSPECIFIED },
    },
  ] as const;

  for (const [method, rpc, message] of [
    ["Exec", EXEC, execMsg],
    ["AttachExec", ATTACH, attachMsg],
  ] as const) {
    for (const terminal of terminalEvents) {
      test(`breaking after ${method} ${terminal.case} logs one ok record`, async () => {
        const { h, rpcs } = loggedSetup();
        h.api.stream(RelayService, method, function* () {
          yield message(ev.accepted());
          yield new Sleep(120);
          yield message(terminal);
          yield new Hang();
        });
        const request = { sandboxId: SANDBOX, execId: EXEC_ID };
        const stream =
          method === "Exec"
            ? h.client.relay.exec({ ...request, command: ["x"] })
            : h.client.relay.attachExec(request);
        await h.clock.run(
          (async () => {
            for await (const response of stream) {
              if (response.event?.event.case === terminal.case) {
                break;
              }
            }
          })(),
        );
        expect(rpcs()).toEqual([
          { event: LogEvent.Rpc, rpc, durationMs: 120, code: "ok" },
        ]);
      });
    }
  }

  test("breaking before ReadFile end logs one Canceled record", async () => {
    const { h, rpcs } = loggedSetup();
    h.api.stream(RelayService, "ReadFile", function* () {
      yield file.accepted();
      yield new Sleep(250);
      yield file.end(0);
    });
    await h.clock.run(
      (async () => {
        for await (const response of h.client.relay.readFile({
          sandboxId: SANDBOX,
          path: "/f",
        })) {
          expect(response.event?.event.case).toBe("accepted");
          break;
        }
      })(),
    );
    expect(rpcs()).toEqual([
      { event: LogEvent.Rpc, rpc: READ, durationMs: 0, code: "Canceled" },
    ]);
  });

  for (const terminal of [false, true]) {
    const phase = terminal ? "after" : "before";

    test(`a caller abort ${phase} the terminal event logs Canceled`, async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "Exec", function* () {
        yield terminal ? execMsg(ev.exited(0)) : execMsg(ev.accepted());
        yield new Hang();
      });
      const controller = new AbortController();
      const iterator = h.client.relay
        .exec(
          { sandboxId: SANDBOX, command: ["x"] },
          { signal: controller.signal },
        )
        [Symbol.asyncIterator]();
      const first = await h.clock.run(iterator.next());
      expect(first.value?.event?.event.case).toBe(
        terminal ? "exited" : "accepted",
      );
      // Before the terminal event, abort while the next read is pending.
      // After it, abort while the iterator still holds the terminal event.
      const pending = terminal ? undefined : iterator.next();
      await h.clock.settle();
      controller.abort();
      await expect(
        h.clock.run(pending ?? iterator.next()),
      ).rejects.toMatchObject({
        code: Code.Canceled,
      });
      expect(rpcs()).toEqual([
        { event: LogEvent.Rpc, rpc: EXEC, durationMs: 0, code: "Canceled" },
      ]);
    });

    test(`a wire error read ${phase} the terminal event keeps its Connect code`, async () => {
      const { h, rpcs } = loggedSetup();
      h.api.stream(RelayService, "Exec", function* () {
        yield terminal ? execMsg(ev.exited(0)) : execMsg(ev.accepted());
        yield new Sleep(100);
        throw new ConnectError("denied", Code.PermissionDenied);
      });
      const iterator = h.client.relay
        .exec({
          sandboxId: SANDBOX,
          command: ["x"],
        })
        [Symbol.asyncIterator]();
      const first = await h.clock.run(iterator.next());
      expect(first.value?.event?.event.case).toBe(
        terminal ? "exited" : "accepted",
      );
      expect(rpcs()).toEqual([]);
      await expect(h.clock.run(iterator.next())).rejects.toMatchObject({
        code: Code.PermissionDenied,
        rawMessage: "denied",
      });
      expect(rpcs()).toEqual([
        {
          event: LogEvent.Rpc,
          rpc: EXEC,
          durationMs: 100,
          code: "PermissionDenied",
        },
      ]);
    });
  }
});
