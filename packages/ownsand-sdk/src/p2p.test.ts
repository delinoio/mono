// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { getEventListeners } from "node:events";
import { runInNewContext } from "node:vm";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rs, test } from "@rstest/core";
import {
  encodeMessages,
  FrameCodecError,
  FrameDecoder,
  MAX_FILE_CHUNK_SIZE,
  MAX_FRAME_SIZE,
} from "./codec.ts";
import { ActivityRegistry } from "./connection.ts";
import { readFileBinding, requestDigest, writeFileBinding } from "./digest.ts";
import {
  billingReasonOf,
  classifyFailure,
  DataPathError,
  FailureClass,
  InvalidFrameError,
  OwnSandConfigError,
  OwnSandCredentialError,
  OwnSandHandleClosedError,
  OwnSandValidationError,
} from "./errors.ts";
import { type Logger, LogEvent, type LogRecord } from "./logger.ts";
import {
  BillingReason,
  DataPathTransport,
  ErrorCode,
  RelayOperationKind,
  SessionEndReason,
} from "@delino/ownsand-protos/v1/common_pb";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import {
  type AttachExecRequest,
  type DataFrame,
  DataFrameKind,
  DataFrameSchema,
  ExecRequestSchema,
  FileReadEventSchema,
  type ReadFileRequest,
  ReadFileRequestSchema,
} from "@delino/ownsand-protos/v1/data_frame_pb";
import {
  ReadFileResponseSchema,
  RelayService,
} from "@delino/ownsand-protos/v1/relay_pb";
import {
  type DeleteSandboxResponse,
  DeleteSandboxResponseSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  ExecEventType,
  ExecResultKind,
  type ExecStreamEvent,
} from "./operations/exec.ts";
import {
  PeerSession,
  PeerUnavailableError,
  SessionEndedError,
} from "./p2p/session.ts";
import type { PeerConnectionConstructor } from "./p2p/webrtc.ts";
import { type OperationContext, Timing } from "./relay/context.ts";
import { AttemptDeadlineError } from "./relay/stream.ts";
import { Sandbox } from "./sandbox.ts";
import {
  type FakeAgent,
  type FakeAgentPeer,
  type FakeChannelControl,
  type FakeWebRtc,
  type FakeWebRtcOptions,
  fakeWebRtc,
} from "./testing/fake-webrtc.ts";
import { ownsandError } from "./testing/fake-api.ts";
import {
  attachMsg,
  ev,
  execMsg,
  file,
  type Harness,
  ORG,
  SANDBOX,
  setup,
  text,
} from "./testing/harness.ts";
import { UuidV7Generator, uuidV7TimestampMs } from "./uuidv7.ts";

function p2pSetup(
  agent: FakeAgent,
  options: FakeWebRtcOptions & {
    transport?: DataPathTransport;
    logger?: Logger;
    /** Virtual time that the OpenSession call takes. */
    openSessionMs?: number;
    /**
     * Hides the request signal from one fake signaling endpoint so it can
     * deliver its scripted outcome after cancellation.
     */
    ignoreSignalingAbort?: "GetIceServers" | "OpenSession";
    /** Authenticates with this callback instead of the default API key. */
    accessToken?: () => string | Promise<string>;
  } = {},
) {
  let rtc: FakeWebRtc | undefined;
  const h: Harness = setup((clock) => {
    rtc = fakeWebRtc(clock, agent, options);
    return {
      webrtc: { RTCPeerConnection: rtc.RTCPeerConnection },
      transport: options.transport,
      logger: options.logger,
      ...(options.accessToken !== undefined
        ? { apiKey: undefined, accessToken: options.accessToken }
        : {}),
      ...(options.ignoreSignalingAbort !== undefined
        ? {
            fetch: (input: Parameters<typeof fetch>[0], init?: RequestInit) =>
              h.api.fetch(
                input,
                String(
                  typeof input === "string" || input instanceof URL
                    ? input
                    : input.url,
                ).endsWith(`/${options.ignoreSignalingAbort}`)
                  ? { ...init, signal: undefined }
                  : init,
              ),
          }
        : {}),
    };
  });
  h.api.unary(DataPathService, "GetIceServers", () => ({
    iceServers: [{ urls: ["stun:stun.ownsand.api.test:3478"] }],
  }));
  h.api.unary(DataPathService, "OpenSession", async (_req, call) => {
    if (options.openSessionMs !== undefined) {
      await h.clock.sleep(options.openSessionMs);
    }
    return {
      sessionId: `session-${call.index + 1}`,
      sdpAnswer: "v=0 fake-answer",
      expiresIn: { seconds: 3600n },
    };
  });
  return { h, rtc: rtc! };
}

function lateOpenSessionSetup() {
  const { h, rtc } = p2pSetup(() => {});
  const entered = Promise.withResolvers<void>();
  const response = Promise.withResolvers<ConnectError>();
  const signals: (AbortSignal | undefined)[] = [];
  const deliveredErrors: ConnectError[] = [];
  const ctx: OperationContext = {
    clock: h.clock,
    ids: new UuidV7Generator(() => h.clock.wallNow()),
    dataPath: {
      ...h.client.dataPath,
      // Keep the RPC pending across abort and deliver the scripted error
      // directly. Connect can substitute the signal's reason after abort.
      async openSession(_request, options) {
        signals.push(options?.signal);
        entered.resolve();
        const error = await response.promise;
        deliveredErrors.push(error);
        throw error;
      },
    },
    apiOrigin: h.client.origin,
    relayFor: () => h.client.relay,
    sandboxes: h.client.sandboxes,
    activity: new ActivityRegistry(),
    logger: undefined,
    organizationId: ORG,
    sandboxId: SANDBOX,
  };
  return { h, rtc, ctx, entered, response, signals, deliveredErrors };
}

function execEvent(
  peer: FakeAgentPeer,
  streamId: bigint,
  event: ReturnType<typeof ev.started>,
) {
  peer.send({
    streamId,
    sandboxId: SANDBOX,
    kind: DataFrameKind.EXEC_EVENT,
    payload: { case: "execEvent", value: { event } },
  });
}

describe.each([
  ["relay", DataPathTransport.RELAY],
  ["automatic peer", undefined],
] as const)("response chunk offsets over %s", (_mode, transport) => {
  const maxOffset = 2n ** 63n - 1n;
  const execId = "0192f4b6-8000-7000-8000-000000000001";

  function outputStream(
    rpc: "Exec" | "AttachExec",
    chunk: ReturnType<typeof ev.stdout>,
  ) {
    const events = [ev.accepted(), ev.started(), chunk, ev.exited(0)];
    const fixture = p2pSetup(
      (frame, peer) => {
        for (const event of events) execEvent(peer, frame.streamId, event);
      },
      transport === undefined ? {} : { transport },
    );
    fixture.h.api.stream(RelayService, rpc, function* () {
      yield* events.map(rpc === "Exec" ? execMsg : attachMsg);
    });
    return fixture;
  }

  test.each([
    ["Exec", "stdout", -10n],
    ["Exec", "stderr", -2n],
    ["Exec", "stdout", maxOffset - 1n],
    ["AttachExec", "stderr", -10n],
    ["AttachExec", "stdout", -2n],
    ["AttachExec", "stderr", maxOffset - 1n],
  ] as const)("%s rejects a %s chunk at %s", async (rpc, stream, offset) => {
    const { h, rtc } = outputStream(rpc, {
      case: stream,
      value: { offset, data: new TextEncoder().encode("abcde") },
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const handle =
      rpc === "Exec"
        ? sandbox.exec({ command: ["x"] })
        : sandbox.attachExec(execId);
    const seen: ExecEventType[] = [];
    const failure = await h.clock
      .run(
        (async () => {
          for await (const event of handle) seen.push(event.type);
        })(),
      )
      .catch((error: unknown) => error);

    expect(seen.filter((type) => type !== ExecEventType.Started)).toEqual([]);
    expect(failure).toBeInstanceOf(DataPathError);
    expect(failure).toMatchObject({ code: Code.DataLoss });
    await expect(handle.wait()).rejects.toBe(failure);
    const methods = h.api.calls.map((call) => call.method);
    expect(methods).toEqual(
      transport === undefined
        ? ["GetIceServers", "OpenSession"]
        : ["AuthorizeRelay", rpc],
    );
    expect(rtc.frames.map((frame) => frame.kind)).toEqual(
      transport === undefined
        ? [
            rpc === "Exec"
              ? DataFrameKind.EXEC_REQUEST
              : DataFrameKind.EXEC_ATTACH_REQUEST,
          ]
        : [],
    );
  });

  test("AttachExec trims an overlapping chunk ending at the signed limit", async () => {
    const { h } = outputStream("AttachExec", {
      case: "stdout",
      value: {
        offset: maxOffset - 5n,
        data: new TextEncoder().encode("abcde"),
      },
    });
    const handle = h.client.sandbox(SANDBOX).attachExec(execId, {
      stdoutOffset: maxOffset - 3n,
    });
    const seen: ExecStreamEvent[] = [];
    await h.clock.run(
      (async () => {
        for await (const event of handle) seen.push(event);
      })(),
    );
    expect(seen.filter((event) => event.type === ExecEventType.Stdout)).toEqual(
      [
        {
          type: ExecEventType.Stdout,
          offset: maxOffset - 3n,
          data: new TextEncoder().encode("cde"),
        },
      ],
    );
    expect(await handle.wait()).toMatchObject({
      kind: ExecResultKind.Exited,
      complete: true,
    });
  });

  test.each([
    ["readFile", -5n],
    ["readFile", maxOffset - 1n],
    ["readFileBytes", -5n],
    ["readFileBytes", maxOffset - 1n],
  ] as const)("%s rejects a chunk at %s", async (method, offset) => {
    const events = [
      create(FileReadEventSchema, { event: { case: "accepted", value: {} } }),
      create(FileReadEventSchema, {
        event: {
          case: "chunk",
          value: { offset, data: new Uint8Array(20).fill(65) },
        },
      }),
      create(FileReadEventSchema, {
        event: { case: "end", value: { sizeBytes: 15n } },
      }),
    ];
    const { h, rtc } = p2pSetup(
      (frame, peer) => {
        for (const event of events) {
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: { case: "fileReadEvent", value: event },
          });
        }
      },
      transport === undefined ? {} : { transport },
    );
    h.api.stream(RelayService, "ReadFile", function* () {
      for (const event of events)
        yield create(ReadFileResponseSchema, { event });
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const seen: Uint8Array[] = [];
    const read =
      method === "readFileBytes"
        ? sandbox.readFileBytes("/f")
        : (async () => {
            for await (const chunk of sandbox.readFile("/f")) seen.push(chunk);
          })();
    const failure = await h.clock
      .run<void | Uint8Array>(read)
      .catch((error: unknown) => error);

    expect(seen).toEqual([]);
    expect(failure).toBeInstanceOf(DataPathError);
    expect(failure).toMatchObject({
      code: Code.DataLoss,
      message: "file read chunk has an invalid byte range",
    });
    expect(h.api.calls.map((call) => call.method)).toEqual(
      transport === undefined
        ? ["GetIceServers", "OpenSession"]
        : ["AuthorizeRelay", "ReadFile"],
    );
    expect(rtc.frames.map((frame) => frame.kind)).toEqual(
      transport === undefined ? [DataFrameKind.FILE_READ_REQUEST] : [],
    );
  });
});

describe("peer-to-peer data path", () => {
  describe.each([DataPathTransport.RELAY, DataPathTransport.PEER_TO_PEER])(
    "exec validation with transport %s",
    (transport) => {
      test.each([
        ["program", { command: ["program\ud800"] }, "command"],
        ["argument", { command: ["echo", "argument\udfff"] }, "command"],
        [
          "environment key",
          { env: { "\ud800": "first", "\ufffd": "second" } },
          "env",
        ],
        ["environment value", { env: { example: "value\udfff" } }, "env"],
        [
          "working directory",
          { workingDirectory: "/tmp/\ud800" },
          "working_directory",
        ],
      ] as const)(
        "rejects a lone surrogate in the %s before transport setup",
        (_name, override, field) => {
          const { h, rtc } = p2pSetup(() => {}, { transport });
          const sandbox = h.client.sandbox(SANDBOX);
          assert.throws(
            () => sandbox.exec({ command: ["echo"], ...override }),
            {
              name: "OwnSandValidationError",
              field,
              message: `${field} must be valid UTF-8`,
            },
          );
          expect(h.api.calls).toHaveLength(0);
          expect(rtc.connections).toHaveLength(0);
        },
      );
    },
  );

  test("runs an exec over one data channel without a relay grant", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.stdout(0, "p2p"));
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const input = {
      command: ["echo", "p2p 😀\ufffd"],
      env: { "key😀": "\ufffd", "key\ufffd": "😀" },
      workingDirectory: "/tmp/😀\ufffd",
    };
    const run = await h.clock.run(sandbox.run(input));
    expect(text(run.stdout)).toBe("p2p");
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
    const open = h.api.callsOf("OpenSession")[0]!.request as any;
    // Non-trickle: the offer is sent after gathering completed.
    expect(open.sdpOffer).toBe("v=0 fake-offer with candidates");
    expect(rtc.connections).toEqual([
      {
        config: { iceServers: [{ urls: ["stun:stun.ownsand.api.test:3478"] }] },
        label: "ownsand-data",
        ordered: true,
      },
    ]);
    const [request] = rtc.frames;
    expect(request!.kind).toBe(DataFrameKind.EXEC_REQUEST);
    expect(request!.streamId).toBe(1n);
    expect(request!.sandboxId).toBe(SANDBOX);
    expect(request!.payload).toMatchObject({
      case: "execRequest",
      value: input,
    });
    // A second operation uses the same session with a new stream ID.
    await h.clock.run(sandbox.run({ command: ["true"] }));
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(rtc.frames[1]!.streamId).toBe(2n);
  });

  test("sends the lowercase sandbox ID in frames and OpenSession for an uppercase handle", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX.toUpperCase());
    expect(sandbox.sandboxId).toBe(SANDBOX);
    await h.clock.run(sandbox.run({ command: ["true"] }));
    const open = h.api.callsOf("OpenSession")[0]!.request as any;
    expect(open.sandboxId).toBe(SANDBOX);
    expect(rtc.frames).not.toHaveLength(0);
    for (const frame of rtc.frames) {
      expect(frame.sandboxId).toBe(SANDBOX);
    }
  });

  test("a caller aborted while the shared session setup is pending sends no frame", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const controller = new AbortController();
    const reason = new Error("caller cancelled");
    const first = sandbox.run({ command: ["a"] });
    const second = sandbox
      .run({ command: ["b"], signal: controller.signal })
      .catch((e) => e);
    // Setup is pending (ICE gathering takes virtual time).
    await Promise.resolve();
    controller.abort(reason);
    const [run, error] = await h.clock.run(Promise.all([first, second]));
    expect(error).toBe(reason);
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(rtc.frames).toHaveLength(1);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
  });

  test("two callers with live signals both send a frame on the shared session", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const firstController = new AbortController();
    const secondController = new AbortController();
    const first = sandbox.run({
      command: ["a"],
      signal: firstController.signal,
    });
    const second = sandbox.run({
      command: ["b"],
      signal: secondController.signal,
    });
    const results = await h.clock.run(Promise.all([first, second]));

    for (const { result } of results) {
      expect(result).toMatchObject({
        kind: ExecResultKind.Exited,
        exitCode: 0n,
      });
    }
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(rtc.connections).toHaveLength(1);

    const requests = rtc.frames.filter(
      (frame) => frame.kind === DataFrameKind.EXEC_REQUEST,
    );
    expect(requests).toHaveLength(2);
    expect(
      requests.map(({ payload }) =>
        payload.case === "execRequest" ? payload.value.command : undefined,
      ),
    ).toEqual(expect.arrayContaining([["a"], ["b"]]));
    expect(new Set(requests.map(({ streamId }) => streamId)).size).toBe(2);
  });

  test("falls back to the relay when the data channel does not open within 10 seconds", async () => {
    const { h } = p2pSetup(() => {}, { neverOpen: true });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const result = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    // 100 ms of ICE gathering, then 10 seconds for the channel to open.
    expect(h.clock.now()).toBe(10_100);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
  });

  const exitingAgent: FakeAgent = (frame, peer) => {
    if (frame.kind === DataFrameKind.EXEC_REQUEST) {
      execEvent(peer, frame.streamId, ev.started());
      execEvent(peer, frame.streamId, ev.exited(0));
    }
  };

  describe.each([
    {
      phase: "ICE gathering",
      delay: (ms: number) => ({ gatherMs: ms }),
      timeoutMessage: "ICE gathering did not complete",
      start: 0,
    },
    {
      phase: "channel opening",
      delay: (ms: number) => ({ openDelayMs: ms }),
      timeoutMessage: "data channel did not open in time",
      start: 100,
    },
  ])(
    "$phase with delayed timeout dispatch",
    ({ delay, timeoutMessage, start }) => {
      function setupDelayedTimeout(ms: number, transport?: DataPathTransport) {
        const testSetup = p2pSetup(exitingAgent, { ...delay(ms), transport });
        const { clock } = testSetup.h;
        const sleep = clock.sleep.bind(clock);
        // Withhold only SDK setup timeouts. Fake WebRTC completion still runs
        // at its scheduled time, even at or after the SDK deadline.
        rs.spyOn(clock, "sleep").mockImplementation((ms, signal) =>
          sleep(ms === 10_000 && signal !== undefined ? Infinity : ms, signal),
        );
        return testSetup;
      }

      test("accepts completion just before the deadline", async () => {
        const { h, rtc } = setupDelayedTimeout(
          9_999,
          DataPathTransport.PEER_TO_PEER,
        );
        const result = await h.clock.run(
          h.client.sandbox(SANDBOX).run({ command: ["x"] }),
        );
        expect(result.result.kind).toBe(ExecResultKind.Exited);
        expect(rtc.frames).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test.each([10_000, 10_001])(
        "reports a peer timeout at %i ms",
        async (ms) => {
          const { h, rtc } = setupDelayedTimeout(
            ms,
            DataPathTransport.PEER_TO_PEER,
          );
          const pending = h.client.sandbox(SANDBOX).run({ command: ["x"] });
          await expect(h.clock.run(pending)).rejects.toMatchObject({
            code: Code.Unavailable,
            cause: expect.objectContaining({ message: timeoutMessage }),
          });
          expect(h.clock.now()).toBe(start + ms);
          expect(rtc.closedConnections).toBe(1);
          expect(rtc.frames).toHaveLength(0);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        },
      );

      test("falls back to the relay on late completion", async () => {
        const { h, rtc } = setupDelayedTimeout(10_001);
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const result = await h.clock.run(sandbox.run({ command: ["x"] }));
        expect(result.result.kind).toBe(ExecResultKind.Exited);
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
        expect(rtc.closedConnections).toBe(1);
        expect(rtc.frames).toHaveLength(0);
      });

      test("preserves caller cancellation when completion is due at the deadline", async () => {
        const { h, rtc } = setupDelayedTimeout(10_000);
        const controller = new AbortController();
        const reason = new Error("caller cancelled");
        void h.clock.sleep(start + 10_000).then(() => controller.abort(reason));
        const pending = h.client
          .sandbox(SANDBOX)
          .run({ command: ["x"], signal: controller.signal });
        await expect(h.clock.run(pending)).rejects.toBe(reason);
        await h.clock.advance(0);
        expect(rtc.closedConnections).toBe(1);
        expect(rtc.frames).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });
    },
  );

  test("starts the 10 second open limit after the answer, so a slow OpenSession keeps peer-to-peer", async () => {
    const { h, rtc } = p2pSetup(exitingAgent, { openSessionMs: 11_000 });
    const sandbox = h.client.sandbox(SANDBOX);
    const result = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    // 100 ms gathering, 11 s OpenSession, 50 ms until the channel opens.
    expect(h.clock.now()).toBe(11_150);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(rtc.frames).toHaveLength(1);
    expect(rtc.channels[0]!.readyState).toBe("open");
  });

  test("counts gathering and OpenSession separately from the open limit", async () => {
    const { h } = p2pSetup(exitingAgent, {
      gatherMs: 6_000,
      openSessionMs: 6_000,
      openDelayMs: 9_000,
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.clock.now()).toBe(21_000);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("falls back to the relay exactly 10 seconds after the answer when the channel never opens", async () => {
    const { h, rtc } = p2pSetup(() => {}, {
      neverOpen: true,
      openSessionMs: 6_000,
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    // 100 ms gathering and 6 s OpenSession, then the 10 second limit.
    expect(h.clock.now()).toBe(16_100);
    expect(rtc.channels[0]!.readyState).toBe("closed");
  });

  test("counts an open event that fires before the answer", async () => {
    const { h } = p2pSetup(exitingAgent, {
      openBeforeAnswer: true,
      openSessionMs: 11_000,
      openDelayMs: 60_000,
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.clock.now()).toBe(11_100);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("ends with the abort reason and closes the connection when the caller aborts while the channel opens", async () => {
    const { h, rtc } = p2pSetup(() => {}, { neverOpen: true });
    const controller = new AbortController();
    const reason = new Error("caller cancelled");
    const sandbox = h.client.sandbox(SANDBOX);
    const pending = sandbox
      .exec({ command: ["x"], signal: controller.signal })
      .wait()
      .catch((e) => e);
    // The answer is applied at 100 ms; abort 3 seconds into the open wait.
    await h.clock.advance(3_100);
    controller.abort(reason);
    const error = await h.clock.run(pending);
    expect(error).toBe(reason);
    expect(h.clock.now()).toBe(3_100);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("keeps the 10 second ICE gathering limit", async () => {
    const { h } = p2pSetup(() => {}, { gatherMs: 10_500 });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    expect(h.clock.now()).toBe(10_000);
    expect(h.api.callsOf("OpenSession")).toHaveLength(0);
  });

  test("continues an exec on the relay with AttachExec after the channel fails, never running it again", async () => {
    const { h } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.stdout(0, "abc"));
        queueMicrotask(() => queueMicrotask(() => peer.fail()));
      }
    });
    h.api.stream(RelayService, "AttachExec", function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.started());
      yield attachMsg(ev.stdout(3, "def"));
      yield attachMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const run = await h.clock.run(sandbox.run({ command: ["x"] }));
    expect(text(run.stdout)).toBe("abcdef");
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    expect(h.api.callsOf("Exec")).toHaveLength(0);
    expect((h.api.callsOf("AttachExec")[0]!.request as any).stdoutOffset).toBe(
      3n,
    );
  });

  test("opens a new session after a session end and continues the exec there", async () => {
    let requests = 0;
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        requests++;
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.stdout(0, "a"));
        queueMicrotask(() =>
          queueMicrotask(() => peer.endSession(SessionEndReason.EXPIRED)),
        );
      }
      if (frame.kind === DataFrameKind.EXEC_ATTACH_REQUEST) {
        const req = (frame as DataFrame & { payload: { value: any } }).payload
          .value;
        expect(req.stdoutOffset).toBe(1n);
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.stdout(1, "b"));
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const run = await h.clock.run(sandbox.run({ command: ["x"] }));
    expect(text(run.stdout)).toBe("ab");
    expect(requests).toBe(1);
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(rtc.connections).toHaveLength(2);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
  });

  test("keeps the shared session setup running when the first caller aborts and another caller waits", async () => {
    const { h, rtc } = p2pSetup(exitingAgent, {
      openSessionMs: 5_000,
      ignoreSignalingAbort: "OpenSession",
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const controller = new AbortController();
    const reason = new Error("first caller cancelled");
    let abortedAt = -1;
    const first = sandbox
      .run({ command: ["a"], signal: controller.signal })
      .catch((e) => {
        abortedAt = h.clock.now();
        return e;
      });
    const second = sandbox.run({ command: ["b"] });
    await h.clock.advance(1_000);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    controller.abort(reason);
    expect(await h.clock.run(first, 0)).toBe(reason);
    expect(abortedAt).toBe(1_000);
    expect(rtc.channels[0]!.readyState).toBe("connecting");

    const run = await h.clock.run(second);
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(rtc.connections).toHaveLength(1);
    expect(rtc.channels[0]!.readyState).toBe("open");
    expect(rtc.frames).toHaveLength(1);
  });

  test("cancels the shared session setup only when every waiting caller aborted, then starts a fresh one", async () => {
    const { h, rtc } = p2pSetup(exitingAgent);
    const sandbox = h.client.sandbox(SANDBOX);
    const a = new AbortController();
    const b = new AbortController();
    const reasonA = new Error("a cancelled");
    const reasonB = new Error("b cancelled");
    const first = sandbox
      .run({ command: ["a"], signal: a.signal })
      .catch((e) => e);
    const second = sandbox
      .run({ command: ["b"], signal: b.signal })
      .catch((e) => e);
    await h.clock.advance(50);
    a.abort(reasonA);
    await h.clock.advance(20);
    // One caller still waits, so the setup is still running.
    expect(rtc.channels[0]!.readyState).not.toBe("closed");
    b.abort(reasonB);
    const errors = await h.clock.run(Promise.all([first, second]));
    expect(errors).toEqual([reasonA, reasonB]);
    // Nothing is left to wait for the setup: it was cancelled before the
    // offer was sent, and the connection is closed.
    expect(h.api.callsOf("OpenSession")).toHaveLength(0);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    // A later caller starts a new setup.
    const run = await h.clock.run(sandbox.run({ command: ["c"] }));
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(rtc.connections).toHaveLength(2);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
  });

  test("the last waiter closes the peer and starts fresh before the abandoned answer arrives", async () => {
    const { h, rtc } = p2pSetup(exitingAgent, {
      ignoreSignalingAbort: "OpenSession",
    });
    let firstAnswerDelivered = false;
    h.api.unary(DataPathService, "OpenSession", async (_request, call) => {
      if (call.index === 0) {
        await h.clock.sleep(5_000);
        firstAnswerDelivered = true;
      }
      return { sdpAnswer: "v=0 fake-answer" };
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const controller = new AbortController();
    const reason = new Error("caller cancelled");
    const pending = sandbox
      .run({ command: ["a"], signal: controller.signal })
      .catch((e) => e);
    // 100 ms of gathering, then OpenSession is in flight.
    await h.clock.advance(1_000);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    controller.abort(reason);
    expect(await h.clock.run(pending, 0)).toBe(reason);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(firstAnswerDelivered).toBe(false);

    const run = await h.clock.run(sandbox.run({ command: ["b"] }));
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(firstAnswerDelivered).toBe(false);
    expect(rtc.channels[1]!.readyState).toBe("open");

    await h.clock.advance(5_000);
    expect(firstAnswerDelivered).toBe(true);
    const reused = await h.clock.run(sandbox.run({ command: ["c"] }));
    expect(reused.result.kind).toBe(ExecResultKind.Exited);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(rtc.channels[1]!.readyState).toBe("open");
    expect(rtc.connections).toHaveLength(2);
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
  });

  test("keeps peer routing when OpenSession returns Canceled after the last caller aborts", async () => {
    const { h, rtc, ctx, entered, response, signals, deliveredErrors } =
      lateOpenSessionSetup();
    const sandbox = new Sandbox(
      ctx,
      h.client.snapshots,
      rtc.RTCPeerConnection,
      undefined,
      undefined,
    );
    const controller = new AbortController();
    const reason = new Error("caller cancelled");
    const scriptedError = new ConnectError(
      "scripted transport cancellation",
      Code.Canceled,
    );
    const pending = sandbox
      .run({ command: ["a"], signal: controller.signal })
      .catch((error: unknown) => error);
    await h.clock.run(entered.promise);
    expect(signals).toHaveLength(1);
    expect(signals[0]?.aborted).toBe(false);
    controller.abort(reason);
    expect(await h.clock.run(pending, 0)).toBe(reason);
    expect(signals[0]?.reason).toBe(reason);
    expect(deliveredErrors).toHaveLength(0);
    expect(rtc.channels[0]!.readyState).toBe("closed");

    response.resolve(scriptedError);
    await h.clock.settle();
    expect(signals).toHaveLength(1);
    expect(deliveredErrors).toHaveLength(1);
    expect(deliveredErrors[0]).toBe(scriptedError);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(rtc.frames).toHaveLength(0);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("peer setup keeps the exact abort reason when OpenSession delivers a different error", async () => {
    const { h, rtc, ctx, entered, response, deliveredErrors } =
      lateOpenSessionSetup();
    const controller = new AbortController();
    const reason = new Error("caller cancelled");
    const scriptedError = new ConnectError(
      "scripted transport cancellation",
      Code.Canceled,
    );
    const pending = PeerSession.open(
      ctx,
      rtc.RTCPeerConnection,
      controller.signal,
    ).catch((error: unknown) => error);
    await h.clock.run(entered.promise);
    controller.abort(reason);
    expect(await h.clock.run(pending, 0)).toBe(reason);
    expect(rtc.channels[0]!.readyState).toBe("closed");
    expect(deliveredErrors).toHaveLength(0);

    response.resolve(scriptedError);
    await h.clock.settle();
    expect(deliveredErrors).toEqual([scriptedError]);
  });

  test("a late session end from a retired session keeps the replacement session", async () => {
    const peers: FakeAgentPeer[] = [];
    // Every attach request that any fake peer received, with its peer index.
    const attaches: { peerIndex: number; request: AttachExecRequest }[] = [];
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        const request = (frame as DataFrame & { payload: { value: any } })
          .payload.value;
        execEvent(peer, frame.streamId, ev.started());
        if (request.command[0] === "a") {
          // Command "a" keeps running until its session ends.
          execEvent(peer, frame.streamId, ev.stdout(0, "a"));
          peers.push(peer);
        } else {
          execEvent(peer, frame.streamId, ev.exited(0));
        }
      }
      if (frame.kind === DataFrameKind.EXEC_ATTACH_REQUEST) {
        attaches.push({
          peerIndex: rtc.peers.indexOf(peer),
          request: (
            frame as DataFrame & {
              payload: { value: AttachExecRequest };
            }
          ).payload.value,
        });
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    // Consumer one starts on session one and then stops reading.
    const first = sandbox.exec({ command: ["a"] });
    const events = first[Symbol.asyncIterator]();
    const firstEvent = await h.clock.run(events.next());
    expect(firstEvent.done).toBe(false);
    expect(firstEvent.value).toMatchObject({ type: ExecEventType.Started });
    const execId = (firstEvent.value as { execId: string }).execId;
    expect(peers).toHaveLength(1);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    // The agent ends session one while consumer one is not reading.
    peers[0]!.endSession(SessionEndReason.EXPIRED);
    await h.clock.advance(10);
    // A second call replaces the session.
    await h.clock.run(sandbox.exec({ command: ["b"] }).wait());
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    // Consumer one resumes and reports the end of the retired session. It
    // continues on the replacement and opens no third session.
    const resumedStdout: string[] = [];
    await h.clock.run(
      (async () => {
        for (;;) {
          const next = await events.next();
          if (next.done) return;
          if (next.value.type === ExecEventType.Stdout) {
            resumedStdout.push(new TextDecoder().decode(next.value.data));
          }
        }
      })(),
    );
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(rtc.connections).toHaveLength(2);
    expect(rtc.channels[1]!.readyState).toBe("open");
    // The replacement peer received exactly one attach for the original exec,
    // resuming after the one stdout byte that consumer one already saw.
    expect(attaches).toHaveLength(1);
    expect(attaches[0]!.peerIndex).toBe(1);
    expect(attaches[0]!.request.execId).toBe(execId);
    expect(attaches[0]!.request.stdoutOffset).toBe(1n);
    expect(attaches[0]!.request.stderrOffset).toBe(0n);
    expect(resumedStdout.join("")).toBe("a");
    expect(await h.clock.run(first.wait())).toMatchObject({
      kind: ExecResultKind.Exited,
      exitCode: 0n,
    });
    // A third operation still uses the replacement.
    await h.clock.run(sandbox.run({ command: ["c"] }));
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(rtc.connections).toHaveLength(2);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
  });

  describe("a write retry that waits for a replacement session", () => {
    const WINDOW_MS = 60_000;

    /**
     * The first chunk of "/f" fails as `unavailable`, the session then ends,
     * and the second OpenSession stays pending until `answer` resolves.
     */
    async function failedWrite(
      options: {
        signal?: AbortSignal;
        /** Delay of the acknowledgement of a retried chunk. */
        ackDelayMs?: number;
        /** Runs when the second OpenSession answer is delivered. */
        onAnswer?: () => void;
      } = {},
    ) {
      let failedAt: number | undefined;
      const { h, rtc } = p2pSetup(
        (frame, peer) => {
          if (frame.payload.case !== "fileWriteChunk") return;
          const req = frame.payload.value;
          if (failedAt === undefined) {
            failedAt = h.clock.now();
            peer.send({
              streamId: frame.streamId,
              sandboxId: SANDBOX,
              kind: DataFrameKind.ERROR,
              payload: {
                case: "error",
                value: { code: 14, message: "guest helper is not reachable" },
              },
            });
            return;
          }
          const acknowledge = () =>
            peer.send({
              streamId: frame.streamId,
              sandboxId: SANDBOX,
              kind: DataFrameKind.FILE_WRITE_RESULT,
              payload: {
                case: "fileWriteResult",
                value: {
                  writeId: req.writeId,
                  offset: req.offset,
                  length: BigInt(req.data.length),
                  finished: true,
                  sizeBytes: req.finish?.sizeBytes ?? 0n,
                },
              },
            });
          if (options.ackDelayMs === undefined) {
            acknowledge();
          } else {
            void h.clock.sleep(options.ackDelayMs).then(acknowledge);
          }
        },
        { ignoreSignalingAbort: "OpenSession" },
      );
      const answer = Promise.withResolvers<void>();
      h.api.unary(DataPathService, "OpenSession", async (_request, call) => {
        if (call.index === 1) {
          await answer.promise;
          options.onAnswer?.();
        }
        return { sdpAnswer: "v=0 fake-answer" };
      });
      const sandbox = h.client.sandbox(SANDBOX);
      let settled = false;
      const outcome = sandbox
        .writeFile("/f", "data", { signal: options.signal })
        .catch((error: unknown) => error)
        .finally(() => {
          settled = true;
        });
      // The chunk fails and the retry enters its back-off.
      await h.clock.advance(200);
      expect(failedAt).toBeDefined();
      rtc.peers[0]!.endSession(SessionEndReason.EXPIRED);
      await h.clock.advance(1_000);
      expect(h.api.callsOf("OpenSession")).toHaveLength(2);
      return {
        h,
        rtc,
        sandbox,
        outcome,
        answer,
        settled: () => settled,
        deadline: failedAt! + WINDOW_MS,
      };
    }

    function expectLastFailure(error: unknown) {
      expect(error).toBeInstanceOf(ConnectError);
      expect(error).toMatchObject({
        code: Code.Unavailable,
        rawMessage: "guest helper is not reachable",
      });
    }

    test("ends at expiry with the last failure while the setup stays pending", async () => {
      const w = await failedWrite();
      await w.h.clock.advance(w.deadline - 1 - w.h.clock.now());
      expect(w.settled()).toBe(false);
      await w.h.clock.advance(1);
      expect(w.settled()).toBe(true);
      expectLastFailure(await w.outcome);
      expect(w.rtc.channels[1]!.readyState).toBe("closed");
      w.answer.resolve();
      await w.h.clock.advance(WINDOW_MS);
      expect(w.rtc.frames).toHaveLength(1);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(w.h.api.callsOf("OpenSession")).toHaveLength(2);
      expect(w.sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    });

    test("keeps the shared setup for another write that waits for it", async () => {
      const w = await failedWrite();
      const second = w.sandbox
        .writeFile("/g", "other")
        .catch((error: unknown) => error);
      await w.h.clock.advance(w.deadline - w.h.clock.now());
      expectLastFailure(await w.outcome);
      expect(w.rtc.channels[1]!.readyState).toBe("connecting");
      expect(w.rtc.frames).toHaveLength(1);
      w.answer.resolve();
      expect(await w.h.clock.run(second)).toMatchObject({ sizeBytes: 5n });
      expect(w.rtc.frames).toHaveLength(2);
      expect(
        w.rtc.frames.map((frame) =>
          frame.payload.case === "fileWriteChunk"
            ? frame.payload.value.path
            : undefined,
        ),
      ).toEqual(["/f", "/g"]);
      expect(w.rtc.connections).toHaveLength(2);
      expect(w.h.api.callsOf("OpenSession")).toHaveLength(2);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("sends nothing when the selection settles at expiry before the deadline timer runs", async () => {
      // Only the time that the SDK reads jumps; the virtual timers, and so the
      // deadline timer, stay where they are.
      let skewMs = 0;
      const w = await failedWrite({
        onAnswer: () => {
          skewMs = WINDOW_MS;
        },
      });
      const now = w.h.clock.now.bind(w.h.clock);
      w.h.clock.now = () => now() + skewMs;
      w.answer.resolve();
      await w.h.clock.advance(1_000);
      expect(w.settled()).toBe(true);
      expectLastFailure(await w.outcome);
      expect(now()).toBeLessThan(w.deadline);
      expect(w.rtc.channels[1]!.readyState).toBe("open");
      expect(w.rtc.frames).toHaveLength(1);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("starts no relay call when the selection falls back to the relay at expiry", async () => {
      let skewMs = 0;
      const w = await failedWrite({
        onAnswer: () => {
          skewMs = WINDOW_MS;
          throw ownsandError(
            Code.FailedPrecondition,
            "the sandbox is not running",
          );
        },
      });
      const now = w.h.clock.now.bind(w.h.clock);
      w.h.clock.now = () => now() + skewMs;
      w.answer.resolve();
      await w.h.clock.advance(1_000);
      expect(w.settled()).toBe(true);
      expectLastFailure(await w.outcome);
      expect(w.rtc.frames).toHaveLength(1);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(w.h.api.callsOf("WriteFile")).toHaveLength(0);
    });

    test("sends the identical request in time and accepts an acknowledgement after expiry", async () => {
      const w = await failedWrite({ ackDelayMs: 2 * WINDOW_MS });
      await w.h.clock.advance(w.deadline - 1_000 - w.h.clock.now());
      w.answer.resolve();
      expect(await w.h.clock.run(w.outcome)).toMatchObject({ sizeBytes: 4n });
      expect(w.h.clock.now()).toBeGreaterThan(w.deadline);
      expect(w.rtc.frames).toHaveLength(2);
      expect(w.rtc.frames[1]!.payload).toEqual(w.rtc.frames[0]!.payload);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("ends with the caller's reason on a cancel before expiry", async () => {
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const w = await failedWrite({ signal: controller.signal });
      controller.abort(reason);
      expect(await w.h.clock.run(w.outcome, 0)).toBe(reason);
      expect(w.rtc.channels[1]!.readyState).toBe("closed");
      expect(w.rtc.frames).toHaveLength(1);
    });

    test("ends with the closed error on a handle close before expiry", async () => {
      const w = await failedWrite();
      w.sandbox.close();
      expect(await w.h.clock.run(w.outcome, 0)).toBeInstanceOf(
        OwnSandHandleClosedError,
      );
      expect(w.rtc.channels[1]!.readyState).toBe("closed");
      expect(w.rtc.frames).toHaveLength(1);
    });
  });

  test("rejects a negative file offset and a bad attach exec request before any session or relay call", () => {
    const { h, rtc } = p2pSetup(exitingAgent);
    const sandbox = h.client.sandbox(SANDBOX);
    const attempts: [() => unknown, string][] = [
      [() => sandbox.readFile("/f", { offset: -1n }), "offset"],
      [() => sandbox.attachExec("", {}), "exec_id"],
      [
        () =>
          sandbox.attachExec("0192f4b6-8000-7000-8000-000000000001", {
            stdoutOffset: -1n,
          }),
        "stdout_offset",
      ],
      [
        () =>
          sandbox.attachExec("0192f4b6-8000-7000-8000-000000000001", {
            stderrOffset: -1n,
          }),
        "stderr_offset",
      ],
    ];
    for (const [attempt, field] of attempts) {
      let error: unknown;
      try {
        attempt();
      } catch (e) {
        error = e;
      }
      expect(error).toBeInstanceOf(OwnSandValidationError);
      expect((error as OwnSandValidationError).field).toBe(field);
    }
    expect(h.api.calls).toHaveLength(0);
    expect(rtc.connections).toHaveLength(0);
  });

  describe.each([
    { mode: "auto", transport: undefined },
    { mode: "forced peer", transport: DataPathTransport.PEER_TO_PEER },
  ])("local peer setup credentials ($mode)", ({ transport }) => {
    const token = "osk_test_0123456789abcdef";

    describe.each([
      { rpc: "GetIceServers", iceCalls: 0 },
      { rpc: "OpenSession", iceCalls: 1 },
    ])("$rpc", ({ iceCalls }) => {
      test.each([
        {
          failure: "throws",
          accessToken: () => {
            throw new Error("token source failed");
          },
        },
        {
          failure: "rejects",
          accessToken: () => Promise.reject(new Error("token source failed")),
        },
        { failure: "returns an empty token", accessToken: () => "" },
      ])(
        "keeps peer routing when the callback $failure",
        async ({ accessToken }) => {
          let tokenCalls = 0;
          const { h, rtc } = p2pSetup(exitingAgent, {
            transport,
            accessToken: () =>
              ++tokenCalls === iceCalls + 1 ? accessToken() : token,
          });
          const sandbox = h.client.sandbox(SANDBOX);
          const error = await h.clock
            .run(sandbox.run({ command: ["x"] }))
            .catch((error: unknown) => error);

          expect(error).toBeInstanceOf(ConnectError);
          expect((error as ConnectError).cause).toBeInstanceOf(
            OwnSandCredentialError,
          );
          expect(classifyFailure(error)).toBe(FailureClass.Terminal);
          expect(h.api.callsOf("GetIceServers")).toHaveLength(iceCalls);
          expect(h.api.callsOf("OpenSession")).toHaveLength(0);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
          expect(rtc.connections).toHaveLength(iceCalls);
          expect(rtc.closedConnections).toBe(iceCalls);
          expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);

          const run = await h.clock.run(sandbox.run({ command: ["x"] }));
          expect(run.result.kind).toBe(ExecResultKind.Exited);
          expect(h.api.callsOf("GetIceServers")).toHaveLength(iceCalls + 1);
          expect(h.api.callsOf("OpenSession")).toHaveLength(1);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
          expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
        },
      );
    });
  });

  test("retries peer setup after a local token failure following a session end", async () => {
    let peer: FakeAgentPeer | undefined;
    let tokenCalls = 0;
    const { h, rtc } = p2pSetup(
      (frame, activePeer) => {
        peer = activePeer;
        exitingAgent(frame, activePeer);
      },
      {
        accessToken: () =>
          ++tokenCalls === 3 ? "" : "osk_test_0123456789abcdef",
      },
    );
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.run({ command: ["x"] }));
    peer!.endSession(SessionEndReason.EXPIRED);
    await h.clock.settle();

    const error = await h.clock
      .run(sandbox.run({ command: ["x"] }))
      .catch((error: unknown) => error);
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).cause).toBeInstanceOf(
      OwnSandCredentialError,
    );
    expect(classifyFailure(error)).toBe(FailureClass.Terminal);
    expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(rtc.closedConnections).toBe(1);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);

    const run = await h.clock.run(sandbox.run({ command: ["x"] }));
    expect(run.result.kind).toBe(ExecResultKind.Exited);
    expect(h.api.callsOf("GetIceServers")).toHaveLength(2);
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
  });

  test("ends the operation when a new session cannot be authorized", async () => {
    const { h } = p2pSetup(() => {});
    h.api.unary(DataPathService, "OpenSession", () => {
      throw new ConnectError("membership ended", Code.NotFound);
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error.code).toBe(Code.NotFound);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("uses the relay once when OpenSession reports a sandbox that is not running", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    });
    h.api.unary(DataPathService, "OpenSession", (_req, call) => {
      if (call.index === 0) {
        throw new ConnectError(
          "sandbox is not running",
          Code.FailedPrecondition,
        );
      }
      return {
        sessionId: `session-${call.index + 1}`,
        sdpAnswer: "v=0 fake-answer",
        expiresIn: { seconds: 3600n },
      };
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const result = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
    expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    // The handle stayed on peer-to-peer: the next operation opens a session.
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(h.api.callsOf("OpenSession")).toHaveLength(2);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
    expect(rtc.frames).toHaveLength(1);
  });

  test("a forced PEER_TO_PEER transport returns the failed_precondition of OpenSession", async () => {
    const { h } = p2pSetup(() => {}, {
      transport: DataPathTransport.PEER_TO_PEER,
    });
    h.api.unary(DataPathService, "OpenSession", () => {
      throw new ConnectError("sandbox is not running", Code.FailedPrecondition);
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
    expect(error.code).toBe(Code.FailedPrecondition);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("moves the handle to the relay when OpenSession fails with another error", async () => {
    const { h } = p2pSetup(() => {});
    h.api.unary(DataPathService, "OpenSession", () => {
      throw new ConnectError("agent unreachable", Code.Unavailable);
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
  });

  test("moves the handle to the relay when the agent reports its session capacity as resource_exhausted", async () => {
    const { h } = p2pSetup(() => {});
    h.api.unary(DataPathService, "OpenSession", () => {
      throw new ConnectError(
        "agent peer-to-peer session capacity reached",
        Code.ResourceExhausted,
      );
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const result = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(result.kind).toBe(ExecResultKind.Exited);
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
  });

  test("a forced PEER_TO_PEER transport reports a resource_exhausted OpenSession as unavailable", async () => {
    const { h } = p2pSetup(() => {}, {
      transport: DataPathTransport.PEER_TO_PEER,
    });
    h.api.unary(DataPathService, "OpenSession", () => {
      throw new ConnectError(
        "agent peer-to-peer session capacity reached",
        Code.ResourceExhausted,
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
    // A forced PEER_TO_PEER handle reports a setup failure as an unavailable
    // data path error and never asks for a relay grant.
    expect(error).toBeInstanceOf(DataPathError);
    expect((error as DataPathError).code).toBe(Code.Unavailable);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  describe("when the WebRTC constructor throws", () => {
    /** A peer connection constructor that throws, with the throw recorded. */
    function throwingWebRtc(
      error: Error,
      onConstruct: () => void = () => {},
    ): { RTCPeerConnection: PeerConnectionConstructor; constructed: number[] } {
      const constructed: number[] = [];
      return {
        constructed,
        RTCPeerConnection: class {
          constructor() {
            constructed.push(constructed.length);
            onConstruct();
            throw error;
          }
        } as unknown as PeerConnectionConstructor,
      };
    }

    function throwingSetup(
      webrtc: { RTCPeerConnection: PeerConnectionConstructor },
      transport?: DataPathTransport,
    ) {
      const h = setup({ webrtc, transport });
      h.api.unary(DataPathService, "GetIceServers", () => ({
        iceServers: [{ urls: ["stun:stun.ownsand.api.test:3478"] }],
      }));
      h.api.unary(DataPathService, "OpenSession", () => ({
        sessionId: "session-1",
        sdpAnswer: "v=0 fake-answer",
        expiresIn: { seconds: 3600n },
      }));
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });
      return h;
    }

    test("an automatic transport uses the relay and keeps the handle on it", async () => {
      const webrtc = throwingWebRtc(new Error("native webrtc unavailable"));
      const h = throwingSetup(webrtc);
      const sandbox = h.client.sandbox(SANDBOX);
      const result = await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
      expect(result.kind).toBe(ExecResultKind.Exited);
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      expect(webrtc.constructed).toHaveLength(1);
      expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      // The handle stays on the relay: no later operation builds a peer.
      await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
      expect(webrtc.constructed).toHaveLength(1);
      expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
    });

    test("a forced PEER_TO_PEER transport returns a data path error with the original cause", async () => {
      const original = new Error("native webrtc unavailable");
      const webrtc = throwingWebRtc(original);
      const h = throwingSetup(webrtc, DataPathTransport.PEER_TO_PEER);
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
      expect(error.cause).toBeInstanceOf(PeerUnavailableError);
      expect(error.cause.message).toBe("peer-to-peer setup failed");
      expect(error.cause.cause).toBe(original);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("a caller abort ends with the abort reason and starts no relay", async () => {
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const webrtc = throwingWebRtc(
        new Error("native webrtc unavailable"),
        () => controller.abort(reason),
      );
      const h = throwingSetup(webrtc);
      const sandbox = h.client.sandbox(SANDBOX);
      const error = await h.clock
        .run(sandbox.exec({ command: ["x"], signal: controller.signal }).wait())
        .catch((e) => e);
      expect(error).toBe(reason);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  });

  for (const code of [
    Code.Unauthenticated,
    Code.PermissionDenied,
    Code.InvalidArgument,
  ]) {
    test(`ends the operation when OpenSession fails with ${Code[code]}`, async () => {
      const { h } = p2pSetup(() => {});
      h.api.unary(DataPathService, "OpenSession", () => {
        throw new ConnectError("rejected", code);
      });
      const error = await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expect(error.code).toBe(code);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  }

  for (const transport of [undefined, DataPathTransport.PEER_TO_PEER]) {
    test(`ends the operation without the relay when OpenSession fails with a billing error (transport ${transport === undefined ? "auto" : DataPathTransport[transport]})`, async () => {
      const { h } = p2pSetup(() => {}, { transport });
      h.api.unary(DataPathService, "OpenSession", () => {
        throw ownsandError(
          Code.ResourceExhausted,
          "suspended; see https://accounts.delino.io",
          { billingReason: BillingReason.SUSPENDED },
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
      expect(billingReasonOf(error)).toBe(BillingReason.SUSPENDED);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  }

  describe("binary data channel messages of any realm", () => {
    /** A Uint8Array that a `node:vm` context built, so `instanceof` misses it. */
    const foreignBytes = (bytes: Uint8Array): Uint8Array =>
      runInNewContext("(src) => Uint8Array.from(src)")(bytes) as Uint8Array;
    /** A view of `bytes` inside a larger foreign buffer with sentinel bytes. */
    const foreignView = (bytes: Uint8Array): Uint8Array => {
      const padded = foreignBytes(
        new Uint8Array([
          ...Array(7).fill(0xee),
          ...bytes,
          ...Array(5).fill(0xdd),
        ]),
      );
      return padded.subarray(7, 7 + bytes.length);
    };
    const localView = (bytes: Uint8Array): Uint8Array => {
      const padded = new Uint8Array([
        ...Array(7).fill(0xee),
        ...bytes,
        ...Array(5).fill(0xdd),
      ]);
      return padded.subarray(7, 7 + bytes.length);
    };

    const valid: [string, (bytes: Uint8Array) => unknown][] = [
      ["a same-realm ArrayBuffer", (b) => b.slice().buffer],
      ["a same-realm Uint8Array", (b) => b.slice()],
      ["a same-realm Uint8Array view", localView],
      ["a cross-realm ArrayBuffer", (b) => foreignBytes(b).buffer],
      ["a cross-realm Uint8Array", foreignBytes],
      ["a cross-realm Uint8Array view", foreignView],
    ];
    const invalid: [string, (bytes: Uint8Array) => unknown][] = [
      ["a string", () => "not binary"],
      ["a same-realm DataView", (b) => new DataView(b.slice().buffer)],
      [
        "a cross-realm DataView",
        (b) =>
          runInNewContext("(src) => new DataView(Uint8Array.from(src).buffer)")(
            b,
          ),
      ],
    ];

    /** An agent that answers an exec with raw messages that `wrap` builds. */
    function rawAgent(
      channelOf: () => { receive(data: unknown): void },
      wrap: (bytes: Uint8Array) => unknown,
    ): FakeAgent {
      return (frame) => {
        if (frame.kind !== DataFrameKind.EXEC_REQUEST) return;
        for (const event of [ev.started(), ev.stdout(0, "ok"), ev.exited(0)]) {
          const reply = create(DataFrameSchema, {
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.EXEC_EVENT,
            payload: { case: "execEvent", value: { event } },
          });
          for (const message of encodeMessages(reply)) {
            // A copy, so that no message shares bytes with the encoder.
            channelOf().receive(wrap(message.slice()));
          }
        }
      };
    }

    for (const [name, wrap] of valid) {
      test(`${name} reaches the decoder and leaves the session usable`, async () => {
        const holder: { p?: ReturnType<typeof p2pSetup> } = {};
        const p = p2pSetup(
          rawAgent(() => holder.p!.rtc.channels[0]!, wrap),
          { transport: DataPathTransport.PEER_TO_PEER },
        );
        holder.p = p;
        const { h, rtc } = p;
        const sandbox = h.client.sandbox(SANDBOX);
        const first = await h.clock.run(sandbox.run({ command: ["a"] }));
        expect(text(first.stdout)).toBe("ok");
        expect(first.result.kind).toBe(ExecResultKind.Exited);
        // The same session serves the next operation.
        const second = await h.clock.run(sandbox.run({ command: ["b"] }));
        expect(text(second.stdout)).toBe("ok");
        expect(rtc.channels).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });
    }

    for (const [name, wrap] of invalid) {
      test(`${name} ends the session as a non-binary message`, async () => {
        const holder: { p?: ReturnType<typeof p2pSetup> } = {};
        const p = p2pSetup(
          rawAgent(() => holder.p!.rtc.channels[0]!, wrap),
          { transport: DataPathTransport.PEER_TO_PEER },
        );
        holder.p = p;
        const { h } = p;
        const sandbox = h.client.sandbox(SANDBOX);
        const error = await h.clock
          .run(sandbox.run({ command: ["a"] }))
          .catch((e) => e);
        expect(error).toBeInstanceOf(DataPathError);
        const cause = (error as DataPathError).cause;
        expect(cause).toBeInstanceOf(PeerUnavailableError);
        expect((cause as Error).message).toBe(
          "non-binary data channel message",
        );
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });
    }
  });

  describe("when a data channel message fails to decode", () => {
    const codecError = new FrameCodecError("scripted codec failure");
    const sessionEnd = create(DataFrameSchema, {
      streamId: 1n,
      kind: DataFrameKind.SESSION_END,
      payload: {
        case: "sessionEnd",
        value: { reason: SessionEndReason.EXPIRED },
      },
    });

    test.each([
      {
        name: "dispatches completed frames once and in wire order",
        prefix: [ev.stdout(0, "one"), ev.stdout(3, "two")],
        sessionEnd: false,
        expectedOutput: ["one", "two"],
        expectedError: new PeerUnavailableError(codecError.message),
      },
      {
        name: "closes immediately when no frame completed",
        prefix: [],
        sessionEnd: false,
        expectedOutput: [],
        expectedError: new PeerUnavailableError(codecError.message),
      },
      {
        name: "keeps the session-end reason and stops dispatch there",
        prefix: [ev.stdout(0, "one")],
        sessionEnd: true,
        expectedOutput: ["one"],
        expectedError: new SessionEndedError(SessionEndReason.EXPIRED),
      },
    ])("$name", async (scenario) => {
      const { h, rtc } = p2pSetup(() => {});
      const session = await h.clock.run(
        PeerSession.open(
          {
            clock: h.clock,
            ids: new UuidV7Generator(() => h.clock.wallNow()),
            dataPath: h.client.dataPath,
            apiOrigin: h.client.origin,
            relayFor: () => h.client.relay,
            sandboxes: h.client.sandboxes,
            activity: new ActivityRegistry(),
            logger: undefined,
            organizationId: ORG,
            sandboxId: SANDBOX,
          },
          rtc.RTCPeerConnection,
          undefined,
        ),
      );
      const output: string[] = [];
      const stream = session.exec(
        { case: "execRequest", value: create(ExecRequestSchema) },
        undefined,
      );
      const result = assert.rejects(async () => {
        for await (const { event } of stream) {
          if (event.case === "stdout") {
            output.push(text(event.value.data));
          }
        }
      }, scenario.expectedError);
      await h.clock.settle();
      const request = rtc.frames[0]!;
      const stdoutFrame = (event: ReturnType<typeof ev.stdout>) =>
        create(DataFrameSchema, {
          streamId: request.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.EXEC_EVENT,
          payload: { case: "execEvent", value: { event } },
        });
      const frames = scenario.prefix.map(stdoutFrame);
      if (scenario.sessionEnd) {
        frames.push(sessionEnd, stdoutFrame(ev.stdout(3, "after end")));
      }
      const channel = rtc.channels[0]!;
      const decode = rs.spyOn(FrameDecoder.prototype, "push");
      try {
        decode.mockReturnValueOnce({ frames, error: codecError });
        channel.receive(new Uint8Array());
      } finally {
        decode.mockRestore();
      }

      await h.clock.run(result);
      expect(output).toEqual(scenario.expectedOutput);
      expect(channel.readyState).toBe("closed");
      expect(session.terminalError).toBeDefined();
    });
  });

  describe("when GetIceServers fails", () => {
    const relayOperations = {
      exec: {
        install(h: ReturnType<typeof p2pSetup>["h"]) {
          h.api.stream(RelayService, "Exec", function* () {
            yield execMsg(ev.accepted());
            yield execMsg(ev.exited(0));
          });
        },
        run: (h: ReturnType<typeof p2pSetup>["h"], sandbox: Sandbox) =>
          h.clock.run(sandbox.exec({ command: ["x"] }).wait()),
      },
      readFile: {
        install(h: ReturnType<typeof p2pSetup>["h"]) {
          h.api.stream(RelayService, "ReadFile", function* () {
            yield file.accepted();
            yield file.chunk(0, "hi");
            yield file.end(2);
          });
        },
        run: (h: ReturnType<typeof p2pSetup>["h"], sandbox: Sandbox) =>
          h.clock.run(sandbox.readFileBytes("/a")),
      },
      writeFile: {
        install(h: ReturnType<typeof p2pSetup>["h"]) {
          h.api.unary(RelayService, "WriteFile", (req) => ({
            writeId: req.writeId,
            offset: req.offset,
            length: BigInt(req.data.length),
            finished: true,
            sizeBytes: req.finish?.sizeBytes ?? 0n,
          }));
        },
        run: (h: ReturnType<typeof p2pSetup>["h"], sandbox: Sandbox) =>
          h.clock.run(sandbox.writeFile("/b", "hello")),
      },
    };

    for (const code of [
      Code.Unavailable,
      Code.Internal,
      Code.DeadlineExceeded,
      Code.ResourceExhausted,
    ]) {
      for (const [name, operation] of Object.entries(relayOperations)) {
        test(`${name} completes over the relay when GetIceServers fails with ${Code[code]}`, async () => {
          const { h, rtc } = p2pSetup(() => {});
          h.api.unary(DataPathService, "GetIceServers", () => {
            throw new ConnectError("down", code);
          });
          operation.install(h);
          const sandbox = h.client.sandbox(SANDBOX);
          await operation.run(h, sandbox);
          expect(sandbox.transport).toBe(DataPathTransport.RELAY);
          expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
          expect(h.api.callsOf("OpenSession")).toHaveLength(0);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
          expect(rtc.connections).toHaveLength(0);
          // The handle stays on the relay: no later operation calls
          // GetIceServers again.
          await operation.run(h, sandbox);
          expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
          expect(h.api.callsOf("OpenSession")).toHaveLength(0);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
          expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        });
      }
    }

    for (const code of [
      Code.Unauthenticated,
      Code.PermissionDenied,
      Code.NotFound,
      Code.InvalidArgument,
    ]) {
      test(`ends the operation when GetIceServers fails with ${Code[code]}`, async () => {
        const { h } = p2pSetup(() => {});
        h.api.unary(DataPathService, "GetIceServers", () => {
          throw new ConnectError("rejected", code);
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const error = await h.clock
          .run(sandbox.exec({ command: ["x"] }).wait())
          .catch((e) => e);
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(code);
        expect(h.api.callsOf("OpenSession")).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });
    }

    for (const transport of [undefined, DataPathTransport.PEER_TO_PEER]) {
      test(`ends the operation without the relay on a billing error (transport ${transport === undefined ? "auto" : DataPathTransport[transport]})`, async () => {
        const { h } = p2pSetup(() => {}, { transport });
        h.api.unary(DataPathService, "GetIceServers", () => {
          throw ownsandError(
            Code.ResourceExhausted,
            "suspended; see https://accounts.delino.io",
            { billingReason: BillingReason.SUSPENDED },
          );
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const error = await h.clock
          .run(sandbox.exec({ command: ["x"] }).wait())
          .catch((e) => e);
        expect(billingReasonOf(error)).toBe(BillingReason.SUSPENDED);
        expect(h.api.callsOf("OpenSession")).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });
    }

    test("an abort while GetIceServers is pending ends with the abort reason and keeps peer-to-peer", async () => {
      const { h, rtc } = p2pSetup(() => {});
      const iceSignals: AbortSignal[] = [];
      h.api.unary(DataPathService, "GetIceServers", async (_req, call) => {
        iceSignals.push(call.signal);
        await h.clock.sleep(5_000);
        if (call.signal.aborted) {
          // A transport reports the abort as Canceled, which must not move the
          // handle to the relay.
          throw new ConnectError("canceled", Code.Canceled);
        }
        return { iceServers: [{ urls: ["stun:stun.ownsand.api.test:3478"] }] };
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const pending = sandbox
        .exec({ command: ["x"], signal: controller.signal })
        .wait()
        .catch((e) => e);
      await h.clock.advance(1_000);
      expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
      expect(iceSignals).toHaveLength(1);
      expect(iceSignals[0]!.aborted).toBe(false);
      controller.abort(reason);
      const error = await h.clock.run(pending);
      expect(error).toBe(reason);
      // The caller abort must reach the in-flight RPC, not only the waiter.
      expect(iceSignals[0]!.aborted).toBe(true);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(rtc.connections).toHaveLength(0);
    });

    test("a delivered GetIceServers Canceled keeps the exact abort reason", async () => {
      const { h, rtc, ctx: baseCtx } = lateOpenSessionSetup();
      const entered = Promise.withResolvers<void>();
      const response = Promise.withResolvers<ConnectError>();
      const signals: (AbortSignal | undefined)[] = [];
      const deliveredErrors: ConnectError[] = [];
      const ctx: OperationContext = {
        ...baseCtx,
        dataPath: {
          ...baseCtx.dataPath,
          // Keep the RPC pending across abort and deliver the scripted Canceled
          // directly, as a transport that reports the abort would.
          async getIceServers(_request, options) {
            signals.push(options?.signal);
            entered.resolve();
            const error = await response.promise;
            deliveredErrors.push(error);
            throw error;
          },
        },
      };
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const scriptedError = new ConnectError(
        "scripted transport cancellation",
        Code.Canceled,
      );
      const pending = PeerSession.open(
        ctx,
        rtc.RTCPeerConnection,
        controller.signal,
      ).catch((error: unknown) => error);
      await h.clock.run(entered.promise);
      controller.abort(reason);
      expect(await h.clock.run(pending, 0)).toBe(reason);
      expect(signals[0]?.aborted).toBe(true);

      response.resolve(scriptedError);
      await h.clock.settle();
      expect(deliveredErrors).toEqual([scriptedError]);
      expect(rtc.connections).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  });

  test("a forced RELAY transport never calls OpenSession", async () => {
    const { h, rtc } = p2pSetup(() => {}, {
      transport: DataPathTransport.RELAY,
    });
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(SANDBOX);
    await h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    expect(h.api.callsOf("OpenSession")).toHaveLength(0);
    expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
    expect(rtc.connections).toHaveLength(0);
    expect(sandbox.transport).toBe(DataPathTransport.RELAY);
  });

  test("a forced PEER_TO_PEER transport needs a WebRTC implementation", async () => {
    const h = setup({ transport: DataPathTransport.PEER_TO_PEER });
    expect(() => h.client.sandbox(SANDBOX)).toThrow(OwnSandConfigError);
  });

  describe("the write attempt deadline", () => {
    // A literal, so the expectations do not follow Timing.
    const DEADLINE_MS = 330_000;
    const BACKOFF_MS = 500;

    /** An agent that keeps the connection open and acknowledges on demand. */
    function heldWrites() {
      const writes: {
        frame: DataFrame;
        peer: FakeAgentPeer;
        at: number;
      }[] = [];
      const s = p2pSetup((frame, peer) => {
        if (frame.payload.case !== "fileWriteChunk") return;
        writes.push({ frame, peer, at: s.h.clock.now() });
      });
      const acknowledge = (index: number) => {
        const { frame, peer } = writes[index]!;
        assert(frame.payload.case === "fileWriteChunk");
        const req = frame.payload.value;
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_WRITE_RESULT,
          payload: {
            case: "fileWriteResult",
            value: {
              writeId: req.writeId,
              offset: req.offset,
              length: BigInt(req.data.length),
              finished: req.finish !== undefined,
              sizeBytes: req.finish?.sizeBytes ?? 0n,
            },
          },
        });
      };
      /** Starts a write and runs until the agent has its first chunk. */
      const start = async (
        source: Parameters<Sandbox["writeFile"]>[1],
        signal?: AbortSignal,
      ) => {
        let settled = false;
        const outcome = s.h.client
          .sandbox(SANDBOX)
          .writeFile("/f", source, { signal })
          .catch((error: unknown) => error)
          .finally(() => {
            settled = true;
          });
        await s.h.clock.advance(1_000);
        expect(writes).toHaveLength(1);
        return { outcome, settled: () => settled };
      };
      const advanceTo = (time: number) =>
        s.h.clock.advance(time - s.h.clock.now());
      return { ...s, writes, acknowledge, start, advanceTo };
    }

    test("expires on an open connection and resends the identical request", async () => {
      const w = heldWrites();
      const write = await w.start("data");
      const expiry = w.writes[0]!.at + DEADLINE_MS;
      await w.advanceTo(expiry - 1);
      expect(write.settled()).toBe(false);
      expect(w.writes).toHaveLength(1);
      await w.advanceTo(expiry + BACKOFF_MS);
      expect(w.writes).toHaveLength(2);
      expect(w.writes[1]!.frame.payload).toEqual(w.writes[0]!.frame.payload);
      expect(w.rtc.channels[0]!.readyState).toBe("open");

      w.acknowledge(0);
      await w.h.clock.advance(0);
      expect(write.settled()).toBe(false);
      w.acknowledge(1);
      expect(await w.h.clock.run(write.outcome, 0)).toMatchObject({
        sizeBytes: 4n,
      });
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("keeps the offset and reads no more input when it resends a chunk", async () => {
      const w = heldWrites();
      let pulls = 0;
      function* source() {
        for (const size of [1 << 20, 1, 1 << 20]) {
          pulls++;
          yield new Uint8Array(size);
        }
      }
      const write = await w.start(source());
      await w.advanceTo(w.writes[0]!.at + DEADLINE_MS + BACKOFF_MS);
      expect(w.writes).toHaveLength(2);
      // Compare the 1 MiB chunk as bytes. A deep equality assertion walks it
      // element by element, which can outlast the test timeout on a busy host.
      const [first, resent] = w.writes.map(({ frame }) => {
        assert(frame.payload.case === "fileWriteChunk");
        const { data, ...fields } = frame.payload.value;
        return { data, fields };
      });
      expect(resent!.fields).toEqual(first!.fields);
      expect(Buffer.compare(resent!.data, first!.data)).toBe(0);
      expect(pulls).toBe(2);
      expect(write.settled()).toBe(false);

      w.acknowledge(1);
      await w.h.clock.advance(0);
      expect(pulls).toBe(3);
      expect(w.writes).toHaveLength(3);
      expect(w.writes[2]!.frame.payload.value).toMatchObject({
        offset: 1n << 20n,
      });
      w.acknowledge(2);
      await w.h.clock.advance(0);
      w.acknowledge(3);
      expect(await w.h.clock.run(write.outcome, 0)).toMatchObject({
        sizeBytes: (2n << 20n) + 1n,
      });
    });

    test("ignores an acknowledgement at the deadline before the timer runs", async () => {
      const w = heldWrites();
      // Only the time that the SDK reads jumps; the deadline timer stays.
      let skewMs = 0;
      const now = w.h.clock.now.bind(w.h.clock);
      w.h.clock.now = () => now() + skewMs;
      const write = await w.start("data");
      skewMs = w.writes[0]!.at + DEADLINE_MS - w.h.clock.now();
      w.acknowledge(0);
      await w.h.clock.advance(0);
      expect(write.settled()).toBe(false);
      await w.h.clock.advance(BACKOFF_MS);
      expect(w.writes).toHaveLength(2);
      expect(w.writes[1]!.frame.payload).toEqual(w.writes[0]!.frame.payload);
      w.acknowledge(1);
      expect(await w.h.clock.run(write.outcome, 0)).toMatchObject({
        sizeBytes: 4n,
      });
    });

    test("accepts an acknowledgement just before the deadline", async () => {
      const w = heldWrites();
      const write = await w.start("data");
      await w.advanceTo(w.writes[0]!.at + DEADLINE_MS - 1);
      w.acknowledge(0);
      expect(await w.h.clock.run(write.outcome, 0)).toMatchObject({
        sizeBytes: 4n,
      });
      expect(w.writes).toHaveLength(1);
    });

    test("ends with the deadline error when the recovery window is used up", async () => {
      const w = heldWrites();
      const write = await w.start("data");
      expect(await w.h.clock.run(write.outcome)).toBeInstanceOf(
        AttemptDeadlineError,
      );
      expect(w.writes).toHaveLength(2);
      expect(w.h.clock.now()).toBeGreaterThanOrEqual(2 * DEADLINE_MS);
      expect(w.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("ends a pending attempt with the caller's abort reason", async () => {
      const w = heldWrites();
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const write = await w.start("data", controller.signal);
      controller.abort(reason);
      expect(await w.h.clock.run(write.outcome, 0)).toBe(reason);
      expect(w.writes).toHaveLength(1);
    });
  });

  test.each(["readFile", "writeFile"] as const)(
    "rejects an oversized peer %s request without retrying or closing the session",
    async (operation) => {
      const { h, rtc } = p2pSetup(
        (frame, peer) => {
          if (frame.payload.case !== "fileReadRequest") return;
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: {
              case: "fileReadEvent",
              value: { event: { case: "end", value: { sizeBytes: 0n } } },
            },
          });
        },
        { gatherMs: 0, openDelayMs: 0 },
      );
      const sandbox = h.client.sandbox(SANDBOX);
      const start = h.clock.now();
      const request =
        operation === "readFile"
          ? sandbox
              .readFile(`/private/${"x".repeat(MAX_FRAME_SIZE)}`)
              [Symbol.asyncIterator]()
              .next()
          : sandbox.writeFile(
              `/private/${"x".repeat(MAX_FRAME_SIZE - MAX_FILE_CHUNK_SIZE)}`,
              new Uint8Array(MAX_FILE_CHUNK_SIZE),
            );
      await expect(h.clock.run<unknown>(request)).rejects.toMatchObject({
        name: "ConnectError",
        code: Code.InvalidArgument,
        rawMessage: expect.not.stringContaining("/private/"),
      });
      expect(h.clock.now()).toBe(start);
      expect(rtc.channels).toHaveLength(1);
      expect(rtc.channels[0]?.sendAttempts).toBe(0);
      expect(rtc.frames).toHaveLength(0);

      expect(await h.clock.run(sandbox.readFileBytes("/a"))).toHaveLength(0);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(rtc.connections).toHaveLength(1);
      expect(rtc.closedConnections).toBe(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.api.callsOf("ReadFile")).toHaveLength(0);
      expect(h.api.callsOf("WriteFile")).toHaveLength(0);
    },
  );

  test("reads and writes files over the data channel", async () => {
    const { h } = p2pSetup((frame, peer) => {
      if (frame.payload.case === "fileReadRequest") {
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_READ_EVENT,
          payload: {
            case: "fileReadEvent",
            value: {
              event: {
                case: "chunk",
                value: { offset: 0n, data: new TextEncoder().encode("hi") },
              },
            },
          },
        });
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_READ_EVENT,
          payload: {
            case: "fileReadEvent",
            value: { event: { case: "end", value: { sizeBytes: 2n } } },
          },
        });
      }
      if (frame.payload.case === "fileWriteChunk") {
        const req = frame.payload.value;
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_WRITE_RESULT,
          payload: {
            case: "fileWriteResult",
            value: {
              writeId: req.writeId,
              offset: req.offset,
              length: BigInt(req.data.length),
              finished: req.finish !== undefined,
              sizeBytes: req.finish?.sizeBytes ?? 0n,
            },
          },
        });
      }
    });
    const sandbox = h.client.sandbox(SANDBOX);
    expect(text(await h.clock.run(sandbox.readFileBytes("/a")))).toBe("hi");
    const written = await h.clock.run(
      sandbox.writeFile("/b", new Uint8Array(MAX_FILE_CHUNK_SIZE)),
    );
    expect(written.sizeBytes).toBe(BigInt(MAX_FILE_CHUNK_SIZE));
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  describe("read_id allocation while peer setup is slow", () => {
    // The agent admits an operation ID only while its UUID v7 timestamp is
    // less than 15 minutes old, so a read_id that is minted before a slow
    // peer setup ends is rejected as expired when the first request arrives.
    const SETUP_MS = Timing.operationIdLifetimeMs + 60_000;

    function readIdAge(h: Harness, readId: string): number {
      return h.clock.wallNow() - uuidV7TimestampMs(readId);
    }

    function peerReadRequests(rtc: FakeWebRtc): ReadFileRequest[] {
      return rtc.frames.flatMap(({ payload }) =>
        payload.case === "fileReadRequest" ? [payload.value] : [],
      );
    }

    /** A peer agent that serves "ab" in one chunk and then ends the read. */
    function readingAgent(frame: DataFrame, peer: FakeAgentPeer) {
      if (frame.payload.case !== "fileReadRequest") return;
      for (const event of [
        { case: "chunk", value: { offset: 0n, data: Uint8Array.of(97, 98) } },
        { case: "end", value: { sizeBytes: 2n } },
      ] as const) {
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_READ_EVENT,
          payload: { case: "fileReadEvent", value: { event } },
        });
      }
    }

    /** A relay fallback after GetIceServers ran for `SETUP_MS` and failed. */
    function relayAfterSlowSetup() {
      const { h, rtc } = p2pSetup(() => {});
      const entered = Promise.withResolvers<void>();
      h.api.unary(DataPathService, "GetIceServers", async (_req, call) => {
        entered.resolve();
        await h.clock.sleep(SETUP_MS, call.signal);
        throw new ConnectError("ice servers unavailable", Code.Unavailable);
      });
      return { h, rtc, entered };
    }

    test("a peer read that waits 16 minutes for setup is sent with a fresh read_id", async () => {
      const { h, rtc } = p2pSetup(readingAgent, { openSessionMs: SETUP_MS });
      const sandbox = h.client.sandbox(SANDBOX);
      expect(text(await h.clock.run(sandbox.readFileBytes("/a")))).toBe("ab");
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.clock.now()).toBeGreaterThanOrEqual(SETUP_MS);
      const reads = peerReadRequests(rtc);
      expect(reads).toHaveLength(1);
      expect(readIdAge(h, reads[0]!.readId)).toBeLessThan(1000);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("a relay read that waits 16 minutes for peer setup is admitted with a fresh read_id and digest", async () => {
      const { h, entered } = relayAfterSlowSetup();
      h.api.stream(RelayService, "ReadFile", function* (req) {
        if (readIdAge(h, req.readId) >= Timing.operationIdLifetimeMs) {
          throw ownsandError(Code.NotFound, "read expired");
        }
        yield file.accepted();
        yield file.chunk(0, "ab");
        yield file.end(2);
      });
      const sandbox = h.client.sandbox(SANDBOX);
      expect(text(await h.clock.run(sandbox.readFileBytes("/a")))).toBe("ab");
      await entered.promise;
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      expect(h.clock.now()).toBeGreaterThanOrEqual(SETUP_MS);
      const reads = h.api
        .callsOf("ReadFile")
        .map(({ request }) => request as ReadFileRequest);
      expect(reads).toHaveLength(1);
      const [auth] = h.api
        .callsOf("AuthorizeRelay")
        .map(({ request }) => request as any);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(auth.operationId).toBe(reads[0]!.readId);
      expect(Buffer.from(auth.requestDigest)).toEqual(
        Buffer.from(requestDigest(readFileBinding(reads[0]!))),
      );
    });

    test("a rotated read keeps the read_id of its first request and the next offset", async () => {
      const { h } = relayAfterSlowSetup();
      h.api.stream(RelayService, "ReadFile", function* (_req, call) {
        yield file.accepted();
        if (call.index === 0) {
          yield file.chunk(0, "ab");
          return;
        }
        yield file.chunk(2, "cd");
        yield file.end(4);
      });
      const sandbox = h.client.sandbox(SANDBOX);
      expect(text(await h.clock.run(sandbox.readFileBytes("/a")))).toBe("abcd");
      const reads = h.api
        .callsOf("ReadFile")
        .map(({ request }) => request as ReadFileRequest);
      expect(reads).toHaveLength(2);
      expect(readIdAge(h, reads[0]!.readId)).toBeLessThan(1000);
      expect(reads[1]!.readId).toBe(reads[0]!.readId);
      expect(reads[1]!.offset).toBe(2n);
      expect(Buffer.from(reads[1]!.bindingSalt)).toEqual(
        Buffer.from(reads[0]!.bindingSalt),
      );
    });

    test("an expired continuation is still a visible error after a slow setup", async () => {
      const { h } = relayAfterSlowSetup();
      h.api.stream(RelayService, "ReadFile", async function* (req, call) {
        yield file.accepted();
        if (call.index === 0) {
          yield file.chunk(0, "ab");
          // Keepalives hold the stream open past the admission window, so
          // the continuation arrives with a read_id that is 15 minutes old.
          for (let elapsed = 0; elapsed < Timing.operationIdLifetimeMs;) {
            await h.clock.sleep(60_000);
            elapsed += 60_000;
            yield file.keepalive();
          }
          return;
        }
        if (readIdAge(h, req.readId) >= Timing.operationIdLifetimeMs) {
          throw ownsandError(Code.NotFound, "read expired");
        }
        yield file.chunk(2, "cd");
        yield file.end(4);
      });
      const error = await h.clock
        .run(h.client.sandbox(SANDBOX).readFileBytes("/a"))
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(DataPathError);
      expect((error as DataPathError).code).toBe(Code.NotFound);
      expect((error as DataPathError).message).toBe("the file read expired");
      const reads = h.api
        .callsOf("ReadFile")
        .map(({ request }) => request as ReadFileRequest);
      expect(reads).toHaveLength(2);
      expect(reads[1]!.readId).toBe(reads[0]!.readId);
    });

    test("a missing file after a slow setup keeps the guest message", async () => {
      const { h } = relayAfterSlowSetup();
      h.api.stream(RelayService, "ReadFile", function* () {
        throw new ConnectError("read: file does not exist", Code.NotFound);
      });
      const error = await h.clock
        .run(h.client.sandbox(SANDBOX).readFileBytes("/missing"))
        .catch((e: unknown) => e);
      expect(error).toBeInstanceOf(DataPathError);
      expect((error as DataPathError).code).toBe(Code.NotFound);
      expect((error as DataPathError).message).toBe(
        "read: file does not exist",
      );
    });

    test("cancelling while setup is pending rejects with the reason and sends no request", async () => {
      const { h, entered } = relayAfterSlowSetup();
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const pending = h.client
        .sandbox(SANDBOX)
        .readFileBytes("/a", { signal: controller.signal });
      const outcome = h.clock.run(pending).catch((e: unknown) => e);
      await entered.promise;
      controller.abort(reason);
      expect(await outcome).toBe(reason);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.api.callsOf("ReadFile")).toHaveLength(0);
    });
  });

  test.each([
    ["an Error", new Error("consumer stopped")],
    [
      "an Unavailable error",
      new ConnectError("consumer stopped", Code.Unavailable),
    ],
  ])(
    "closes the peer stream when the caller throws %s",
    async (_label, error) => {
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.payload.case !== "fileReadRequest") return;
        const { offset } = frame.payload.value;
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_READ_EVENT,
          payload: {
            case: "fileReadEvent",
            value: {
              event: {
                case: "chunk",
                value: { offset, data: Uint8Array.of(offset === 0n ? 65 : 66) },
              },
            },
          },
        });
      });
      const { signal } = new AbortController();
      const iterator = h.client
        .sandbox(SANDBOX)
        .readFile("/f", { signal })
        [Symbol.asyncIterator]();
      const combine = rs.spyOn(AbortSignal, "any");
      let attemptSignal: AbortSignal;
      try {
        expect(await h.clock.run(iterator.next())).toEqual({
          done: false,
          value: Uint8Array.of(65),
        });
        const call = combine.mock.calls.findIndex(([signals]) =>
          signals.includes(signal),
        );
        const result = combine.mock.results[call];
        assert(result?.type === "return");
        attemptSignal = result.value;
      } finally {
        combine.mockRestore();
      }
      expect(getEventListeners(attemptSignal, "abort")).toHaveLength(1);
      const beforeThrow = h.clock.now();
      await expect(h.clock.run(iterator.throw(error))).rejects.toBe(error);
      expect(await iterator.next()).toEqual({ done: true, value: undefined });
      expect(getEventListeners(attemptSignal, "abort")).toHaveLength(0);
      expect(getEventListeners(signal, "abort")).toHaveLength(0);
      expect(
        rtc.frames.filter((frame) => frame.payload.case === "fileReadRequest"),
      ).toHaveLength(1);
      expect(h.api.callsOf("ReadFile")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.clock.now()).toBe(beforeThrow);
    },
  );

  test("checks the final size on the data channel without retrying or falling back", async () => {
    const writes: bigint[] = [];
    const { h } = p2pSetup((frame, peer) => {
      if (frame.payload.case !== "fileWriteChunk") return;
      const req = frame.payload.value;
      writes.push(req.offset);
      peer.send({
        streamId: frame.streamId,
        sandboxId: SANDBOX,
        kind: DataFrameKind.FILE_WRITE_RESULT,
        payload: {
          case: "fileWriteResult",
          value: {
            writeId: req.writeId,
            offset: req.offset,
            length: BigInt(req.data.length),
            finished: req.finish !== undefined,
            sizeBytes: req.path === "/bad" ? 6n : (req.finish?.sizeBytes ?? 0n),
          },
        },
      });
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const failure = await h.clock
      .run(sandbox.writeFile("/bad", "hello"))
      .catch((error: unknown) => error);
    expect(failure).toBeInstanceOf(DataPathError);
    expect(failure).toMatchObject({ code: Code.Internal });
    expect(writes).toEqual([0n]);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);

    const empty = await h.clock.run(
      sandbox.writeFile("/empty", new Uint8Array(0)),
    );
    expect(empty.sizeBytes).toBe(0n);
    const data = new Uint8Array((1 << 20) + 1);
    const multiple = await h.clock.run(sandbox.writeFile("/multiple", data));
    expect(multiple.sizeBytes).toBe(BigInt(data.length));
    expect(writes).toEqual([0n, 0n, 0n, 1048576n]);
  });

  test("an error frame ends the operation with its Connect code", async () => {
    const { h } = p2pSetup((frame, peer) => {
      peer.send({
        streamId: frame.streamId,
        sandboxId: SANDBOX,
        kind: DataFrameKind.ERROR,
        payload: {
          case: "error",
          value: { code: 9, message: "sandbox is not running" },
        },
      });
    });
    const error = await h.clock
      .run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      )
      .catch((e) => e);
    expect(error.code).toBe(Code.FailedPrecondition);
  });

  for (const [name, message, expected] of [
    [
      "a missing file keeps the guest message",
      "read: file does not exist",
      "read: file does not exist",
    ],
    ["an expired read_id", "read expired", "the file read expired"],
  ] as const) {
    test(`a file read error frame with not_found: ${name}`, async () => {
      const { h } = p2pSetup((frame, peer) => {
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.ERROR,
          payload: {
            case: "error",
            value: { code: ErrorCode.NOT_FOUND, message },
          },
        });
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const error = await h.clock
        .run(sandbox.readFileBytes("/missing"))
        .catch((e) => e);
      expect(error).toBeInstanceOf(DataPathError);
      expect(error.code).toBe(Code.NotFound);
      expect(error.message).toBe(expected);
      expect(error.cause).toBeInstanceOf(ConnectError);
      expect(error.cause.rawMessage).toBe(message);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  }

  test("rejects a mismatched write ID on the data channel without retrying or falling back", async () => {
    const writes: bigint[] = [];
    const { h } = p2pSetup((frame, peer) => {
      if (frame.payload.case !== "fileWriteChunk") return;
      const req = frame.payload.value;
      writes.push(req.offset);
      peer.send({
        streamId: frame.streamId,
        sandboxId: SANDBOX,
        kind: DataFrameKind.FILE_WRITE_RESULT,
        payload: {
          case: "fileWriteResult",
          value: {
            writeId: "",
            offset: req.offset,
            length: BigInt(req.data.length),
            finished: req.finish !== undefined,
            sizeBytes: req.finish?.sizeBytes ?? 0n,
          },
        },
      });
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const failure = await h.clock
      .run(sandbox.writeFile("/bad-id", "hello"))
      .catch((error: unknown) => error);
    expect(failure).toBeInstanceOf(DataPathError);
    expect(failure).toMatchObject({ code: Code.Internal });
    expect(writes).toEqual([0n]);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  test("rejects a finished acknowledgement for a non-final peer write chunk", async () => {
    const { h, rtc } = p2pSetup((frame, peer) => {
      if (frame.payload.case !== "fileWriteChunk") return;
      const req = frame.payload.value;
      peer.send({
        streamId: frame.streamId,
        sandboxId: SANDBOX,
        kind: DataFrameKind.FILE_WRITE_RESULT,
        payload: {
          case: "fileWriteResult",
          value: {
            writeId: req.writeId,
            offset: req.offset,
            length: BigInt(req.data.length),
            finished: true,
            sizeBytes: req.finish?.sizeBytes ?? 0n,
          },
        },
      });
    });
    const data = new Uint8Array(MAX_FILE_CHUNK_SIZE + 1);
    const error = await h.clock
      .run(h.client.sandbox(SANDBOX).writeFile("/out", data))
      .catch((failure: unknown) => failure);

    expect(error).toBeInstanceOf(DataPathError);
    expect(error).toMatchObject({ code: Code.Internal });
    expect(
      rtc.frames.filter((frame) => frame.payload.case === "fileWriteChunk"),
    ).toHaveLength(1);
    expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
  });

  describe("invalid frames", () => {
    const UNKNOWN_KIND = 99 as DataFrameKind;

    /** A valid EXEC_EVENT payload under a kind of its own choosing. */
    function execFrame(streamId: bigint, kind: DataFrameKind) {
      return {
        streamId,
        sandboxId: SANDBOX,
        kind,
        payload: {
          case: "execEvent" as const,
          value: { event: ev.stdout(1, "x") },
        },
      };
    }

    async function collect(handle: AsyncIterable<{ type: ExecEventType }>) {
      const types: ExecEventType[] = [];
      try {
        for await (const e of handle) types.push(e.type);
      } catch (error) {
        return { types, error };
      }
      return { types, error: undefined };
    }

    test("an unknown kind on an open stream ends only that operation after the earlier frames", async () => {
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.kind === DataFrameKind.EXEC_REQUEST) {
          execEvent(peer, frame.streamId, ev.started());
          execEvent(peer, frame.streamId, ev.stdout(0, "a"));
          peer.send(execFrame(frame.streamId, UNKNOWN_KIND));
          // A later frame of the failed stream is ignored.
          execEvent(peer, frame.streamId, ev.exited(0));
        }
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const { types, error } = await h.clock.run(
        collect(sandbox.exec({ command: ["x"] })),
      );
      expect(types).toEqual([ExecEventType.Started, ExecEventType.Stdout]);
      expect(error).toBeInstanceOf(InvalidFrameError);
      expect(error).toBeInstanceOf(DataPathError);
      expect((error as InvalidFrameError).code).toBe(Code.Internal);
      expect((error as InvalidFrameError).message).toContain(
        "unknown frame kind 99",
      );
      // Terminal: no retry, no new request, no relay and no new session.
      expect(rtc.frames).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test("an unspecified kind or a kind that does not match its payload ends its stream", async () => {
      const kinds = [
        DataFrameKind.UNSPECIFIED,
        DataFrameKind.ERROR,
        DataFrameKind.FILE_READ_EVENT,
      ];
      for (const kind of kinds) {
        const { h, rtc } = p2pSetup((frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            peer.send(execFrame(frame.streamId, kind));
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
        expect(error).toBeInstanceOf(InvalidFrameError);
        expect(rtc.frames).toHaveLength(1);
      }
    });

    test("a frame that breaks the stream_id rules ends its stream", async () => {
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.kind === DataFrameKind.EXEC_REQUEST) {
          // A connection-level kind on a stream that is open.
          peer.send({
            streamId: frame.streamId,
            kind: DataFrameKind.RELAY_KEEPALIVE,
            payload: { case: "relayKeepalive", value: {} },
          });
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
      expect(error).toBeInstanceOf(InvalidFrameError);
      expect(error.message).toContain("RELAY_KEEPALIVE");
      expect(rtc.frames).toHaveLength(1);
    });

    test("a file read ends with the error after the chunks that arrived before it", async () => {
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.payload.case === "fileReadRequest") {
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: {
              case: "fileReadEvent",
              value: {
                event: {
                  case: "chunk",
                  value: { offset: 0n, data: new TextEncoder().encode("hi") },
                },
              },
            },
          });
          // An error payload under the kind of an exec event.
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.EXEC_EVENT,
            payload: { case: "error", value: { code: 9, message: "boom" } },
          });
        }
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const chunks: string[] = [];
      let error: unknown;
      await h.clock.run(
        (async () => {
          try {
            for await (const c of sandbox.readFile("/a")) {
              chunks.push(text(c));
            }
          } catch (e) {
            error = e;
          }
        })(),
      );
      expect(chunks).toEqual(["hi"]);
      expect(error).toBeInstanceOf(InvalidFrameError);
      // The payload error was not delivered as the agent's Connect error.
      expect((error as InvalidFrameError).code).toBe(Code.Internal);
      expect(rtc.frames).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("a file write ends at once without a retry", async () => {
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.payload.case === "fileWriteChunk") {
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: UNKNOWN_KIND,
            payload: {
              case: "fileWriteResult",
              value: { writeId: "", offset: 0n, length: 0n },
            },
          });
        }
      });
      const error = await h.clock
        .run(h.client.sandbox(SANDBOX).writeFile("/b", "hello"))
        .catch((e) => e);
      expect(error).toBeInstanceOf(InvalidFrameError);
      expect(rtc.frames).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("other streams and the session stay usable", async () => {
      let goodStream: bigint | undefined;
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.payload.case !== "execRequest") return;
        const command = frame.payload.value.command[0];
        if (command === "good") {
          goodStream = frame.streamId;
          execEvent(peer, frame.streamId, ev.started());
          execEvent(peer, frame.streamId, ev.stdout(0, "ok"));
        } else if (command === "bad") {
          // The invalid frame arrives while the good stream is still open.
          peer.send(execFrame(frame.streamId, UNKNOWN_KIND));
          execEvent(peer, goodStream!, ev.exited(0));
        } else {
          execEvent(peer, frame.streamId, ev.started());
          execEvent(peer, frame.streamId, ev.exited(0));
        }
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const good = sandbox.run({ command: ["good"] });
      await Promise.resolve();
      const bad = sandbox.run({ command: ["bad"] }).catch((e) => e);
      const [run, error] = await h.clock.run(Promise.all([good, bad]));
      expect(text(run.stdout)).toBe("ok");
      expect(run.result.kind).toBe(ExecResultKind.Exited);
      expect(error).toBeInstanceOf(InvalidFrameError);
      const again = await h.clock.run(sandbox.run({ command: ["next"] }));
      expect(again.result.kind).toBe(ExecResultKind.Exited);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
    });

    test("an invalid frame on stream 0 or on a stream that is not open is ignored", async () => {
      const records: LogRecord[] = [];
      let agentPeer: FakeAgentPeer | undefined;
      let firstStream: bigint | undefined;
      const { h, rtc } = p2pSetup(
        (frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            if (firstStream === undefined) {
              agentPeer = peer;
              firstStream = frame.streamId;
            }
            peer.send(execFrame(0n, UNKNOWN_KIND));
            peer.send(execFrame(0n, DataFrameKind.ERROR));
            peer.send(execFrame(77n, UNKNOWN_KIND));
            execEvent(peer, frame.streamId, ev.started());
            execEvent(peer, frame.streamId, ev.exited(0));
          }
        },
        { logger: (record) => records.push(record) },
      );
      const invalidFrames = () =>
        records.filter((r) => r.event === LogEvent.InvalidFrame);
      const sandbox = h.client.sandbox(SANDBOX);
      const first = await h.clock.run(sandbox.run({ command: ["a"] }));
      expect(first.result.kind).toBe(ExecResultKind.Exited);
      // The first run has finished, so its stream is closed. Send the invalid
      // frame only now, instead of racing the stream's end with microtasks.
      expect(agentPeer).toBeDefined();
      expect(firstStream).toBeDefined();
      expect(invalidFrames()).toHaveLength(0);
      agentPeer!.send(execFrame(firstStream!, UNKNOWN_KIND));
      // Let the fake channel deliver the frame, which takes a microtask.
      for (let i = 0; i < 5; i++) await Promise.resolve();
      // Independent check that the frame hit a closed stream: an open stream
      // would have logged an invalid frame and failed with InvalidFrameError.
      expect(invalidFrames()).toHaveLength(0);
      expect(first.result.kind).toBe(ExecResultKind.Exited);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
      // Control: the same session still serves another run.
      const second = await h.clock.run(sandbox.run({ command: ["b"] }));
      expect(second.result.kind).toBe(ExecResultKind.Exited);
      expect(invalidFrames()).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
      expect(rtc.frames).toHaveLength(2);
    });

    test("a session-end frame on stream 0 does not end the session", async () => {
      let requests = 0;
      const { h, rtc } = p2pSetup((frame, peer) => {
        if (frame.kind === DataFrameKind.EXEC_REQUEST) {
          requests++;
          execEvent(peer, frame.streamId, ev.started());
          // SESSION_END on stream 0 fails ValidateFrame, so it is handled like
          // any other invalid frame: it is ignored and the session stays open.
          peer.send({
            streamId: 0n,
            kind: DataFrameKind.SESSION_END,
            payload: {
              case: "sessionEnd",
              value: { reason: SessionEndReason.EXPIRED },
            },
          });
          execEvent(peer, frame.streamId, ev.exited(0));
        }
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const first = await h.clock.run(sandbox.run({ command: ["x"] }));
      expect(first.result.kind).toBe(ExecResultKind.Exited);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      // A following run reuses the session.
      const second = await h.clock.run(sandbox.run({ command: ["y"] }));
      expect(second.result.kind).toBe(ExecResultKind.Exited);
      expect(requests).toBe(2);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
    });

    test("a session-end frame without its payload fails only its open stream", async () => {
      const records: LogRecord[] = [];
      let goodStream: bigint | undefined;
      const { h, rtc } = p2pSetup(
        (frame, peer) => {
          if (frame.payload.case !== "execRequest") return;
          const command = frame.payload.value.command[0];
          if (command === "good") {
            goodStream = frame.streamId;
            execEvent(peer, frame.streamId, ev.started());
            execEvent(peer, frame.streamId, ev.stdout(0, "ok"));
          } else {
            // A session-end frame with no payload or with a payload of another
            // kind, on an open non-zero stream, while the good stream is open.
            peer.send({
              streamId: frame.streamId,
              kind: DataFrameKind.SESSION_END,
              payload: { case: undefined },
            });
            execEvent(peer, goodStream!, ev.exited(0));
          }
        },
        { logger: (record) => records.push(record) },
      );
      const sandbox = h.client.sandbox(SANDBOX);
      const good = sandbox.run({ command: ["good"] });
      await Promise.resolve();
      const bad = sandbox.run({ command: ["bad"] }).catch((e) => e);
      const [run, error] = await h.clock.run(Promise.all([good, bad]));
      expect(error).toBeInstanceOf(InvalidFrameError);
      expect(error).toBeInstanceOf(DataPathError);
      expect(text(run.stdout)).toBe("ok");
      expect(run.result.kind).toBe(ExecResultKind.Exited);
      expect(
        records.filter((r) => r.event === LogEvent.InvalidFrame),
      ).toHaveLength(1);
      expect(records.some((r) => r.event === LogEvent.SessionEnded)).toBe(
        false,
      );
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
    });

    test("a session-end frame with another payload fails only its open stream", async () => {
      const { h } = p2pSetup((frame, peer) => {
        if (frame.kind === DataFrameKind.EXEC_REQUEST) {
          peer.send(execFrame(frame.streamId, DataFrameKind.SESSION_END));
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
      expect(error).toBeInstanceOf(InvalidFrameError);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test("an invalid session-end frame on a stream that is not open is ignored", async () => {
      const records: LogRecord[] = [];
      const { h, rtc } = p2pSetup(
        (frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            peer.send(execFrame(77n, DataFrameKind.SESSION_END));
            execEvent(peer, frame.streamId, ev.started());
            execEvent(peer, frame.streamId, ev.exited(0));
          }
        },
        { logger: (record) => records.push(record) },
      );
      const sandbox = h.client.sandbox(SANDBOX);
      const first = await h.clock.run(sandbox.run({ command: ["a"] }));
      expect(first.result.kind).toBe(ExecResultKind.Exited);
      const second = await h.clock.run(sandbox.run({ command: ["b"] }));
      expect(second.result.kind).toBe(ExecResultKind.Exited);
      expect(
        records.filter((r) => r.event === LogEvent.InvalidFrame),
      ).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.connections).toHaveLength(1);
    });

    test("a valid session-end frame on a non-zero stream still ends the session", async () => {
      const records: LogRecord[] = [];
      let requests = 0;
      const { h } = p2pSetup(
        (frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            requests++;
            execEvent(peer, frame.streamId, ev.started());
            peer.send({
              streamId: frame.streamId,
              kind: DataFrameKind.SESSION_END,
              payload: {
                case: "sessionEnd",
                value: { reason: SessionEndReason.EXPIRED },
              },
            });
          }
          if (frame.kind === DataFrameKind.EXEC_ATTACH_REQUEST) {
            execEvent(peer, frame.streamId, ev.started());
            execEvent(peer, frame.streamId, ev.exited(0));
          }
        },
        { logger: (record) => records.push(record) },
      );
      const run = await h.clock.run(
        h.client.sandbox(SANDBOX).run({ command: ["x"] }),
      );
      expect(run.result.kind).toBe(ExecResultKind.Exited);
      expect(requests).toBe(1);
      expect(h.api.callsOf("OpenSession")).toHaveLength(2);
      const ended = records.filter((r) => r.event === LogEvent.SessionEnded);
      expect(ended).toHaveLength(1);
      expect(ended[0]!.reason).toBe("EXPIRED");
    });

    test("logs the invalid frame without frame content", async () => {
      const records: LogRecord[] = [];
      let streamId: bigint | undefined;
      const { h } = p2pSetup(
        (frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            streamId = frame.streamId;
            peer.send(execFrame(frame.streamId, UNKNOWN_KIND));
          }
        },
        { logger: (record) => records.push(record) },
      );
      await h.clock
        .run(
          h.client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch(() => {});
      const logged = records.filter((r) => r.event === LogEvent.InvalidFrame);
      expect(logged).toStrictEqual([
        {
          event: LogEvent.InvalidFrame,
          sandboxId: SANDBOX,
          reason: `unknown frame kind 99 on stream ${streamId}`,
        },
      ]);
    });
  });

  describe("idle peer sessions", () => {
    const readEmptyFile: FakeAgent = (frame, peer) => {
      if (frame.kind !== DataFrameKind.FILE_READ_REQUEST) return;
      peer.send({
        streamId: frame.streamId,
        sandboxId: SANDBOX,
        kind: DataFrameKind.FILE_READ_EVENT,
        payload: {
          case: "fileReadEvent",
          value: { event: { case: "end", value: { sizeBytes: 0n } } },
        },
      });
    };

    test.each([
      ["close", (peer: FakeAgentPeer) => peer.fail()],
      ["error", (peer: FakeAgentPeer) => peer.failWithError()],
    ] as const)(
      "an idle channel %s switches concurrent and later reads to relay",
      async (event, fail) => {
        const records: LogRecord[] = [];
        const { h, rtc } = p2pSetup(readEmptyFile, {
          logger: (record) => records.push(record),
        });
        h.api.stream(RelayService, "ReadFile", function* () {
          yield file.accepted();
          yield file.chunk(0, "relay");
          yield file.end(5);
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const read = () => sandbox.readFileBytes("/file");
        expect(await h.clock.run(read())).toHaveLength(0);

        // The error case checks that the SDK error listener alone ends the
        // session, so the fixture's own close event is suppressed.
        if (event === "error") rtc.channels[0]!.suppressCloseEvent = true;
        fail(rtc.peers[0]!);
        await h.clock.settle();
        expect(rtc.closedConnections).toBe(1);

        const concurrent = await h.clock.run(Promise.all([read(), read()]));
        const later = await h.clock.run(read());
        expect([...concurrent, later].map(text)).toEqual([
          "relay",
          "relay",
          "relay",
        ]);
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(3);
        expect(h.api.callsOf("ReadFile")).toHaveLength(3);
        expect(
          records.filter((r) => r.event === LogEvent.TransportSelected),
        ).toHaveLength(2);
      },
    );

    test("a failed ICE connection with an open channel switches later reads to relay", async () => {
      const { h, rtc } = p2pSetup(readEmptyFile);
      h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(0, "relay");
        yield file.end(5);
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const read = () => sandbox.readFileBytes("/file");
      expect(await h.clock.run(read())).toHaveLength(0);
      expect(rtc.channels[0]!.readyState).toBe("open");

      rtc.emitIceState("failed");
      await h.clock.settle();
      expect(rtc.closedConnections).toBe(1);

      expect(text(await h.clock.run(read()))).toBe("relay");
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test("an ICE connection that failed during setup uses the relay and installs no peer session", async () => {
      const { h, rtc } = p2pSetup(readEmptyFile, {
        hold: ["setRemoteDescription"],
        // The channel opens as soon as the held answer is applied.
        openDelayMs: 0,
      });
      h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(0, "relay");
        yield file.end(5);
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const read = () => sandbox.readFileBytes("/file");
      const first = read();
      await h.clock.advance(1_000);
      expect(rtc.held("setRemoteDescription")).toBe(1);

      // The ICE failure is reported while the answer is pending, before any
      // session exists to listen for it.
      rtc.emitIceState("failed");
      rtc.release("setRemoteDescription");

      expect(text(await h.clock.run(first))).toBe("relay");
      expect(rtc.channels[0]!.readyState).toBe("closed");
      expect(rtc.closedConnections).toBe(1);
      expect(rtc.frames).toHaveLength(0);
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);

      expect(text(await h.clock.run(read()))).toBe("relay");
      expect(rtc.connections).toHaveLength(1);
      expect(rtc.frames).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
      expect(h.api.callsOf("ReadFile")).toHaveLength(2);
    });

    test("a disconnected ICE connection keeps the peer session", async () => {
      const { h, rtc } = p2pSetup(readEmptyFile);
      const sandbox = h.client.sandbox(SANDBOX);
      const read = () => sandbox.readFileBytes("/file");
      expect(await h.clock.run(read())).toHaveLength(0);

      rtc.emitIceState("disconnected");
      rtc.emitIceState("connected");
      await h.clock.settle();
      expect(rtc.closedConnections).toBe(0);

      expect(await h.clock.run(read())).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test.each([
      { scenario: "a healthy session", sessions: 1 },
      {
        scenario: "a routine session end",
        sessions: 2,
        end: (peer: FakeAgentPeer) => peer.endSession(SessionEndReason.EXPIRED),
      },
      {
        scenario: "a stream-free idle notice",
        sessions: 2,
        end: (peer: FakeAgentPeer) => peer.endSession(SessionEndReason.IDLE),
      },
      {
        scenario: "a channel close on a forced peer handle",
        sessions: 2,
        transport: DataPathTransport.PEER_TO_PEER,
        end: (peer: FakeAgentPeer) => peer.fail(),
      },
    ])(
      "keeps peer routing after $scenario",
      async ({ sessions, transport, end }) => {
        const { h, rtc } = p2pSetup(readEmptyFile, { transport });
        const sandbox = h.client.sandbox(SANDBOX);
        const read = () => sandbox.readFileBytes("/file");
        expect(await h.clock.run(read())).toHaveLength(0);

        end?.(rtc.peers[0]!);
        await h.clock.settle();
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);

        expect(await h.clock.run(read())).toHaveLength(0);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(sessions);
        expect(h.api.callsOf("OpenSession")).toHaveLength(sessions);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      },
    );
  });

  describe("slow consumers", () => {
    /**
     * Deterministic file content whose every byte depends on its position, so
     * that a gap, a duplicate or a swapped chunk of equal size shows. A short
     * period (a linear pattern repeats every 64 KiB) would make equal-size
     * chunks identical. The position goes through an integer hash instead, and
     * a self-check proves that all `chunk`-sized blocks differ pairwise.
     */
    function source(size: number, chunk: number): Uint8Array {
      const bytes = new Uint8Array(size);
      for (let i = 0; i < size; i++) {
        let h = Math.imul(i ^ (i >>> 15), 0x2c1b3c6d);
        h = Math.imul(h ^ (h >>> 12), 0x297a2d39);
        bytes[i] = (h ^ (h >>> 15)) & 255;
      }
      const seen = new Map<string, number>();
      for (let at = 0; at < size; at += chunk) {
        const key = Buffer.from(bytes.subarray(at, at + chunk)).toString(
          "base64",
        );
        const previous = seen.get(key);
        if (previous !== undefined) {
          throw new Error(
            `fixture blocks at ${previous} and ${at} are identical (chunk ${chunk})`,
          );
        }
        seen.set(key, at);
      }
      return bytes;
    }

    /**
     * An agent that streams `file` from the requested offset in chunks. With
     * `paced`, it sends one frame per event loop turn, as a network does, so
     * that a consumer that keeps up can take each frame before the next.
     */
    function readAgent(
      file: Uint8Array,
      chunkSize: number,
      onExec?: (frame: DataFrame, peer: FakeAgentPeer) => void,
      paced = false,
    ): FakeAgent {
      return (frame, peer) => {
        if (frame.payload.case === "execRequest") {
          onExec?.(frame, peer);
          return;
        }
        if (frame.payload.case !== "fileReadRequest") return;
        const start = Number(frame.payload.value.offset);
        const sends: (() => void)[] = [];
        for (let at = start; at < file.length; at += chunkSize) {
          sends.push(() =>
            peer.send({
              streamId: frame.streamId,
              sandboxId: SANDBOX,
              kind: DataFrameKind.FILE_READ_EVENT,
              payload: {
                case: "fileReadEvent",
                value: {
                  event: {
                    case: "chunk",
                    value: {
                      offset: BigInt(at),
                      data: file.subarray(
                        at,
                        Math.min(at + chunkSize, file.length),
                      ),
                    },
                  },
                },
              },
            }),
          );
        }
        sends.push(() =>
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: {
              case: "fileReadEvent",
              value: {
                event: {
                  case: "end",
                  value: { sizeBytes: BigInt(file.length) },
                },
              },
            },
          }),
        );
        const step = (i: number) => {
          sends[i]!();
          if (i + 1 < sends.length) setImmediate(() => step(i + 1));
        };
        if (paced) step(0);
        else for (const send of sends) send();
      };
    }

    function readOffsets(rtc: FakeWebRtc): bigint[] {
      return rtc.frames.flatMap((f) =>
        f.payload.case === "fileReadRequest" ? [f.payload.value.offset] : [],
      );
    }

    function concat(parts: Uint8Array[]): Uint8Array {
      const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
      let at = 0;
      for (const part of parts) {
        out.set(part, at);
        at += part.length;
      }
      return out;
    }

    /** A promise that a test resolves by hand. */
    function gate() {
      const { promise, resolve: open } = Promise.withResolvers<void>();
      return { promise, open };
    }

    /**
     * Reads `/big`; the consumer waits for `until` after its first chunk, as
     * a slow consumer does.
     */
    function slowRead(
      sandbox: ReturnType<FakeWebRtcHarness["h"]["client"]["sandbox"]>,
      until: Promise<void>,
    ) {
      const chunks: Uint8Array[] = [];
      const done = (async () => {
        for await (const chunk of sandbox.readFile("/big")) {
          chunks.push(chunk);
          if (chunks.length === 1) await until;
        }
        return concat(chunks);
      })();
      return { chunks, done };
    }

    type FakeWebRtcHarness = ReturnType<typeof p2pSetup>;

    test.each([
      { name: "the byte limit", size: 20 << 20, chunk: 512 << 10 },
      { name: "the frame limit", size: 200 << 10, chunk: 1 << 10 },
    ])(
      "a slow file read passes $name, fails its stream and continues from the delivered offset",
      async ({ size, chunk }) => {
        const file = source(size, chunk);
        const records: LogRecord[] = [];
        const overrun = gate();
        const p = p2pSetup(readAgent(file, chunk), {
          logger: (record) => {
            records.push(record);
            if (record.event === LogEvent.StreamOverrun) overrun.open();
          },
        });
        const { chunks, done } = slowRead(
          p.h.client.sandbox(SANDBOX),
          overrun.promise,
        );
        const bytes = await p.h.clock.run(done);
        // No gap and no duplicate: the bytes equal the source.
        expect(bytes.length).toBe(file.length);
        expect(Buffer.compare(bytes, file)).toBe(0);
        const overruns = records.filter(
          (r) => r.event === LogEvent.StreamOverrun,
        );
        expect(overruns.length).toBeGreaterThanOrEqual(1);
        for (const record of overruns) {
          // The queue never held more than its limits.
          expect(record.queuedFrames!).toBeLessThanOrEqual(64);
          expect(record.queuedBytes!).toBeLessThanOrEqual(8 << 20);
        }
        // Recovery used new streams on the same session from delivered offsets.
        const offsets = readOffsets(p.rtc);
        expect(offsets[0]).toBe(0n);
        expect(offsets.length).toBeGreaterThanOrEqual(2);
        for (let i = 1; i < offsets.length; i++) {
          expect(offsets[i]!).toBeGreaterThan(offsets[i - 1]!);
        }
        // The first stream delivered every chunk that its queue held, and the
        // next request starts right after them.
        const firstQueued = overruns[0]!.queuedFrames!;
        expect(offsets[1]! % BigInt(chunk)).toBe(0n);
        expect(offsets[1]!).toBeGreaterThanOrEqual(BigInt(firstQueued * chunk));
        expect(chunks.length).toBeGreaterThan(firstQueued);
        expect(p.h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(p.h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      },
    );

    test("a concurrent exec on the session is unaffected by a slow read", async () => {
      const file = source(2 << 20, 4 << 10);
      const overrun = gate();
      let execPeer: FakeAgentPeer | undefined;
      let execStream = 0n;
      const p = p2pSetup(
        readAgent(file, 4 << 10, (frame, peer) => {
          execPeer = peer;
          execStream = frame.streamId;
          execEvent(peer, frame.streamId, ev.started());
          execEvent(peer, frame.streamId, ev.stdout(0, "out"));
        }),
        {
          logger: (record) => {
            if (record.event === LogEvent.StreamOverrun) overrun.open();
          },
        },
      );
      const sandbox = p.h.client.sandbox(SANDBOX);
      const exec = sandbox.run({ command: ["sleep-ish"] });
      await p.h.clock.settle();
      // The read consumer stays blocked until the exec has finished.
      const execDone = gate();
      const read = slowRead(sandbox, execDone.promise);
      await p.h.clock.run(overrun.promise);
      expect(read.chunks).toHaveLength(1);
      execEvent(execPeer!, execStream, ev.exited(0));
      const run = await p.h.clock.run(exec);
      expect(text(run.stdout)).toBe("out");
      expect(run.result.kind).toBe(ExecResultKind.Exited);
      execDone.open();
      const bytes = await p.h.clock.run(read.done);
      expect(Buffer.compare(bytes, file)).toBe(0);
      // The exec stream never failed or restarted.
      const execRequests = p.rtc.frames.filter(
        (f) => f.payload.case === "execRequest",
      );
      expect(execRequests).toHaveLength(1);
      expect(p.h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test("a consumer that keeps up never overruns", async () => {
      // 10 MiB in total: more than one stream queue holds.
      const file = source(10 << 20, 512 << 10);
      const records: LogRecord[] = [];
      const p = p2pSetup(readAgent(file, 512 << 10, undefined, true), {
        logger: (record) => records.push(record),
      });
      const bytes = await p.h.clock.run(
        p.h.client.sandbox(SANDBOX).readFileBytes("/big"),
      );
      expect(Buffer.compare(bytes, file)).toBe(0);
      expect(records.filter((r) => r.event === LogEvent.StreamOverrun)).toEqual(
        [],
      );
      expect(readOffsets(p.rtc)).toEqual([0n]);
    });

    test("a read cancelled while the consumer is paused delivers no buffered chunk and no success", async () => {
      // Three chunks and the end frame arrive while the consumer holds the
      // first chunk: the queue then holds a buffered terminal frame.
      const file = source(3 << 10, 1 << 10);
      const p = p2pSetup(readAgent(file, 1 << 10));
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const chunks: Uint8Array[] = [];
      const wait = gate();
      const done = (async () => {
        for await (const chunk of p.h.client
          .sandbox(SANDBOX)
          .readFile("/big", { signal: controller.signal })) {
          chunks.push(chunk);
          if (chunks.length === 1) await wait.promise;
        }
        return "completed";
      })().catch((e: unknown) => e);
      await p.h.clock.advance(1000);
      expect(chunks).toHaveLength(1);
      controller.abort(reason);
      wait.open();
      expect(await p.h.clock.run(done)).toBe(reason);
      // Only the chunk that was delivered before the abort.
      expect(chunks).toHaveLength(1);
    });

    test("a read cancelled after a chunk releases its stream while the iterator stays suspended", async () => {
      // Three chunks and the end frame are queued behind the first chunk.
      const file = source(3 << 10, 1 << 10);
      const { h, rtc } = p2pSetup(readAgent(file, 1 << 10));
      const session = await h.clock.run(
        PeerSession.open(
          {
            clock: h.clock,
            ids: new UuidV7Generator(() => h.clock.wallNow()),
            dataPath: h.client.dataPath,
            apiOrigin: h.client.origin,
            relayFor: () => h.client.relay,
            sandboxes: h.client.sandboxes,
            activity: new ActivityRegistry(),
            logger: undefined,
            organizationId: ORG,
            sandboxId: SANDBOX,
          },
          rtc.RTCPeerConnection,
          undefined,
        ),
      );
      const request = (path: string) =>
        create(ReadFileRequestSchema, { readId: "r", path });
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const iterator = session
        .readFile(request("/big"), controller.signal)
        [Symbol.asyncIterator]();
      const first = await h.clock.run(iterator.next());
      expect(first.done).toBe(false);
      // The frames behind the first chunk arrived while the caller held it.
      await h.clock.settle();
      expect(session.openStreamCount).toBe(1);

      controller.abort(reason);
      // No iterator call follows; the session alone releases the stream.
      expect(session.openStreamCount).toBe(0);

      // Another read on the same session keeps working.
      const other: Uint8Array[] = [];
      for await (const event of session.readFile(request("/big"), undefined)) {
        if (event.event.case === "chunk") other.push(event.event.value.data);
      }
      expect(Buffer.compare(concat(other), file)).toBe(0);
      expect(session.openStreamCount).toBe(0);

      // Resuming the cancelled iterator rejects with the caller's reason, and
      // it delivers none of the frames that were queued at the abort.
      await expect(h.clock.run(iterator.next())).rejects.toBe(reason);
      expect(await h.clock.run(iterator.next())).toEqual({
        done: true,
        value: undefined,
      });
      expect(session.openStreamCount).toBe(0);
      session.close();
    });

    test("a transport failure still lets the consumer drain the buffered chunks and continues the read on the relay", async () => {
      const file4k = source(4 << 10, 1 << 10);
      const kib = 1 << 10;
      let peerRef: FakeAgentPeer | undefined;
      // The agent sends the first three KiB and then never ends the read.
      const p = p2pSetup((frame, peer) => {
        if (frame.payload.case !== "fileReadRequest") return;
        peerRef = peer;
        for (let at = 0; at < 3 * kib; at += kib) {
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: {
              case: "fileReadEvent",
              value: {
                event: {
                  case: "chunk",
                  value: {
                    offset: BigInt(at),
                    data: file4k.subarray(at, at + kib),
                  },
                },
              },
            },
          });
        }
      });
      // The relay serves the rest of the file from the delivered offset.
      p.h.api.stream(RelayService, "ReadFile", function* () {
        yield file.accepted();
        yield file.chunk(3 * kib, file4k.subarray(3 * kib));
        yield file.end(4 * kib);
      });
      const chunks: Uint8Array[] = [];
      const wait = gate();
      // No catch: a rejected continuation must fail the test.
      const done = (async () => {
        for await (const chunk of p.h.client
          .sandbox(SANDBOX)
          .readFile("/big")) {
          chunks.push(chunk);
          if (chunks.length === 1) await wait.promise;
        }
      })();
      await p.h.clock.advance(1000);
      expect(chunks).toHaveLength(1);
      // The channel fails while two chunks are still buffered.
      peerRef!.fail();
      await p.h.clock.settle();
      wait.open();
      await p.h.clock.run(done);
      // The buffered chunks were delivered before the failure took effect;
      // the read then continued from the delivered offset.
      expect(Buffer.compare(concat(chunks), file4k)).toBe(0);
      expect(readOffsets(p.rtc)).toEqual([0n]);
      const peerRead = p.rtc.frames.find(
        (f) => f.payload.case === "fileReadRequest",
      )!.payload.value as { readId: string; path: string };
      const relayReads = p.h.api.callsOf("ReadFile");
      expect(relayReads).toHaveLength(1);
      const relayRead = relayReads[0]!.request as any;
      expect(relayRead.offset).toBe(BigInt(3 * kib));
      expect(relayRead.path).toBe("/big");
      expect(relayRead.path).toBe(peerRead.path);
      expect(relayRead.readId).toBe(peerRead.readId);
    });

    describe("a channel failure that an old session reports late", () => {
      const chunkSize = 1 << 10;
      const relayOffset = 3 * chunkSize;
      const snapshot = source(4 << 10, 1 << 10);

      /**
       * Three chunks of a read, no end frame, and an exec that starts and
       * exits at once; `execStarted` leaves an exec running instead.
       */
      function stallingAgent(execStarted = false): FakeAgent {
        return (frame, peer) => {
          if (frame.payload.case === "execRequest") {
            execEvent(peer, frame.streamId, ev.started());
            if (!execStarted) {
              execEvent(peer, frame.streamId, ev.exited(0));
            }
            return;
          }
          if (frame.payload.case !== "fileReadRequest") return;
          for (let at = 0; at < relayOffset; at += chunkSize) {
            peer.send({
              streamId: frame.streamId,
              sandboxId: SANDBOX,
              kind: DataFrameKind.FILE_READ_EVENT,
              payload: {
                case: "fileReadEvent",
                value: {
                  event: {
                    case: "chunk",
                    value: {
                      offset: BigInt(at),
                      data: snapshot.subarray(at, at + chunkSize),
                    },
                  },
                },
              },
            });
          }
        };
      }

      /**
       * Starts a read that pauses after its first chunk. The old channel then
       * fails while two chunks are buffered, so the read learns about the
       * failure only after its consumer resumes.
       */
      async function pausedReadThatLosesItsChannel(p: FakeWebRtcHarness) {
        const sandbox = p.h.client.sandbox(SANDBOX);
        const wait = gate();
        const chunks: Uint8Array[] = [];
        const done = (async () => {
          for await (const chunk of sandbox.readFile("/big")) {
            chunks.push(chunk);
            if (chunks.length === 1) await wait.promise;
          }
          return "completed";
        })().catch((e: unknown) => e);
        await p.h.clock.advance(1000);
        expect(chunks).toHaveLength(1);
        expect(chunks[0]).toHaveLength(chunkSize);
        expect(p.rtc.channels).toHaveLength(1);
        p.rtc.peers[0]!.fail();
        await p.h.clock.settle();
        return { sandbox, wait, done, chunks };
      }

      test("a forced peer-to-peer handle returns the error and keeps the healthy replacement", async () => {
        const p = p2pSetup(stallingAgent(), {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h, rtc } = p;
        const { sandbox, wait, done } = await pausedReadThatLosesItsChannel(p);
        // Another operation opens the replacement session while the read of
        // the old session still waits for its consumer.
        await h.clock.run(sandbox.run({ command: ["a"] }));
        expect(rtc.channels).toHaveLength(2);
        wait.open();
        const error = await h.clock.run(done);
        expect(error).toBeInstanceOf(DataPathError);
        expect((error as DataPathError).code).toBe(Code.Unavailable);
        expect((error as DataPathError).cause).toBeInstanceOf(
          PeerUnavailableError,
        );
        // The late failure did not retire the replacement.
        expect(rtc.channels[1]!.readyState).toBe("open");
        await h.clock.run(sandbox.run({ command: ["b"] }));
        expect(rtc.channels).toHaveLength(2);
        expect(h.api.callsOf("OpenSession")).toHaveLength(2);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(2);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });

      test("a failure of the installed session still retires it and a later operation reconnects", async () => {
        const p = p2pSetup(stallingAgent(), {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h, rtc } = p;
        const { sandbox, wait, done } = await pausedReadThatLosesItsChannel(p);
        // No other operation replaced the session: the failed one is still
        // the installed session when the read reports the failure.
        wait.open();
        const error = await h.clock.run(done);
        expect(error).toBeInstanceOf(DataPathError);
        expect((error as DataPathError).code).toBe(Code.Unavailable);
        expect(rtc.channels).toHaveLength(1);
        await h.clock.run(sandbox.run({ command: ["b"] }));
        expect(rtc.channels).toHaveLength(2);
        expect(h.api.callsOf("OpenSession")).toHaveLength(2);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });

      test("a paused peer read resumes on relay after another read detects the failure", async () => {
        const p = p2pSetup(stallingAgent());
        const { h, rtc } = p;
        h.api.stream(
          RelayService,
          "ReadFile",
          function* ({ path }: ReadFileRequest) {
            yield file.accepted();
            if (path === "/other") {
              yield file.chunk(0, "relay");
              yield file.end(5);
              return;
            }
            yield file.chunk(relayOffset, snapshot.subarray(relayOffset));
            yield file.end(snapshot.length);
          },
        );
        const { sandbox, wait, done, chunks } =
          await pausedReadThatLosesItsChannel(p);
        expect(text(await h.clock.run(sandbox.readFileBytes("/other")))).toBe(
          "relay",
        );
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        wait.open();
        expect(await h.clock.run(done)).toBe("completed");
        expect(Buffer.compare(concat(chunks), snapshot)).toBe(0);

        const peerReads = rtc.frames.flatMap(({ payload }) =>
          payload.case === "fileReadRequest" ? [payload.value] : [],
        );
        expect(peerReads).toMatchObject([{ path: "/big", offset: 0n }]);
        const peerReadId = peerReads[0]!.readId;

        const reads = h.api
          .callsOf("ReadFile")
          .map(({ request }) => request as ReadFileRequest);
        expect(reads).toMatchObject([
          { path: "/other", offset: 0n },
          { path: "/big", offset: 3072n, readId: peerReadId },
        ]);
        const triggerReadId = reads[0]!.readId;
        expect(triggerReadId).not.toBe(peerReadId);
        expect(
          h.api.callsOf("AuthorizeRelay").map(({ request }) => request),
        ).toMatchObject([
          { operationId: triggerReadId },
          { operationId: peerReadId },
        ]);
        expect(rtc.channels).toHaveLength(1);
      });

      test("a replacement session that opens after the relay won is closed unused and its waiters use the relay", async () => {
        const full = 2 << 20;
        const stallMs = 90_000;
        const p = p2pSetup(stallingAgent());
        const { h, rtc } = p;
        h.api.stream(
          RelayService,
          "ReadFile",
          function* ({ path }: ReadFileRequest) {
            yield file.accepted();
            if (path === "/other") {
              yield file.chunk(0, "relay");
              yield file.end(5);
              return;
            }
            yield file.chunk(relayOffset, snapshot.subarray(relayOffset));
            yield file.end(snapshot.length);
          },
        );
        // Pause a read of the first session with chunks still buffered.
        const sandbox = h.client.sandbox(SANDBOX);
        const wait = gate();
        const chunks: Uint8Array[] = [];
        const done = (async () => {
          for await (const chunk of sandbox.readFile("/big")) {
            chunks.push(chunk);
            if (chunks.length === 1) await wait.promise;
          }
          return "completed";
        })().catch((e: unknown) => e);
        await h.clock.advance(1000);
        expect(chunks).toHaveLength(1);
        expect(rtc.channels).toHaveLength(1);
        const channel = rtc.channels[0]!;

        // A partial send stalls with its caller gone: the session ends with a
        // send stall that no live operation reports.
        channel.afterSend = () => {
          channel.bufferedAmount = full;
        };
        const controller = new AbortController();
        const reason = new Error("caller cancelled");
        const write = sandbox
          .writeFile("/a", new Uint8Array(40 << 10), {
            signal: controller.signal,
          })
          .catch((error: unknown) => error);
        await h.clock.settle();
        controller.abort(reason);
        expect(await h.clock.run(write, 0)).toBe(reason);
        await h.clock.advance(stallMs);
        expect(channel.readyState).toBe("closed");

        // Hold the response of the replacement session while two waiters join.
        const open = gate();
        h.api.unary(DataPathService, "OpenSession", async (_req, call) => {
          await open.promise;
          return {
            sessionId: `session-${call.index + 1}`,
            sdpAnswer: "v=0 fake-answer",
            expiresIn: { seconds: 3600n },
          };
        });
        const waiters = [
          sandbox.readFileBytes("/other").catch((e: unknown) => e),
          sandbox.readFileBytes("/other").catch((e: unknown) => e),
        ];
        await h.clock.advance(1000);
        expect(h.api.callsOf("OpenSession")).toHaveLength(2);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);

        // The old read learns about the stall and commits the relay.
        wait.open();
        await h.clock.settle();
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        const framesBefore = rtc.frames.length;

        open.open();
        const results = await h.clock.run(Promise.all(waiters));
        expect(results.map((r) => text(r as Uint8Array))).toEqual([
          "relay",
          "relay",
        ]);
        expect(await h.clock.run(done)).toBe("completed");
        expect(Buffer.compare(concat(chunks), snapshot)).toBe(0);
        // The unused replacement was closed and never carried a frame.
        expect(rtc.channels).toHaveLength(2);
        expect(rtc.channels[1]!.readyState).toBe("closed");
        expect(rtc.channels[1]!.sendAttempts).toBe(0);
        expect(rtc.frames).toHaveLength(framesBefore);
        expect(rtc.closedConnections).toBe(2);
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      });

      test("an exec of an old session that fails late keeps the healthy replacement", async () => {
        const p = p2pSetup(stallingAgent(true), {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h, rtc } = p;
        const sandbox = h.client.sandbox(SANDBOX);
        const wait = gate();
        let events = 0;
        const done = (async () => {
          for await (const _ of sandbox.exec({ command: ["x"] })) {
            if (++events === 1) await wait.promise;
          }
          return "completed";
        })().catch((e: unknown) => e);
        await h.clock.advance(1000);
        expect(events).toBe(1);
        rtc.peers[0]!.fail();
        await h.clock.settle();
        // A read opens the replacement session.
        const read = sandbox.readFileBytes("/big").catch((e: unknown) => e);
        await h.clock.advance(1000);
        expect(rtc.channels).toHaveLength(2);
        wait.open();
        const error = await h.clock.run(done);
        expect(error).toBeInstanceOf(DataPathError);
        expect(rtc.channels[1]!.readyState).toBe("open");
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        // Settle the read that waits for its end frame.
        rtc.peers[1]!.fail();
        await h.clock.run(read);
      });
    });

    test("a burst below both limits is queued without failing the stream", async () => {
      // 64 frames of 1 KiB: the chunks and the end frame reach 64 frames at
      // the most, below 8 MiB.
      const file = source(63 << 10, 1 << 10);
      const records: LogRecord[] = [];
      const wait = gate();
      const p = p2pSetup(readAgent(file, 1 << 10), {
        logger: (record) => records.push(record),
      });
      const { done } = slowRead(p.h.client.sandbox(SANDBOX), wait.promise);
      await p.h.clock.settle();
      wait.open();
      const bytes = await p.h.clock.run(done);
      expect(Buffer.compare(bytes, file)).toBe(0);
      expect(records.filter((r) => r.event === LogEvent.StreamOverrun)).toEqual(
        [],
      );
      expect(readOffsets(p.rtc)).toEqual([0n]);
    });
  });

  describe("send back-pressure", () => {
    /** Above the 1 MiB high-water mark of the session. */
    const FULL = 2 << 20;
    const STALL_MS = 90_000;

    function writeAgent(): FakeAgent {
      return (frame, peer) => {
        if (frame.payload.case === "fileWriteChunk") {
          const req = frame.payload.value;
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_WRITE_RESULT,
            payload: {
              case: "fileWriteResult",
              value: {
                writeId: req.writeId,
                offset: req.offset,
                length: BigInt(req.data.length),
                finished: req.finish !== undefined,
                sizeBytes: req.finish?.sizeBytes ?? 0n,
              },
            },
          });
        }
      };
    }

    /**
     * Opens the session of one sandbox handle with a small write and returns
     * the handle and its channel. Each handle owns its own session.
     */
    async function warmUp(p: ReturnType<typeof p2pSetup>) {
      const sandbox = p.h.client.sandbox(SANDBOX);
      await p.h.clock.run(sandbox.writeFile("/warm", "x"));
      expect(p.rtc.channels).toHaveLength(1);
      expect(p.rtc.frames).toHaveLength(1);
      return { sandbox, channel: p.rtc.channels[0]! };
    }

    function refillAfterSend(channel: FakeChannelControl) {
      const sent = rs.fn(() => {
        channel.bufferedAmount = FULL;
      });
      channel.afterSend = sent;
      return sent;
    }

    test("concurrent multi-fragment writes never interleave their frames", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      // Every message that the SDK sends refills the buffer, so a sender
      // must wait again between the fragments of one frame.
      let messages = 0;
      channel.bufferedAmount = FULL;
      channel.afterSend = () => {
        messages++;
        channel.bufferedAmount = FULL;
      };
      // 40 KiB each: three data channel messages per frame.
      const dataA = new Uint8Array(40 << 10).fill(0xa1);
      const dataB = new Uint8Array(40 << 10).fill(0xb2);
      const a = sandbox.writeFile("/a", dataA);
      const b = sandbox.writeFile("/b", dataB);
      await h.clock.settle();
      // Back-pressure: nothing is sent while the buffer is full.
      expect(messages).toBe(0);
      expect(rtc.frames).toHaveLength(1);
      const done = Promise.all([a, b]);
      // The first fragment may wait beyond the partial-frame limit.
      await h.clock.advance(STALL_MS + 1);
      expect(messages).toBe(0);
      for (let i = 0; i < 6; i++) {
        // Each fragment progresses in time, but the whole frame takes more
        // than 90 seconds to send. The last fragment of the second frame goes
        // out inside the 330 second deadline of its write attempt.
        channel.drain();
        await h.clock.settle();
        expect(messages).toBe(i + 1);
        await h.clock.advance(46_000);
      }
      const [writtenA, writtenB] = await h.clock.run(done);
      expect(writtenA.sizeBytes).toBe(BigInt(dataA.length));
      expect(writtenB.sizeBytes).toBe(BigInt(dataB.length));
      // Both frames reached the decoder complete and in order.
      expect(messages).toBe(6);
      expect(rtc.frames).toHaveLength(3);
      const [, first, second] = rtc.frames;
      for (const frame of [first!, second!]) {
        expect(frame.payload.case).toBe("fileWriteChunk");
      }
      const chunks = [first!, second!].map(
        (frame) =>
          (frame.payload as { value: { data: Uint8Array } }).value.data,
      );
      expect(new Set([first!.streamId, second!.streamId]).size).toBe(2);
      expect(chunks[0]!.length).toBe(40 << 10);
      expect(chunks[1]!.length).toBe(40 << 10);
      expect(chunks[0]!.every((byte) => byte === chunks[0]![0])).toBe(true);
      expect(chunks[1]!.every((byte) => byte === chunks[1]![0])).toBe(true);
      expect(new Set([chunks[0]![0], chunks[1]![0]])).toEqual(
        new Set([0xa1, 0xb2]),
      );
    });

    test("a single request waits for the buffer and then completes", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.bufferedAmount = FULL;
      let messages = 0;
      channel.afterSend = () => messages++;
      const write = sandbox.writeFile("/a", new Uint8Array(40 << 10).fill(7));
      await h.clock.settle();
      expect(messages).toBe(0);
      // A drained event while the buffer still reports a full queue does not
      // release the sender.
      channel.drain(FULL);
      await h.clock.settle();
      expect(messages).toBe(0);
      channel.drain(0);
      const written = await h.clock.run(write);
      expect(written.sizeBytes).toBe(BigInt(40 << 10));
      expect(messages).toBe(3);
      expect(rtc.frames).toHaveLength(2);
    });

    test("a caller aborted while its frame waits for the send turn returns before the turn is released", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.bufferedAmount = FULL;
      let messages = 0;
      channel.afterSend = () => messages++;
      // The first write holds the send turn while it waits for the buffer.
      const holder = sandbox.writeFile("/a", new Uint8Array(40 << 10).fill(7));
      await h.clock.settle();
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      let outcome: unknown = "pending";
      const cancelled = sandbox
        .run({ command: ["rm", "-rf", "/data"], signal: controller.signal })
        .then(
          () => (outcome = "completed"),
          (error: unknown) => (outcome = error),
        );
      // A later request queues behind the cancelled one.
      const later = sandbox.writeFile("/c", new Uint8Array(40 << 10).fill(9));
      await h.clock.settle();
      expect(outcome).toBe("pending");
      controller.abort(reason);
      await h.clock.settle();
      // The caller is released with its reason although the buffer is still
      // full and the active sender still holds the turn.
      expect(outcome).toBe(reason);
      expect(messages).toBe(0);
      await cancelled;
      // The active sender and the session are still usable; the later frame
      // keeps its place after the active one.
      for (let i = 0; i < 10 && messages < 6; i++) {
        channel.drain(0);
        await h.clock.settle();
      }
      const [heldWrite, laterWrite] = await h.clock.run(
        Promise.all([holder, later]),
      );
      expect(heldWrite.sizeBytes).toBe(BigInt(40 << 10));
      expect(laterWrite.sizeBytes).toBe(BigInt(40 << 10));
      expect(messages).toBe(6);
      expect(
        rtc.frames.map((frame) =>
          frame.payload.case === "fileWriteChunk"
            ? frame.payload.value.path
            : frame.kind,
        ),
      ).toEqual(["/warm", "/a", "/c"]);
      expect(rtc.channels).toHaveLength(1);
      expect(channel.readyState).toBe("open");
    });

    test("an abort during a frame in progress returns at once and still lets that frame finish", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.bufferedAmount = FULL;
      let messages = 0;
      channel.afterSend = () => {
        messages++;
        channel.bufferedAmount = FULL;
      };
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      let outcome: unknown = "pending";
      const write = sandbox
        .writeFile("/a", new Uint8Array(40 << 10).fill(7), {
          signal: controller.signal,
        })
        .then(
          () => (outcome = "completed"),
          (error: unknown) => (outcome = error),
        );
      await h.clock.settle();
      channel.drain();
      await h.clock.settle();
      expect(messages).toBe(1);
      controller.abort(reason);
      await h.clock.settle();
      expect(outcome).toBe(reason);
      for (let i = 0; i < 10 && messages < 3; i++) {
        channel.drain();
        await h.clock.settle();
      }
      expect(messages).toBe(3);
      expect(rtc.frames).toHaveLength(2);
      await write;
    });

    for (const forced of [false, true]) {
      test(`a stalled partial frame outlives its caller and releases a queued ${forced ? "forced peer" : "automatic"} write`, async () => {
        const { h, rtc } = p2pSetup(writeAgent(), {
          transport: forced ? DataPathTransport.PEER_TO_PEER : undefined,
        });
        const { sandbox, channel } = await warmUp({ h, rtc });
        const sent = refillAfterSend(channel);
        const controller = new AbortController();
        const reason = new Error("caller cancelled");
        const first = sandbox
          .writeFile("/a", new Uint8Array(40 << 10), {
            signal: controller.signal,
          })
          .catch((error: unknown) => error);
        await h.clock.settle();
        expect(sent).toHaveBeenCalledTimes(1);
        controller.abort(reason);
        expect(await h.clock.run(first, 0)).toBe(reason);

        h.api.unary(RelayService, "WriteFile", (req) => ({
          writeId: req.writeId,
          offset: req.offset,
          length: BigInt(req.data.length),
          finished: req.finish !== undefined,
          sizeBytes: req.finish?.sizeBytes ?? 0n,
        }));
        const second = sandbox
          .writeFile("/b", "queued")
          .catch((error: unknown) => error);
        await h.clock.advance(STALL_MS - 1);
        expect(channel.readyState).toBe("open");
        expect(sent).toHaveBeenCalledTimes(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        await h.clock.advance(1);

        expect(channel.readyState).toBe("closed");
        const result = await h.clock.run(second);
        expect(rtc.frames).toHaveLength(1);
        expect(sent).toHaveBeenCalledTimes(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        if (forced) {
          expect(result).toBeInstanceOf(DataPathError);
          expect(result).toHaveProperty("code", Code.Unavailable);
          await h.clock.run(sandbox.writeFile("/c", "new peer"));
          expect(rtc.channels).toHaveLength(2);
          expect(h.api.callsOf("OpenSession")).toHaveLength(2);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        } else {
          expect(result).toHaveProperty("sizeBytes", 6n);
          expect(sandbox.transport).toBe(DataPathTransport.RELAY);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
          expect(h.api.callsOf("WriteFile")).toHaveLength(1);
        }
      });
    }

    test("a stalled partial frame fails both live forced peer writes", async () => {
      const p = p2pSetup(writeAgent(), {
        transport: DataPathTransport.PEER_TO_PEER,
      });
      const { h } = p;
      const { sandbox, channel } = await warmUp(p);
      const sent = refillAfterSend(channel);
      const first = sandbox
        .writeFile("/a", new Uint8Array(40 << 10))
        .catch((error: unknown) => error);
      const queued = sandbox
        .writeFile("/b", "queued")
        .catch((error: unknown) => error);
      await h.clock.advance(STALL_MS);
      expect(channel.readyState).toBe("closed");
      for (const result of await h.clock.run(Promise.all([first, queued]))) {
        expect(result).toBeInstanceOf(DataPathError);
        expect(result).toHaveProperty("code", Code.Unavailable);
      }
      expect(sent).toHaveBeenCalledTimes(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("an expired partial frame with no live caller permits a fresh automatic peer", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      const sent = refillAfterSend(channel);
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const first = sandbox
        .writeFile("/a", new Uint8Array(40 << 10), {
          signal: controller.signal,
        })
        .catch((error: unknown) => error);
      await h.clock.settle();
      expect(sent).toHaveBeenCalledTimes(1);
      controller.abort(reason);
      expect(await h.clock.run(first, 0)).toBe(reason);
      await h.clock.advance(STALL_MS);

      expect(channel.readyState).toBe("closed");
      const result = await h.clock.run(sandbox.writeFile("/b", "new peer"));
      expect(result.sizeBytes).toBe(8n);
      expect(sent).toHaveBeenCalledTimes(1);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(rtc.channels).toHaveLength(2);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("the deadline lets a drained buffer proceed before its low event arrives", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      const sent = rs.fn();
      channel.afterSend = sent;
      sent.mockImplementationOnce(() => {
        channel.bufferedAmount = FULL;
      });
      const first = sandbox.writeFile("/a", new Uint8Array(40 << 10));
      const queued = sandbox.writeFile("/b", "queued");
      await h.clock.advance(STALL_MS - 1);
      expect(sent).toHaveBeenCalledTimes(1);
      channel.bufferedAmount = 0;
      await h.clock.advance(1);

      const results = await h.clock.run(Promise.all([first, queued]), 0);
      expect(results.map(({ sizeBytes }) => sizeBytes)).toEqual([
        40n << 10n,
        6n,
      ]);
      expect(sent).toHaveBeenCalledTimes(4);
      expect(rtc.channels).toHaveLength(1);
      expect(channel.readyState).toBe("open");
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("a send that throws in the middle of a frame retires the session and no later frame follows", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      // `channel.sendAttempts` counts every send call; `delivered` counts the
      // fragments that the fake peer accepted. The channel takes the first
      // fragment of the frame and refuses the second before delivery, as an
      // RTCDataChannel does with an OperationError.
      // The warm-up already sent messages; count from here.
      const attemptsBefore = channel.sendAttempts;
      let delivered = 0;
      channel.afterSend = () => {
        delivered++;
        channel.sendError = new Error("OperationError: send queue is full");
      };
      const partial = sandbox
        .writeFile("/a", new Uint8Array(40 << 10).fill(7))
        .catch((e) => e);
      const queued = sandbox
        .writeFile("/b", new Uint8Array(40 << 10).fill(8))
        .catch((e) => e);
      await h.clock.settle();
      // Two sends were attempted for the first frame, but only the first
      // fragment reached the peer; the queued frame never followed on the
      // dead byte stream.
      expect(channel.sendAttempts - attemptsBefore).toBe(2);
      expect(delivered).toBe(1);
      expect(channel.readyState).toBe("closed");
      await h.clock.run(Promise.all([partial, queued]));
      expect(channel.sendAttempts - attemptsBefore).toBe(2);
      expect(delivered).toBe(1);
      expect(rtc.frames).toHaveLength(1);
    });

    describe("a first message that fails on a channel that is not open", () => {
      function installRelayRead(h: Harness) {
        h.api.stream(RelayService, "ReadFile", function* () {
          yield file.accepted();
          yield file.chunk(0, "relay");
          yield file.end(5);
        });
      }

      for (const readyState of ["closing", "closed"]) {
        test(`a ${readyState} channel moves an automatic handle to the relay before its close event`, async () => {
          const p = p2pSetup(writeAgent());
          const { h, rtc } = p;
          const { sandbox, channel } = await warmUp(p);
          installRelayRead(h);
          // The close event of the channel has not arrived: the session is
          // still installed, but every send fails.
          channel.readyState = readyState;
          const bytes = await h.clock.run(sandbox.readFileBytes("/a"));
          expect(text(bytes)).toBe("relay");
          expect(sandbox.transport).toBe(DataPathTransport.RELAY);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
          const reads = h.api.callsOf("ReadFile");
          expect(reads).toHaveLength(1);
          expect(
            (reads[0]!.request as unknown as { offset: bigint }).offset,
          ).toBe(0n);
          // No second peer was opened, and the next operation uses the relay.
          expect(rtc.channels).toHaveLength(1);
          expect(h.api.callsOf("OpenSession")).toHaveLength(1);
          await h.clock.run(sandbox.readFileBytes("/a"));
          expect(h.api.callsOf("ReadFile")).toHaveLength(2);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
          expect(h.api.callsOf("OpenSession")).toHaveLength(1);
          expect(rtc.channels).toHaveLength(1);
        });
      }

      test("a forced peer-to-peer handle returns the unavailable error and no relay authorization", async () => {
        const p = p2pSetup(writeAgent(), {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h } = p;
        const { sandbox, channel } = await warmUp(p);
        installRelayRead(h);
        channel.readyState = "closing";
        const error = await h.clock
          .run(sandbox.readFileBytes("/a"))
          .catch((e) => e);
        expect(error).toBeInstanceOf(DataPathError);
        expect((error as DataPathError).code).toBe(Code.Unavailable);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(h.api.callsOf("ReadFile")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });

      test("the send failure is the cause of the peer failure", async () => {
        const p = p2pSetup(writeAgent(), {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h } = p;
        const { sandbox, channel } = await warmUp(p);
        channel.readyState = "closing";
        const error = await h.clock
          .run(sandbox.readFileBytes("/a"))
          .catch((e) => e);
        const peerFailure = (error as DataPathError).cause;
        expect(peerFailure).toBeInstanceOf(PeerUnavailableError);
        expect(((peerFailure as Error).cause as Error).message).toBe(
          "channel not open",
        );
      });

      test("a first message that fails on a channel that is still open keeps the session", async () => {
        const p = p2pSetup(writeAgent());
        const { h, rtc } = p;
        const { sandbox, channel } = await warmUp(p);
        channel.sendError = new Error("OperationError: send queue is full");
        const error = await h.clock
          .run(sandbox.run({ command: ["a"] }))
          .catch((e) => e);
        expect(error).toBeInstanceOf(Error);
        expect((error as Error).message).toContain("send queue is full");
        channel.sendError = undefined;
        // The session is not retired: the next write uses it.
        await h.clock.run(sandbox.writeFile("/b", "x"));
        expect(rtc.channels).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });
    });

    test("a caller aborted while its first message waits for the buffer sends nothing", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.bufferedAmount = FULL;
      let messages = 0;
      channel.afterSend = () => messages++;
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const cancelled = sandbox
        .run({ command: ["rm", "-rf", "/data"], signal: controller.signal })
        .catch((e) => e);
      await h.clock.settle();
      expect(messages).toBe(0);
      controller.abort(reason);
      await h.clock.settle();
      channel.drain(0);
      await h.clock.settle();
      expect(await h.clock.run(cancelled)).toBe(reason);
      expect(messages).toBe(0);
      expect(
        rtc.frames.some((frame) => frame.kind === DataFrameKind.EXEC_REQUEST),
      ).toBe(false);
      // The send turn is released, so a later request still goes out.
      const written = await h.clock.run(
        sandbox.writeFile("/a", new Uint8Array(40 << 10).fill(7)),
      );
      expect(written.sizeBytes).toBe(BigInt(40 << 10));
      expect(messages).toBe(3);
    });

    test("a session end while a sender waits stops it from sending", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.bufferedAmount = FULL;
      let messages = 0;
      channel.afterSend = () => messages++;
      const waiting = sandbox
        .writeFile("/a", new Uint8Array(40 << 10))
        .catch((e) => e);
      const queued = sandbox
        .writeFile("/b", new Uint8Array(40 << 10))
        .catch((e) => e);
      await h.clock.settle();
      expect(messages).toBe(0);
      rtc.peers[0]!.endSession(SessionEndReason.UNSPECIFIED);
      await h.clock.settle();
      // The session is gone: neither sender writes to the dead channel.
      expect(messages).toBe(0);
      // Each write recovers on a new session and completes there.
      const results = await h.clock.run(Promise.all([waiting, queued]));
      for (const result of results) {
        expect(result).not.toBeInstanceOf(Error);
      }
      expect(rtc.channels).toHaveLength(2);
      expect(messages).toBe(0);
    });

    test("a session end releases the backpressured sender and the queued senders even if the old channel emits no event", async () => {
      const p = p2pSetup(writeAgent());
      const { h, rtc } = p;
      const { sandbox, channel } = await warmUp(p);
      // The channel that the session closes emits neither `close` nor
      // `bufferedamountlow`, as a channel of a closed peer connection can.
      channel.suppressCloseEvent = true;
      let messages = 0;
      channel.afterSend = () => {
        messages++;
        // The buffer stays full after each fragment, so the sender must wait.
        channel.bufferedAmount = FULL;
      };
      channel.bufferedAmount = FULL;
      const waiting = sandbox
        .writeFile("/a", new Uint8Array(40 << 10))
        .catch((e) => e);
      const queued = sandbox
        .writeFile("/b", new Uint8Array(40 << 10))
        .catch((e) => e);
      await h.clock.settle();
      // One fragment of the first frame goes out when the buffer drains once.
      channel.drain();
      await h.clock.settle();
      expect(messages).toBe(1);
      rtc.peers[0]!.endSession(SessionEndReason.UNSPECIFIED);
      // The session end releases the senders without waiting for the timer.
      const endedAt = h.clock.now();
      const results = await h.clock.run(Promise.all([waiting, queued]));
      expect(h.clock.now() - endedAt).toBeLessThan(STALL_MS);
      for (const result of results) {
        expect(result).not.toBeInstanceOf(Error);
      }
      // The old channel sent no further fragment after the end; both writes
      // completed on one replacement session.
      expect(messages).toBe(1);
      expect(channel.readyState).toBe("closed");
      expect(rtc.channels).toHaveLength(2);
      expect(h.api.callsOf("OpenSession")).toHaveLength(2);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("closing the handle releases a backpressured sender even if the channel emits no event", async () => {
      const p = p2pSetup(writeAgent());
      const { h } = p;
      const { sandbox, channel } = await warmUp(p);
      channel.suppressCloseEvent = true;
      const sent = refillAfterSend(channel);
      const sleep = rs.spyOn(h.clock, "sleep");
      const waiting = sandbox
        .writeFile("/a", new Uint8Array(40 << 10))
        .catch((e) => e);
      const queued = sandbox
        .writeFile("/b", new Uint8Array(40 << 10))
        .catch((e) => e);
      await h.clock.settle();
      expect(sent).toHaveBeenCalledTimes(1);
      // Every write attempt also has a longer deadline timer.
      const stallTimers = sleep.mock.calls.filter(([ms]) => ms <= STALL_MS);
      expect(stallTimers).toHaveLength(1);
      const timerSignal = stallTimers[0]![1];
      expect(timerSignal?.aborted).toBe(false);
      sandbox.close();
      const results = await h.clock.run(Promise.all([waiting, queued]), 0);
      for (const result of results) {
        expect(result).toBeInstanceOf(OwnSandHandleClosedError);
      }
      expect(timerSignal?.aborted).toBe(true);
      await h.clock.advance(STALL_MS);
      expect(sent).toHaveBeenCalledTimes(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  });

  describe("closing the sandbox handle", () => {
    const exiting: FakeAgent = (frame, peer) => {
      if (frame.kind === DataFrameKind.EXEC_REQUEST) {
        execEvent(peer, frame.streamId, ev.started());
        execEvent(peer, frame.streamId, ev.exited(0));
      }
    };

    test("a close while the shared setup is pending ends every waiter and sends no OpenSession", async () => {
      const { h, rtc } = p2pSetup(exiting);
      const sandbox = h.client.sandbox(SANDBOX);
      const controller = new AbortController();
      const withSignal = sandbox
        .run({ command: ["a"], signal: controller.signal })
        .catch((e) => e);
      const withoutSignal = sandbox.run({ command: ["b"] }).catch((e) => e);
      // Setup is pending (ICE gathering takes virtual time).
      await h.clock.advance(50);
      sandbox.close();
      const errors = await h.clock.run(
        Promise.all([withSignal, withoutSignal]),
      );
      expect(errors[0]).toBeInstanceOf(OwnSandHandleClosedError);
      expect(errors[1]).toBeInstanceOf(OwnSandHandleClosedError);
      expect((errors[0] as Error).message).toBe("sandbox handle closed");
      // The setup was cancelled before the offer: no session was created.
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(rtc.channels[0]!.readyState).toBe("closed");
      // The close is not a peer failure: the handle stays on peer-to-peer.
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    describe.each([
      // The method that the WebRTC stack never answers, and the OpenSession
      // calls that the setup has made when it stops there.
      ["createOffer", 0],
      ["setLocalDescription", 0],
      ["setRemoteDescription", 1],
    ] as const)(
      "while %s of the peer connection is pending",
      (method, opens) => {
        /** Starts two waiters and holds `method`. */
        async function start(secondSignal?: AbortSignal) {
          const { h, rtc } = p2pSetup(exiting, { hold: [method] });
          const sandbox = h.client.sandbox(SANDBOX);
          const firstController = new AbortController();
          const first = sandbox
            .run({ command: ["a"], signal: firstController.signal })
            .catch((e) => e);
          const second = sandbox
            .run({ command: ["b"], signal: secondSignal })
            .catch((e) => e);
          // Gathering takes 100 virtual ms and the fake OpenSession is instant.
          await h.clock.advance(1_000);
          expect(rtc.held(method)).toBe(1);
          expect(rtc.connections).toHaveLength(1);
          expect(h.api.callsOf("OpenSession")).toHaveLength(opens);
          return { h, rtc, sandbox, firstController, first, second };
        }

        test("a close ends every waiter, closes the peer connection and starts no relay", async () => {
          const { h, rtc, sandbox, first, second } = await start();
          sandbox.close();
          const errors = await h.clock.run(Promise.all([first, second]));
          expect(errors[0]).toBeInstanceOf(OwnSandHandleClosedError);
          expect(errors[1]).toBeInstanceOf(OwnSandHandleClosedError);
          expect(rtc.closedConnections).toBe(1);
          expect(rtc.channels[0]!.readyState).toBe("closed");
          expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        });

        test("a late completion after the close installs no peer", async () => {
          const { h, rtc, sandbox, first, second } = await start();
          sandbox.close();
          await h.clock.run(Promise.all([first, second]));
          rtc.release(method);
          await h.clock.settle();
          // The late completion starts no further signaling or channel work.
          expect(h.api.callsOf("OpenSession")).toHaveLength(opens);
          expect(rtc.connections).toHaveLength(1);
          expect(rtc.frames).toHaveLength(0);
          expect(rtc.channels[0]!.readyState).toBe("closed");
          await expect(
            h.clock.run(sandbox.run({ command: ["c"] })),
          ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
          expect(rtc.connections).toHaveLength(1);
          expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        });

        test("the last caller that aborts ends with its reason and closes the peer connection", async () => {
          const secondController = new AbortController();
          const { h, rtc, firstController, first, second } = await start(
            secondController.signal,
          );
          let secondSettled = false;
          void second.then(() => {
            secondSettled = true;
          });

          const firstReason = new Error("first caller cancelled");
          firstController.abort(firstReason);
          expect(await h.clock.run(first)).toBe(firstReason);
          expect(secondSettled).toBe(false);
          expect(rtc.closedConnections).toBe(0);

          const secondReason = new Error("second caller cancelled");
          secondController.abort(secondReason);
          expect(await h.clock.run(second)).toBe(secondReason);
          expect(rtc.held(method)).toBe(1);
          expect(rtc.closedConnections).toBe(1);
          expect(rtc.channels[0]!.readyState).toBe("closed");
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        });
      },
    );

    test("a caller abort while the offer is pending cancels the setup and the next caller starts afresh", async () => {
      const { h, rtc } = p2pSetup(exiting, { hold: ["createOffer"] });
      const sandbox = h.client.sandbox(SANDBOX);
      const controller = new AbortController();
      const reason = new Error("caller cancelled");
      const first = sandbox
        .run({ command: ["a"], signal: controller.signal })
        .catch((e) => e);
      await h.clock.advance(1_000);
      expect(rtc.held("createOffer")).toBe(1);
      controller.abort(reason);
      const second = sandbox.run({ command: ["b"] }).catch((e: unknown) => e);

      await h.clock.advance(1_000);
      expect(await h.clock.run(first)).toBe(reason);
      expect(rtc.closedConnections).toBe(1);
      expect(rtc.connections).toHaveLength(2);
      expect(rtc.held("createOffer")).toBe(2);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);

      rtc.release("createOffer");
      expect(await h.clock.run(second)).toMatchObject({
        result: { kind: ExecResultKind.Exited },
      });
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(rtc.channels[0]!.readyState).toBe("closed");
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    });

    test.each(["GetIceServers", "OpenSession"] as const)(
      "a close ends both waiters before %s replies",
      async (method) => {
        const { h, rtc } = p2pSetup(exiting, { ignoreSignalingAbort: method });
        const reply = Promise.withResolvers<void>();
        if (method === "GetIceServers") {
          h.api.unary(DataPathService, method, async () => {
            await reply.promise;
            return { iceServers: [] };
          });
        } else {
          h.api.unary(DataPathService, method, async () => {
            await reply.promise;
            return { sdpAnswer: "v=0 fake-answer" };
          });
        }
        const sandbox = h.client.sandbox(SANDBOX);
        const controller = new AbortController();
        const withSignal = sandbox
          .run({ command: ["a"], signal: controller.signal })
          .catch((error: unknown) => error);
        const withoutSignal = sandbox
          .run({ command: ["b"] })
          .catch((error: unknown) => error);
        await h.clock.advance(1_000);
        expect(h.api.callsOf(method)).toHaveLength(1);
        const peerCount = method === "OpenSession" ? 1 : 0;
        expect(rtc.connections).toHaveLength(peerCount);

        sandbox.close();
        const errors = await h.clock.run(
          Promise.all([withSignal, withoutSignal]),
          0,
        );
        expect(errors[0]).toBeInstanceOf(OwnSandHandleClosedError);
        expect(errors[1]).toBe(errors[0]);
        expect(rtc.closedConnections).toBe(peerCount);
        expect(rtc.channels.map(({ readyState }) => readyState)).toEqual(
          peerCount === 1 ? ["closed"] : [],
        );

        reply.resolve();
        await h.clock.advance(1_000);
        await expect(
          h.clock.run(sandbox.run({ command: ["c"] })),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        expect(rtc.connections).toHaveLength(peerCount);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(peerCount);
        expect(rtc.frames).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      },
    );

    test("a Canceled error from OpenSession after the close still ends with the closed error", async () => {
      // Deliver the scripted error through the context seam so that the
      // Connect client cannot replace it with the setup signal's reason.
      const { h, rtc, ctx, entered, response, deliveredErrors } =
        lateOpenSessionSetup();
      const sandbox = new Sandbox(
        ctx,
        h.client.snapshots,
        rtc.RTCPeerConnection,
        undefined,
        undefined,
      );
      const scriptedError = new ConnectError(
        "scripted transport cancellation",
        Code.Canceled,
      );
      const pending = sandbox.run({ command: ["a"] }).catch((e) => e);
      await h.clock.run(entered.promise);
      // OpenSession is in flight and has not delivered its outcome yet.
      expect(deliveredErrors).toHaveLength(0);
      sandbox.close();
      expect(await h.clock.run(pending, 0)).toBeInstanceOf(
        OwnSandHandleClosedError,
      );
      expect(rtc.channels[0]!.readyState).toBe("closed");
      expect(deliveredErrors).toHaveLength(0);

      response.resolve(scriptedError);
      await h.clock.settle();
      // The scripted error reached the peer setup boundary.
      expect(deliveredErrors).toHaveLength(1);
      expect(deliveredErrors[0]).toBe(scriptedError);
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      expect(rtc.channels[0]!.readyState).toBe("closed");
      expect(rtc.frames).toHaveLength(0);
      await expect(
        h.clock.run(sandbox.run({ command: ["b"] })),
      ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
      // No extra setup attempt: one ICE lookup and one (seam) OpenSession.
      expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
      expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      expect(deliveredErrors).toHaveLength(1);
    });

    describe("from the transport selection logger", () => {
      test("the last waiter abort closes the peer and a reentrant call opens a new one", async () => {
        const controller = new AbortController();
        const reason = new Error("caller cancelled");
        let sandbox!: Sandbox;
        let replacement: ReturnType<Sandbox["run"]> | undefined;
        const { h, rtc } = p2pSetup(exiting, {
          logger: (record) => {
            if (
              record.event === LogEvent.TransportSelected &&
              !controller.signal.aborted
            ) {
              controller.abort(reason);
              replacement = sandbox.run({ command: ["replacement"] });
            }
          },
        });
        sandbox = h.client.sandbox(SANDBOX);
        const pending = sandbox.run({
          command: ["first"],
          signal: controller.signal,
        });

        await expect(h.clock.run(pending)).rejects.toBe(reason);
        expect(rtc.channels[0]!.readyState).toBe("closed");
        assert(replacement !== undefined);
        expect((await h.clock.run(replacement)).result.kind).toBe(
          ExecResultKind.Exited,
        );
        expect(
          (await h.clock.run(sandbox.run({ command: ["reuse"] }))).result.kind,
        ).toBe(ExecResultKind.Exited);
        expect(rtc.channels).toHaveLength(2);
        expect(rtc.channels[1]!.readyState).toBe("open");
        expect(h.api.callsOf("OpenSession")).toHaveLength(2);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test("an abort leaves another waiter on the shared peer", async () => {
        const controller = new AbortController();
        const reason = new Error("caller cancelled");
        const { h, rtc } = p2pSetup(exiting, {
          logger: (record) => {
            if (record.event === LogEvent.TransportSelected)
              controller.abort(reason);
          },
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const first = sandbox
          .run({ command: ["first"], signal: controller.signal })
          .catch((error: unknown) => error);
        const second = sandbox.run({ command: ["second"] });

        const [error, run] = await h.clock.run(Promise.all([first, second]));
        expect(error).toBe(reason);
        expect(run.result.kind).toBe(ExecResultKind.Exited);
        expect(rtc.channels).toHaveLength(1);
        expect(rtc.channels[0]!.readyState).toBe("open");
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test("closing the handle ends both waiters with the same closed error", async () => {
        let sandbox!: Sandbox;
        const { h, rtc } = p2pSetup(exiting, {
          logger: (record) => {
            if (record.event === LogEvent.TransportSelected) sandbox.close();
          },
        });
        sandbox = h.client.sandbox(SANDBOX);
        const first = sandbox
          .run({ command: ["first"], signal: new AbortController().signal })
          .catch((error: unknown) => error);
        const second = sandbox
          .run({ command: ["second"] })
          .catch((error: unknown) => error);

        const [error, secondError] = await h.clock.run(
          Promise.all([first, second]),
        );
        expect(error).toBeInstanceOf(OwnSandHandleClosedError);
        expect(secondError).toBe(error);
        await expect(
          h.clock.run(sandbox.run({ command: ["later"] })),
        ).rejects.toBe(error);
        expect(rtc.channels).toHaveLength(1);
        expect(rtc.channels[0]!.readyState).toBe("closed");
        expect(rtc.frames).toHaveLength(0);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test.each([
        ["closing the handle ends both waiters and starts no relay work", true],
        ["an open handle uses the relay for both waiters", false],
      ] as const)("when setup selects the relay, %s", async (_name, closes) => {
        let sandbox!: Sandbox;
        const { h, rtc } = p2pSetup(exiting, {
          logger: (record) => {
            if (
              closes &&
              record.event === LogEvent.TransportSelected &&
              record.transport === "RELAY"
            ) {
              sandbox.close();
            }
          },
        });
        const reply = Promise.withResolvers<void>();
        h.api.unary(DataPathService, "OpenSession", async () => {
          await reply.promise;
          throw new ConnectError("agent unreachable", Code.Unavailable);
        });
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        sandbox = h.client.sandbox(SANDBOX);
        const withSignal = sandbox
          .run({ command: ["a"], signal: new AbortController().signal })
          .catch((error: unknown) => error);
        const withoutSignal = sandbox
          .run({ command: ["b"] })
          .catch((error: unknown) => error);
        // Both callers wait for the same setup before OpenSession fails.
        await h.clock.advance(1_000);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        reply.resolve();

        const results = await h.clock.run(
          Promise.all([withSignal, withoutSignal]),
        );
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(rtc.connections).toHaveLength(1);
        expect(rtc.closedConnections).toBe(1);
        expect(rtc.frames).toHaveLength(0);
        if (closes) {
          expect(results[0]).toBeInstanceOf(OwnSandHandleClosedError);
          expect(results[1]).toBe(results[0]);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
          expect(h.api.callsOf("Exec")).toHaveLength(0);
        } else {
          for (const result of results) {
            expect(result).toMatchObject({
              result: { kind: ExecResultKind.Exited },
            });
          }
          expect(h.api.callsOf("Exec")).toHaveLength(2);
        }
      });
    });

    describe("from the access token callback of the first request", () => {
      const TOKEN = "osk_test_0123456789abcdef";

      test("a synchronous abort ends with the exact reason even if the token never resolves", async () => {
        const reason = new Error("caller cancelled");
        const controller = new AbortController();
        let release!: (token: string) => void;
        const { h, rtc } = p2pSetup(exiting, {
          accessToken: () => {
            controller.abort(reason);
            return new Promise<string>((resolve) => (release = resolve));
          },
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const pending = sandbox
          .run({ command: ["a"], signal: controller.signal })
          .catch((e) => e);
        // The abort is prompt: no timer and no token is needed.
        expect(await h.clock.run(pending)).toBe(reason);
        // A token that arrives after the abort starts no RPC.
        release(TOKEN);
        await h.clock.settle();
        expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
        expect(h.api.callsOf("OpenSession")).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(rtc.connections).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      });

      test("the last waiter that aborts cancels the setup and a later caller starts a fresh one", async () => {
        const controller = new AbortController();
        let calls = 0;
        const { h } = p2pSetup(exiting, {
          accessToken: () => {
            if (calls++ === 0) {
              controller.abort(new Error("first caller cancelled"));
              return new Promise<string>(() => {});
            }
            return TOKEN;
          },
        });
        const sandbox = h.client.sandbox(SANDBOX);
        await h.clock.run(
          sandbox
            .run({ command: ["a"], signal: controller.signal })
            .catch((e) => e),
        );
        expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
        const run = await h.clock.run(sandbox.run({ command: ["b"] }));
        expect(run.result.kind).toBe(ExecResultKind.Exited);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test("an abort of one of two callers that share the setup leaves the other served", async () => {
        const controller = new AbortController();
        const reason = new Error("first caller cancelled");
        let release!: (token: string) => void;
        let calls = 0;
        const { h } = p2pSetup(exiting, {
          // Only the first request waits for its token; later requests of the
          // shared setup get one at once.
          accessToken: () =>
            calls++ === 0 ? new Promise<string>((r) => (release = r)) : TOKEN,
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const first = sandbox
          .run({ command: ["a"], signal: controller.signal })
          .catch((e) => e);
        const second = sandbox.run({ command: ["b"] });
        await h.clock.settle();
        controller.abort(reason);
        expect(await h.clock.run(first)).toBe(reason);
        release(TOKEN);
        const run = await h.clock.run(second);
        expect(run.result.kind).toBe(ExecResultKind.Exited);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(1);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      });

      test("a synchronous close aborts the setup and ends with the closed error", async () => {
        let sandbox!: Sandbox;
        let release!: (token: string) => void;
        let calls = 0;
        const { h, rtc } = p2pSetup(exiting, {
          accessToken: () => {
            calls++;
            sandbox.close();
            return new Promise<string>((resolve) => (release = resolve));
          },
        });
        sandbox = h.client.sandbox(SANDBOX);
        const withSignal = sandbox
          .run({ command: ["a"], signal: new AbortController().signal })
          .catch((e) => e);
        const error = await h.clock.run(withSignal);
        expect(error).toBeInstanceOf(OwnSandHandleClosedError);
        // A late token starts no RPC and no relay fallback follows.
        release(TOKEN);
        await h.clock.settle();
        expect(calls).toBe(1);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
        expect(h.api.callsOf("OpenSession")).toHaveLength(0);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(rtc.connections).toHaveLength(0);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
        // A later peer operation rejects before GetIceServers.
        await expect(
          h.clock.run(sandbox.run({ command: ["b"] })),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        expect(calls).toBe(1);
        expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
      });

      test("a synchronous close ends a caller without a signal too", async () => {
        let sandbox!: Sandbox;
        const { h } = p2pSetup(exiting, {
          accessToken: () => {
            sandbox.close();
            return new Promise<string>(() => {});
          },
        });
        sandbox = h.client.sandbox(SANDBOX);
        await expect(
          h.clock.run(sandbox.run({ command: ["a"] })),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });
    });

    test("close is idempotent and a closed handle rejects before GetIceServers", async () => {
      const { h, rtc } = p2pSetup(exiting);
      const sandbox = h.client.sandbox(SANDBOX);
      // No session was ever opened.
      sandbox.close();
      sandbox.close();
      await expect(
        h.clock.run(sandbox.run({ command: ["a"] })),
      ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
      expect(h.api.callsOf("GetIceServers")).toHaveLength(0);
      expect(rtc.connections).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      sandbox.close();
    });

    test("a close after the session opened closes it and rejects later operations", async () => {
      const { h, rtc } = p2pSetup(exiting);
      const sandbox = h.client.sandbox(SANDBOX);
      await h.clock.run(sandbox.run({ command: ["a"] }));
      sandbox.close();
      sandbox.close();
      expect(rtc.channels[0]!.readyState).toBe("closed");
      await expect(
        h.clock.run(sandbox.run({ command: ["b"] })),
      ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
      expect(rtc.connections).toHaveLength(1);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
    });

    test("a closed relay-only handle keeps serving", async () => {
      for (const options of [
        { transport: DataPathTransport.RELAY },
        // A WebRTC-less client uses the relay too.
        undefined,
      ]) {
        const h =
          options === undefined ? setup() : p2pSetup(() => {}, options).h;
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        const sandbox = h.client.sandbox(SANDBOX);
        sandbox.close();
        const result = await h.clock.run(
          sandbox.exec({ command: ["x"] }).wait(),
        );
        expect(result.kind).toBe(ExecResultKind.Exited);
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        expect(h.api.callsOf("OpenSession")).toHaveLength(0);
      }
    });

    describe("closing a peer exec with queued events", () => {
      const command = ["x"];
      const execId = "0192f4b6-8000-7000-8000-000000000001";

      function bufferedAgent(offset = 0): FakeAgent {
        return (frame, peer) => {
          if (
            frame.kind !== DataFrameKind.EXEC_REQUEST &&
            frame.kind !== DataFrameKind.EXEC_ATTACH_REQUEST
          ) {
            return;
          }
          execEvent(peer, frame.streamId, ev.started());
          execEvent(peer, frame.streamId, ev.stdout(offset, "x"));
          execEvent(peer, frame.streamId, ev.exited(0));
        };
      }

      for (const [route, transport] of [
        ["automatic", undefined],
        ["forced peer", DataPathTransport.PEER_TO_PEER],
      ] as const) {
        for (const operation of ["exec", "attachExec"] as const) {
          test(`${route} ${operation} rejects the next read and wait after close`, async () => {
            const { h } = p2pSetup(bufferedAgent(), { transport });
            const sandbox = h.client.sandbox(SANDBOX);
            const handle =
              operation === "exec"
                ? sandbox.exec({ command })
                : sandbox.attachExec(execId);
            const events = handle[Symbol.asyncIterator]();
            expect((await h.clock.run(events.next())).value).toMatchObject({
              type: ExecEventType.Started,
            });
            await h.clock.settle();

            sandbox.close();

            await expect(h.clock.run(events.next())).rejects.toBeInstanceOf(
              OwnSandHandleClosedError,
            );
            await expect(h.clock.run(handle.wait())).rejects.toBeInstanceOf(
              OwnSandHandleClosedError,
            );
            expect(handle.transport).toBe(DataPathTransport.PEER_TO_PEER);
            expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
          });
        }
      }

      test("an open peer exec delivers the same output and exit result", async () => {
        const { h } = p2pSetup(bufferedAgent());
        const result = await h.clock.run(
          h.client.sandbox(SANDBOX).run({ command }),
        );
        expect(text(result.stdout)).toBe("x");
        expect(result.result).toMatchObject({
          kind: ExecResultKind.Exited,
          exitCode: 0n,
        });
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test("wait rejects after a successful delete with output and exit queued", async () => {
        const { h } = p2pSetup(bufferedAgent());
        h.api.unary(SandboxService, "DeleteSandbox", (req) => ({
          sandbox: { sandboxId: req.sandboxId },
        }));
        const sandbox = h.client.sandbox(SANDBOX);
        const handle = sandbox.exec({ command });
        const events = handle[Symbol.asyncIterator]();
        await h.clock.run(events.next());
        await h.clock.run(sandbox.delete());

        await expect(h.clock.run(handle.wait())).rejects.toBeInstanceOf(
          OwnSandHandleClosedError,
        );
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test.each(["before", "after"] as const)(
        "a close %s reading Started suppresses events from a retired session",
        async (readStarted) => {
          const { h, rtc } = p2pSetup(bufferedAgent());
          const sandbox = h.client.sandbox(SANDBOX);
          const handle = sandbox.exec({ command });
          const events = handle[Symbol.asyncIterator]();
          if (readStarted === "after") {
            expect((await h.clock.run(events.next())).value).toMatchObject({
              type: ExecEventType.Started,
            });
          }
          await h.clock.advance(1_000);
          expect(rtc.frames).toHaveLength(1);
          rtc.peers[0]!.endSession(SessionEndReason.EXPIRED);
          await h.clock.settle();
          await h.clock.run(sandbox.exec({ command }).wait());
          expect(h.api.callsOf("OpenSession")).toHaveLength(2);

          sandbox.close();

          await expect(h.clock.run(events.next())).rejects.toBeInstanceOf(
            OwnSandHandleClosedError,
          );
          await expect(h.clock.run(handle.wait())).rejects.toBeInstanceOf(
            OwnSandHandleClosedError,
          );
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        },
      );

      test("a close suppresses a chunk retained across an output-gap event", async () => {
        const { h } = p2pSetup(bufferedAgent(4));
        const sandbox = h.client.sandbox(SANDBOX);
        const handle = sandbox.exec({ command });
        const events = handle[Symbol.asyncIterator]();
        await h.clock.run(events.next());
        expect((await h.clock.run(events.next())).value).toMatchObject({
          type: ExecEventType.OutputTruncated,
        });

        sandbox.close();

        await expect(h.clock.run(events.next())).rejects.toBeInstanceOf(
          OwnSandHandleClosedError,
        );
        await expect(h.clock.run(handle.wait())).rejects.toBeInstanceOf(
          OwnSandHandleClosedError,
        );
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      test("the caller abort reason takes precedence over closure", async () => {
        const { h } = p2pSetup(bufferedAgent());
        const sandbox = h.client.sandbox(SANDBOX);
        const caller = new AbortController();
        const handle = sandbox.attachExec(execId, {
          signal: caller.signal,
        });
        const events = handle[Symbol.asyncIterator]();
        await h.clock.run(events.next());
        await h.clock.settle();

        sandbox.close();
        caller.abort(null);

        await expect(h.clock.run(events.next())).rejects.toBe(null);
        await expect(h.clock.run(handle.wait())).rejects.toBe(null);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
      });

      describe("a closure that a never-read exec cached before the caller aborts", () => {
        /** Accepts the request and sends nothing, so the first read stays pending. */
        const silent: FakeAgent = () => {};
        const reason = new Error("caller gave up");

        for (const read of ["next", "wait"] as const) {
          test(`${read} rejects with the abort reason of the caller`, async () => {
            const { h } = p2pSetup(silent);
            const sandbox = h.client.sandbox(SANDBOX);
            const caller = new AbortController();
            const handle = sandbox.exec({ command, signal: caller.signal });
            await h.clock.advance(1_000);

            sandbox.close();
            await h.clock.settle();
            caller.abort(reason);

            const pending: Promise<unknown> =
              read === "next"
                ? handle[Symbol.asyncIterator]().next()
                : handle.wait();
            await expect(h.clock.run(pending)).rejects.toBe(reason);
            // The failure is terminal: a later wait reports the same reason.
            await expect(h.clock.run(handle.wait())).rejects.toBe(reason);
            expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
          });

          test(`${read} still rejects with the closure when the caller stays silent`, async () => {
            const { h } = p2pSetup(silent);
            const sandbox = h.client.sandbox(SANDBOX);
            const caller = new AbortController();
            const handle = sandbox.exec({ command, signal: caller.signal });
            await h.clock.advance(1_000);

            sandbox.close();
            await h.clock.settle();

            const pending: Promise<unknown> =
              read === "next"
                ? handle[Symbol.asyncIterator]().next()
                : handle.wait();
            await expect(h.clock.run(pending)).rejects.toBeInstanceOf(
              OwnSandHandleClosedError,
            );
          });
        }
      });

      test("a channel failure on an open handle drains output before recovering", async () => {
        const { h, rtc } = p2pSetup((frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            execEvent(peer, frame.streamId, ev.started());
            execEvent(peer, frame.streamId, ev.stdout(0, "x"));
          }
        });
        h.api.stream(RelayService, "AttachExec", function* (req) {
          expect(req.stdoutOffset).toBe(1n);
          yield attachMsg(ev.accepted());
          yield attachMsg(ev.exited(0));
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const handle = sandbox.exec({ command });
        const events = handle[Symbol.asyncIterator]();
        await h.clock.run(events.next());
        await h.clock.settle();

        rtc.peers[0]!.fail();

        expect((await h.clock.run(events.next())).value).toMatchObject({
          type: ExecEventType.Stdout,
          data: new TextEncoder().encode("x"),
        });
        expect(await h.clock.run(handle.wait())).toMatchObject({
          kind: ExecResultKind.Exited,
          exitCode: 0n,
        });
        expect(handle.transport).toBe(DataPathTransport.RELAY);
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
        expect(h.api.callsOf("AttachExec")).toHaveLength(1);
      });
    });

    describe("an operation in flight at the close", () => {
      /** Accepts every request and never finishes it. */
      const hanging: FakeAgent = (frame, peer) => {
        if (frame.kind === DataFrameKind.EXEC_REQUEST) {
          execEvent(peer, frame.streamId, ev.started());
        }
        if (frame.payload.case === "fileReadRequest") {
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: {
              case: "fileReadEvent",
              value: {
                event: {
                  case: "chunk",
                  value: { offset: 0n, data: new TextEncoder().encode("hi") },
                },
              },
            },
          });
        }
        if (
          frame.payload.case === "fileWriteChunk" &&
          frame.payload.value.offset === 0n
        ) {
          // Acknowledge the first chunk and leave the second awaiting a result.
          const req = frame.payload.value;
          peer.send({
            streamId: frame.streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_WRITE_RESULT,
            payload: {
              case: "fileWriteResult",
              value: {
                writeId: req.writeId,
                offset: req.offset,
                length: BigInt(req.data.length),
                finished: false,
                sizeBytes: 0n,
              },
            },
          });
        }
      };

      const operations: Record<string, (sandbox: Sandbox) => Promise<unknown>> =
        {
          exec: (sandbox) => sandbox.exec({ command: ["x"] }).wait(),
          readFile: async (sandbox) => {
            for await (const chunk of sandbox.readFile("/a")) {
              void chunk;
            }
          },
          writeFile: (sandbox) =>
            // Two chunks: the agent answers the first and the close arrives
            // while the second is in flight.
            sandbox.writeFile("/a", new Uint8Array((1 << 20) + 1).fill(7)),
        };

      /** Fails the test when a later operation reaches the relay. */
      function expectNoRelay(h: ReturnType<typeof p2pSetup>["h"]) {
        expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        expect(h.api.callsOf("Exec")).toHaveLength(0);
        expect(h.api.callsOf("AttachExec")).toHaveLength(0);
        expect(h.api.callsOf("ReadFile")).toHaveLength(0);
        expect(h.api.callsOf("WriteFile")).toHaveLength(0);
      }

      describe("queued peer file results", () => {
        function readEvent(
          peer: FakeAgentPeer,
          streamId: bigint,
          event: MessageInitShape<typeof FileReadEventSchema>["event"],
        ) {
          peer.send({
            streamId,
            sandboxId: SANDBOX,
            kind: DataFrameKind.FILE_READ_EVENT,
            payload: { case: "fileReadEvent", value: { event } },
          });
        }

        test.each([
          { cancel: true, outcome: "rejects an aborted read" },
          { cancel: false, outcome: "drains queued chunks for a live read" },
        ])("session end $outcome", async ({ cancel }) => {
          const offsets: bigint[] = [];
          const { h, rtc } = p2pSetup((frame, peer) => {
            if (frame.payload.case !== "fileReadRequest") return;
            const { offset } = frame.payload.value;
            offsets.push(offset);
            if (offset === 0n) {
              readEvent(peer, frame.streamId, {
                case: "chunk",
                value: { offset: 0n, data: Uint8Array.of(1) },
              });
              readEvent(peer, frame.streamId, {
                case: "chunk",
                value: { offset: 1n, data: Uint8Array.of(2) },
              });
            } else {
              readEvent(peer, frame.streamId, {
                case: "end",
                value: { sizeBytes: 2n },
              });
            }
          });
          const controller = new AbortController();
          const iterator = h.client
            .sandbox(SANDBOX)
            .readFile("/file", { signal: controller.signal })
            [Symbol.asyncIterator]();
          await expect(h.clock.run(iterator.next())).resolves.toEqual({
            done: false,
            value: Uint8Array.of(1),
          });

          // The second chunk arrives while the iterator is suspended.
          await h.clock.settle();
          rtc.peers[0]!.endSession(SessionEndReason.EXPIRED);
          await h.clock.settle();
          expect(rtc.closedConnections).toBe(1);

          if (cancel) {
            const reason = new Error("caller cancelled");
            controller.abort(reason);
            await expect(h.clock.run(iterator.next())).rejects.toBe(reason);
          } else {
            await expect(h.clock.run(iterator.next())).resolves.toEqual({
              done: false,
              value: Uint8Array.of(2),
            });
            expect(offsets).toEqual([0n]);
          }
          await expect(h.clock.run(iterator.next())).resolves.toEqual({
            done: true,
            value: cancel ? undefined : 2n,
          });
          expect(offsets).toEqual(cancel ? [0n] : [0n, 2n]);
          expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
        });

        for (const close of ["close", "delete"] as const) {
          for (const queueChunk of [false, true]) {
            test(`read rejects a queued ${queueChunk ? "chunk" : "end"} after ${close}`, async () => {
              const { h } = p2pSetup(
                (frame, peer) => {
                  if (frame.payload.case !== "fileReadRequest") return;
                  readEvent(peer, frame.streamId, {
                    case: "chunk",
                    value: { offset: 0n, data: Uint8Array.of(1) },
                  });
                  if (queueChunk) {
                    readEvent(peer, frame.streamId, {
                      case: "chunk",
                      value: { offset: 1n, data: Uint8Array.of(2) },
                    });
                  }
                  readEvent(peer, frame.streamId, {
                    case: "end",
                    value: { sizeBytes: queueChunk ? 2n : 1n },
                  });
                },
                {
                  transport:
                    close === "delete"
                      ? DataPathTransport.PEER_TO_PEER
                      : undefined,
                },
              );
              h.api.unary(SandboxService, "DeleteSandbox", (req) => ({
                sandbox: { sandboxId: req.sandboxId },
              }));
              const sandbox = h.client.sandbox(SANDBOX);
              const read = sandbox.readFile("/a")[Symbol.asyncIterator]();
              expect(await h.clock.run(read.next())).toEqual({
                value: Uint8Array.of(1),
                done: false,
              });
              await h.clock.settle();

              if (close === "close") {
                sandbox.close();
              } else {
                await h.clock.run(sandbox.delete());
              }

              await expect(read.next()).rejects.toBeInstanceOf(
                OwnSandHandleClosedError,
              );
              expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
              expectNoRelay(h);
            });
          }
        }

        for (const cancel of [false, true]) {
          test(`readFileBytes discards a queued end on ${cancel ? "caller abort and close" : "close"}`, async () => {
            const caller = new AbortController();
            const reason = new Error("caller cancelled");
            const { h } = p2pSetup((frame, peer) => {
              if (frame.payload.case !== "fileReadRequest") return;
              readEvent(peer, frame.streamId, {
                case: "chunk",
                value: { offset: 0n, data: Uint8Array.of(1) },
              });
              readEvent(peer, frame.streamId, {
                case: "end",
                value: { sizeBytes: 1n },
              });
              // The fake delivers the frames in microtasks before this close.
              queueMicrotask(() => {
                sandbox.close();
                if (cancel) caller.abort(reason);
              });
            });
            const sandbox = h.client.sandbox(SANDBOX);
            const observed = expect(
              h.clock.run(
                sandbox.readFileBytes("/a", { signal: caller.signal }),
              ),
            ).rejects;
            if (cancel) {
              await observed.toBe(reason);
            } else {
              await observed.toBeInstanceOf(OwnSandHandleClosedError);
            }
            expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
            expectNoRelay(h);
          });
        }

        for (const action of ["close", "delete", "cancel", "open"] as const) {
          test(`write sees a queued final acknowledgement with action ${action}`, async () => {
            const caller = new AbortController();
            const reason = new Error("caller cancelled");
            const deletion = Promise.withResolvers<DeleteSandboxResponse>();
            const { h } = p2pSetup(
              (frame, peer) => {
                if (frame.payload.case !== "fileWriteChunk") return;
                const req = frame.payload.value;
                peer.send({
                  streamId: frame.streamId,
                  sandboxId: SANDBOX,
                  kind: DataFrameKind.FILE_WRITE_RESULT,
                  payload: {
                    case: "fileWriteResult",
                    value: {
                      writeId: req.writeId,
                      offset: req.offset,
                      length: BigInt(req.data.length),
                      finished: true,
                      sizeBytes: req.finish!.sizeBytes,
                    },
                  },
                });
                if (action === "delete") {
                  deletion.resolve(
                    create(DeleteSandboxResponseSchema, {
                      sandbox: { sandboxId: SANDBOX },
                    }),
                  );
                } else if (action !== "open") {
                  queueMicrotask(() => {
                    sandbox.close();
                    if (action === "cancel") caller.abort(reason);
                  });
                }
              },
              {
                transport:
                  action === "delete"
                    ? DataPathTransport.PEER_TO_PEER
                    : undefined,
              },
            );
            const sandbox = h.client.sandbox(SANDBOX);
            let deleted: Promise<unknown> | undefined;
            if (action === "delete") {
              rs.spyOn(h.client.sandboxes, "deleteSandbox").mockReturnValue(
                deletion.promise,
              );
              // Make the successful RPC continuation ready just after the
              // fake data channel has delivered the acknowledgement.
              deleted = sandbox.delete();
            }
            const write = h.clock.run(
              sandbox.writeFile("/a", "x", { signal: caller.signal }),
            );
            if (action === "open") {
              expect(await write).toMatchObject({ sizeBytes: 1n });
            } else if (action === "cancel") {
              await expect(write).rejects.toBe(reason);
            } else {
              await expect(write).rejects.toBeInstanceOf(
                OwnSandHandleClosedError,
              );
            }
            await deleted;
            expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
            expectNoRelay(h);
          });
        }
      });

      async function expectLaterOperationsRejected(sandbox: Sandbox) {
        const { h } = current!;
        await expect(
          h.clock.run(sandbox.run({ command: ["y"] })),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        await expect(
          h.clock.run(sandbox.exec({ command: ["y"] }).wait()),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        await expect(
          h.clock.run(sandbox.readFileBytes("/b")),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        await expect(
          h.clock.run(sandbox.writeFile("/b", "x")),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
        expect(h.api.callsOf("OpenSession")).toHaveLength(1);
        expectNoRelay(h);
      }

      test("a closed peer handle rejects before acquiring the write source", async () => {
        const { h, rtc } = p2pSetup(hanging, {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const sandbox = h.client.sandbox(SANDBOX);
        let acquisitions = 0;
        const source = {
          [Symbol.asyncIterator]() {
            acquisitions++;
            return {
              next: () => new Promise<IteratorResult<Uint8Array>>(() => {}),
            };
          },
        };
        sandbox.close();
        const reason = new Error("caller aborted");
        await expect(
          sandbox.writeFile("/a", source, {
            signal: AbortSignal.abort(reason),
          }),
        ).rejects.toBe(reason);
        await expect(
          h.clock.run(sandbox.writeFile("/a", source), 0),
        ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
        expect(acquisitions).toBe(0);
        expect(rtc.connections).toHaveLength(0);
        expect(h.api.calls).toHaveLength(0);
      });

      test("close cancels a pending stream read and releases the reader lock", async () => {
        const { h, rtc } = p2pSetup(hanging);
        const sandbox = h.client.sandbox(SANDBOX);
        const reading = Promise.withResolvers<void>();
        let cancellation: unknown;
        const stream = new ReadableStream<Uint8Array>(
          {
            pull() {
              reading.resolve();
              return new Promise(() => {});
            },
            cancel(reason) {
              cancellation = reason;
              return new Promise(() => {});
            },
          },
          { highWaterMark: 0 },
        );
        const write = sandbox.writeFile("/a", stream).catch((error) => error);
        await h.clock.run(reading.promise, 0);
        expect(stream.locked).toBe(true);
        sandbox.close();
        const error = await h.clock.run(write, 0);
        expect(error).toBeInstanceOf(OwnSandHandleClosedError);
        expect(cancellation).toBe(error);
        expect(stream.locked).toBe(false);
        expect(rtc.connections).toHaveLength(0);
        expect(h.api.calls).toHaveLength(0);
      });

      for (const close of ["close", "delete"] as const) {
        test(`${close} releases a pending iterator after a peer write acknowledgement`, async () => {
          // Hold the acknowledgement of the first chunk so that the test
          // controls when the SDK may read ahead from the source.
          const firstChunk = Promise.withResolvers<void>();
          let releaseAck: (() => void) | undefined;
          const { h, rtc } = p2pSetup((frame, peer) => {
            if (
              frame.payload.case === "fileWriteChunk" &&
              frame.payload.value.offset === 0n
            ) {
              releaseAck = () => hanging(frame, peer);
              firstChunk.resolve();
              return;
            }
            hanging(frame, peer);
          });
          h.api.unary(SandboxService, "DeleteSandbox", (request) => ({
            sandbox: { sandboxId: request.sandboxId },
          }));
          const sandbox = h.client.sandbox(SANDBOX);
          const reading = Promise.withResolvers<void>();
          let reads = 0;
          let returns = 0;
          const source: AsyncIterable<Uint8Array> = {
            [Symbol.asyncIterator]() {
              return {
                async next() {
                  if (++reads === 1) {
                    // Lookahead allows the first chunk to be sent without finish.
                    return { done: false, value: new Uint8Array(2 << 20) };
                  }
                  reading.resolve();
                  return new Promise<IteratorResult<Uint8Array>>(() => {});
                },
                return() {
                  returns++;
                  return new Promise<IteratorResult<Uint8Array>>(() => {});
                },
              };
            },
          };
          const write = sandbox.writeFile("/a", source).catch((error) => error);
          await h.clock.run(firstChunk.promise);
          await h.clock.settle();
          // The first chunk is sent but not acknowledged: no read-ahead yet.
          expect(reads).toBe(1);
          expect(releaseAck).toBeDefined();
          releaseAck!();
          await h.clock.run(reading.promise);
          expect(reads).toBe(2);
          if (close === "close") {
            sandbox.close();
          } else {
            await h.clock.run(sandbox.delete());
          }
          expect(await h.clock.run(write, 0)).toBeInstanceOf(
            OwnSandHandleClosedError,
          );
          expect(returns).toBe(1);
          const writes = rtc.frames.flatMap(({ payload }) =>
            payload.case === "fileWriteChunk" ? [payload.value] : [],
          );
          expect(writes.map((chunk) => chunk.offset)).toEqual([0n]);
          expect(writes[0]?.finish).toBeUndefined();
          expectNoRelay(h);
        });
      }

      for (const forced of [true, false]) {
        test(`a pending source completes after close with ${forced ? "forced" : "automatic"} relay`, async () => {
          const { h } = p2pSetup((_frame, peer) => peer.fail(), {
            transport: forced ? DataPathTransport.RELAY : undefined,
          });
          h.api.unary(RelayService, "WriteFile", (request) => ({
            writeId: request.writeId,
            offset: request.offset,
            length: BigInt(request.data.length),
            finished: request.finish !== undefined,
            sizeBytes: request.finish?.sizeBytes ?? 0n,
          }));
          const sandbox = h.client.sandbox(SANDBOX);
          const reading = Promise.withResolvers<void>();
          const release = Promise.withResolvers<void>();
          const stream = new ReadableStream<Uint8Array>(
            {
              async pull(controller) {
                reading.resolve();
                await release.promise;
                controller.enqueue(Uint8Array.of(7));
                controller.close();
              },
            },
            { highWaterMark: 0 },
          );
          const write = sandbox.writeFile("/a", stream).catch((error) => error);
          await h.clock.run(reading.promise, 0);
          if (!forced) {
            expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
            await h.clock.run(sandbox.writeFile("/other", "fallback"));
          }
          expect(sandbox.transport).toBe(DataPathTransport.RELAY);
          sandbox.close();
          release.resolve();
          expect(await h.clock.run(write)).toMatchObject({ sizeBytes: 1n });
          expect(stream.locked).toBe(false);
          expect(h.api.callsOf("OpenSession")).toHaveLength(forced ? 0 : 1);
          expect(h.api.callsOf("WriteFile")).toHaveLength(forced ? 1 : 2);
        });
      }

      let current: ReturnType<typeof p2pSetup> | undefined;

      for (const name of Object.keys(operations)) {
        for (const close of ["close", "delete"] as const) {
          test(`${name} ends with the closed error after ${close}, without a relay fall back`, async () => {
            current = p2pSetup(hanging);
            const { h, rtc } = current;
            h.api.unary(SandboxService, "DeleteSandbox", (req) => ({
              sandbox: { sandboxId: req.sandboxId },
            }));
            const sandbox = h.client.sandbox(SANDBOX);
            const pending = operations[name]!(sandbox).catch((e) => e);
            await h.clock.advance(1_000);
            if (name === "writeFile") {
              const chunks = rtc.frames.flatMap(({ payload }) =>
                payload.case === "fileWriteChunk" ? [payload.value] : [],
              );
              expect(chunks.map((chunk) => chunk.offset)).toEqual([
                0n,
                1_048_576n,
              ]);
              expect(chunks[1]!.writeId).toBe(chunks[0]!.writeId);
            } else {
              expect(rtc.frames.length).toBeGreaterThan(0);
            }
            if (close === "close") {
              sandbox.close();
            } else {
              await h.clock.run(sandbox.delete());
            }
            const error = await h.clock.run(pending);
            expect(error).toBeInstanceOf(OwnSandHandleClosedError);
            expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
            expectNoRelay(h);
            await expectLaterOperationsRejected(sandbox);
          });
        }
      }

      test("a forced PEER_TO_PEER handle ends with the closed error, not a data path error", async () => {
        current = p2pSetup(hanging, {
          transport: DataPathTransport.PEER_TO_PEER,
        });
        const { h, rtc } = current;
        const sandbox = h.client.sandbox(SANDBOX);
        const pending = sandbox
          .exec({ command: ["x"] })
          .wait()
          .catch((e) => e);
        await h.clock.advance(1_000);
        expect(rtc.frames).toHaveLength(1);
        sandbox.close();
        const error = await h.clock.run(pending);
        expect(error).toBeInstanceOf(OwnSandHandleClosedError);
        expect(error).not.toBeInstanceOf(DataPathError);
        await expectLaterOperationsRejected(sandbox);
      });

      test("a channel failure on an open handle still moves it to the relay", async () => {
        const { h, rtc } = p2pSetup((frame, peer) => {
          if (frame.kind === DataFrameKind.EXEC_REQUEST) {
            execEvent(peer, frame.streamId, ev.started());
            queueMicrotask(() => queueMicrotask(() => peer.fail()));
          }
        });
        h.api.stream(RelayService, "AttachExec", function* () {
          yield attachMsg(ev.accepted());
          yield attachMsg(ev.started());
          yield attachMsg(ev.exited(0));
        });
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        const sandbox = h.client.sandbox(SANDBOX);
        const result = await h.clock.run(
          sandbox.exec({ command: ["x"] }).wait(),
        );
        expect(result.kind).toBe(ExecResultKind.Exited);
        expect(sandbox.transport).toBe(DataPathTransport.RELAY);
        expect(rtc.channels[0]!.readyState).toBe("closed");
        expect(h.api.callsOf("AttachExec")).toHaveLength(1);
        // The relay handle keeps serving after a later close.
        sandbox.close();
        const again = await h.clock.run(
          sandbox.exec({ command: ["y"] }).wait(),
        );
        expect(again.kind).toBe(ExecResultKind.Exited);
      });
    });

    test("delete closes the handle only after DeleteSandbox succeeded", async () => {
      const { h, rtc } = p2pSetup(exiting);
      let fail = true;
      h.api.unary(SandboxService, "DeleteSandbox", (req) => {
        if (fail) {
          throw new ConnectError("busy", Code.Unavailable);
        }
        return { sandbox: { sandboxId: req.sandboxId } };
      });
      const sandbox = h.client.sandbox(SANDBOX);
      await h.clock.run(sandbox.run({ command: ["a"] }));
      await expect(h.clock.run(sandbox.delete())).rejects.toBeInstanceOf(
        ConnectError,
      );
      // The failed delete left the handle and its session usable.
      expect(rtc.channels[0]!.readyState).not.toBe("closed");
      await h.clock.run(sandbox.run({ command: ["b"] }));
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      fail = false;
      await h.clock.run(sandbox.delete());
      expect(rtc.channels[0]!.readyState).toBe("closed");
      await expect(
        h.clock.run(sandbox.run({ command: ["c"] })),
      ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
    });

    test("an acknowledged delete closes the handle even when the caller canceled", async () => {
      const reason = new Error("caller gave up");
      const abort = new AbortController();
      const { h, rtc } = p2pSetup(exiting, {
        logger: (record) => {
          if (record.rpc?.endsWith("/DeleteSandbox")) {
            abort.abort(reason);
          }
        },
      });
      h.api.unary(SandboxService, "DeleteSandbox", (req) => ({
        sandbox: { sandboxId: req.sandboxId },
      }));
      const sandbox = h.client.sandbox(SANDBOX);
      await h.clock.run(sandbox.run({ command: ["a"] }));
      await expect(h.clock.run(sandbox.delete(abort.signal))).rejects.toBe(
        reason,
      );
      expect(rtc.channels[0]!.readyState).toBe("closed");
      await expect(
        h.clock.run(sandbox.run({ command: ["b"] })),
      ).rejects.toBeInstanceOf(OwnSandHandleClosedError);
    });
  });

  describe("write_id allocation while the peer setup is slow", () => {
    // The agent admits an operation ID only while its UUID v7 timestamp is at
    // most 15 minutes old, so a write_id that exists before a slow peer setup
    // ends is rejected as expired when the first request is sent.
    const ID_WINDOW_MS = 15 * 60_000;
    const SLOW_SETUP_MS = ID_WINDOW_MS + 60_000;

    const ageOf = (h: Harness, writeId: string) =>
      h.clock.wallNow() - uuidV7TimestampMs(writeId);

    /** A peer agent that records the write_id age of each chunk it gets. */
    function ackingAgent(h: () => Harness, ages: number[], ids: string[]) {
      return (frame: DataFrame, peer: FakeAgentPeer) => {
        if (frame.payload.case !== "fileWriteChunk") return;
        const req = frame.payload.value;
        ids.push(req.writeId);
        ages.push(ageOf(h(), req.writeId));
        peer.send({
          streamId: frame.streamId,
          sandboxId: SANDBOX,
          kind: DataFrameKind.FILE_WRITE_RESULT,
          payload: {
            case: "fileWriteResult",
            value: {
              writeId: req.writeId,
              offset: req.offset,
              length: BigInt(req.data.length),
              finished: req.finish !== undefined,
              sizeBytes: req.finish?.sizeBytes ?? 0n,
            },
          },
        });
      };
    }

    test("sends the first peer write with a fresh write_id after a 15 minute setup", async () => {
      const ages: number[] = [];
      const ids: string[] = [];
      let harness: Harness | undefined;
      const { h, rtc } = p2pSetup(
        ackingAgent(() => harness!, ages, ids),
        { openSessionMs: SLOW_SETUP_MS },
      );
      harness = h;
      const sandbox = h.client.sandbox(SANDBOX);
      const result = await h.clock.run(sandbox.writeFile("/f", "hello"));
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
      expect(h.clock.now()).toBeGreaterThanOrEqual(SLOW_SETUP_MS);
      expect(ids).toHaveLength(1);
      expect(ages[0]).toBeLessThan(1000);
      expect(result.writeId).toBe(ids[0]);
      expect(result.sizeBytes).toBe(5n);
      expect(rtc.frames).toHaveLength(1);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });

    test("binds the relay grant to the fresh write_id after a delayed setup failure", async () => {
      const { h } = p2pSetup(() => {}, {
        neverOpen: true,
        openSessionMs: SLOW_SETUP_MS,
      });
      h.api.unary(RelayService, "WriteFile", (req) => {
        if (ageOf(h, req.writeId) >= ID_WINDOW_MS) {
          throw ownsandError(Code.NotFound, "the operation ID has expired");
        }
        return {
          writeId: req.writeId,
          offset: req.offset,
          length: BigInt(req.data.length),
          finished: req.finish !== undefined,
          sizeBytes: req.finish?.sizeBytes ?? 0n,
        };
      });
      const sandbox = h.client.sandbox(SANDBOX);
      const result = await h.clock.run(sandbox.writeFile("/f", "hello"));
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      const writes = h.api.callsOf("WriteFile").map((c) => c.request as any);
      const auths = h.api
        .callsOf("AuthorizeRelay")
        .map((c) => c.request as any);
      expect(writes).toHaveLength(1);
      expect(ageOf(h, writes[0].writeId)).toBeLessThan(1000);
      expect(auths).toHaveLength(1);
      expect(auths[0].operationKind).toBe(RelayOperationKind.WRITE_FILE);
      expect(auths[0].operationId).toBe(writes[0].writeId);
      expect(Buffer.from(auths[0].requestDigest)).toEqual(
        Buffer.from(requestDigest(writeFileBinding(writes[0]))),
      );
      expect(result.writeId).toBe(writes[0].writeId);
    });

    test("reuses the relay selection of a sandbox that is not running for the first write", async () => {
      // `failed_precondition` is not cached as a relay selection, so a second
      // selection before the first send would call OpenSession again.
      const { h } = p2pSetup(() => {});
      h.api.unary(DataPathService, "OpenSession", () => {
        throw new ConnectError(
          "sandbox is not running",
          Code.FailedPrecondition,
        );
      });
      h.api.unary(RelayService, "WriteFile", (req) => ({
        writeId: req.writeId,
        offset: req.offset,
        length: BigInt(req.data.length),
        finished: req.finish !== undefined,
        sizeBytes: req.finish?.sizeBytes ?? 0n,
      }));
      const sandbox = h.client.sandbox(SANDBOX);
      const result = await h.clock.run(sandbox.writeFile("/f", "hello"));
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      const writes = h.api.callsOf("WriteFile").map((c) => c.request as any);
      expect(writes).toHaveLength(1);
      expect(result.writeId).toBe(writes[0].writeId);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      // The handle stays on peer-to-peer: the next operation opens a session.
      expect(sandbox.transport).toBe(DataPathTransport.PEER_TO_PEER);
    });

    test("keeps the write_id and the binding of the first request across a retry and later chunks", async () => {
      const { h } = p2pSetup(() => {}, {
        neverOpen: true,
        openSessionMs: SLOW_SETUP_MS,
      });
      h.api.unary(RelayService, "WriteFile", (req, call) => {
        if (call.index === 0) {
          throw new ConnectError("relay call limit", Code.DeadlineExceeded);
        }
        return {
          writeId: req.writeId,
          offset: req.offset,
          length: BigInt(req.data.length),
          finished: req.finish !== undefined,
          sizeBytes: req.finish?.sizeBytes ?? 0n,
        };
      });
      const data = new Uint8Array((1 << 20) + 10).fill(3);
      const result = await h.clock.run(
        h.client.sandbox(SANDBOX).writeFile("/f", data),
      );
      const writes = h.api.callsOf("WriteFile").map((c) => c.request as any);
      expect(writes.map((w) => w.offset)).toEqual([0n, 0n, BigInt(1 << 20)]);
      expect(ageOf(h, writes[0].writeId)).toBeLessThan(60_000);
      for (const write of writes) {
        expect(write.writeId).toBe(writes[0].writeId);
      }
      expect(Buffer.from(writes[1].bindingSalt)).toEqual(
        Buffer.from(writes[0].bindingSalt),
      );
      expect(writes[0].bindingSalt).toHaveLength(32);
      expect(writes[1].path).toBe("/f");
      expect(writes[2].path).toBe("");
      expect(Buffer.from(writes[1].data)).toEqual(Buffer.from(writes[0].data));
      for (const auth of h.api.callsOf("AuthorizeRelay")) {
        expect((auth.request as any).operationId).toBe(writes[0].writeId);
      }
      expect(result.writeId).toBe(writes[0].writeId);
    });

    test("reads the first chunk and its lookahead before the setup ends", async () => {
      const ages: number[] = [];
      const ids: string[] = [];
      let harness: Harness | undefined;
      const { h } = p2pSetup(
        ackingAgent(() => harness!, ages, ids),
        {
          openSessionMs: SLOW_SETUP_MS,
        },
      );
      harness = h;
      let sourceEnded = false;
      async function* source() {
        yield new Uint8Array(1 << 20);
        sourceEnded = true;
      }
      const write = h.client.sandbox(SANDBOX).writeFile("/f", source());
      await h.clock.advance(60_000);
      // The lookahead that proves the 1 MiB chunk is the last one has run,
      // while the setup still runs and no request exists.
      expect(sourceEnded).toBe(true);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      expect(ids).toHaveLength(0);
      await h.clock.run(write);
      expect(ids).toHaveLength(1);
      expect(ages[0]).toBeLessThan(1000);
    });

    test("rejects with the caller's reason and sends nothing when the caller aborts during the setup", async () => {
      const { h, rtc } = p2pSetup(() => {}, { openSessionMs: SLOW_SETUP_MS });
      const controller = new AbortController();
      const reason = new Error("caller gave up");
      const outcome = h.client
        .sandbox(SANDBOX)
        .writeFile("/f", "hello", { signal: controller.signal })
        .then(
          () => "resolved",
          (error: unknown) => error,
        );
      await h.clock.advance(5 * 60_000);
      expect(h.api.callsOf("OpenSession")).toHaveLength(1);
      controller.abort(reason);
      expect(await outcome).toBe(reason);
      expect(rtc.frames).toHaveLength(0);
      expect(h.api.callsOf("WriteFile")).toHaveLength(0);
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(0);
    });
  });
});
