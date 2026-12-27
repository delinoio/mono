// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  type TransportCloseReason,
  type TransportHandlers,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  type ServerMessage,
} from "@delino/byoa-protocol/v1/wire_pb";
import type { Channel } from "@tauri-apps/api/core";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { afterEach, expect, rs, test } from "@rstest/core";
import packageJson from "../package.json" with { type: "json" };
import { createTauriTransport } from "./index.ts";

afterEach(() => {
  clearMocks();
  rs.restoreAllMocks();
});

type Emit = (event: unknown) => void;

/** Stands in for the Rust plugin. */
function plugin(onConnect?: (emit: Emit) => void) {
  const calls: [string, unknown][] = [];
  let emit: Emit = () => {};
  mockIPC((command, payload) => {
    const { events, ...rest } = payload as { events?: Channel };
    calls.push([command, rest]);
    if (command === "plugin:byoa|connect") {
      emit = (event) => events?.onmessage(event);
      onConnect?.(emit);
      return 7;
    }
  });
  return { calls, emit: (event: unknown) => emit(event) };
}

function handlers() {
  const messages: ServerMessage[] = [];
  const reasons: TransportCloseReason[] = [];
  const value: TransportHandlers = {
    onMessage: (message) => messages.push(message),
    onClose: (reason) => reasons.push(reason),
  };
  return { ...value, messages, reasons };
}

const nextTask = () => new Promise((resolve) => setTimeout(resolve, 0));

const line = (id: string) => ({
  type: "line",
  line: JSON.stringify({ requestId: id, cancel: {}, futureField: 1 }),
});

test("accepts the Tauri API of the last byoa release and of this repository", () => {
  // The Rust plugin of `byoa@0.1.0` needs Tauri 3.0.0-alpha.6, whose API
  // package is 3.0.0-alpha.3.
  expect(packageJson.peerDependencies["@tauri-apps/api"].split(" || ")).toEqual(
    ["3.0.0-alpha.3", packageJson.devDependencies["@tauri-apps/api"]],
  );
});

test("passes messages in both directions", async () => {
  const { calls, emit } = plugin((emit) => emit(line("early")));
  const target = handlers();
  const connection = await createTauriTransport().connect(target);
  emit(line("late"));
  await nextTask();
  expect(target.messages.map((message) => message.requestId)).toEqual([
    "early",
    "late",
  ]);
  expect(target.messages[0]?.message.case).toBe("cancel");

  await connection.send(
    create(ClientMessageSchema, {
      id: "1",
      request: { case: "cancel", value: { targetId: "x" } },
    }),
  );
  expect(calls.at(-1)).toEqual([
    "plugin:byoa|send",
    { connection: 7, line: '{"id":"1","cancel":{"targetId":"x"}}' },
  ]);
});

test("gives the connection to the caller before the first event", async () => {
  plugin((emit) => {
    emit(line("early"));
    emit({ type: "closed", reason: "unexpected-exit" });
  });
  const order: string[] = [];
  // An adapter with another promise between the caller and the transport.
  const connect = async () =>
    createTauriTransport().connect({
      onMessage: () => order.push("message"),
      onClose: () => order.push("close"),
    });
  await connect();
  order.push("connected");
  await nextTask();
  expect(order).toEqual(["connected", "message", "close"]);
});

test("sends one line at a time", async () => {
  const lines: string[] = [];
  const waiting: (() => void)[] = [];
  mockIPC(async (command, payload) => {
    if (command !== "plugin:byoa|send") return 7;
    lines.push((payload as { line: string }).line);
    await new Promise<void>((resolve) => waiting.push(resolve));
  });
  const connection = await createTauriTransport().connect(handlers());
  const first = connection.send(create(ClientMessageSchema, { id: "1" }));
  const second = connection.send(create(ClientMessageSchema, { id: "2" }));
  await rs.waitFor(() => expect(waiting).toHaveLength(1));
  expect(lines).toEqual(['{"id":"1"}']);
  waiting.shift()?.();
  await first;
  await rs.waitFor(() => expect(waiting).toHaveLength(1));
  waiting.shift()?.();
  await second;
  expect(lines).toEqual(['{"id":"1"}', '{"id":"2"}']);
});

test("reports the end of the process once", async () => {
  const { emit } = plugin();
  const target = handlers();
  const connection = await createTauriTransport().connect(target);
  await nextTask();
  emit({ type: "closed", reason: "unexpected-exit" });
  emit({ type: "closed", reason: "closed" });
  emit(line("late"));
  expect(target.reasons).toEqual(["unexpected-exit"]);
  expect(target.messages).toEqual([]);
  await expect(
    connection.send(create(ClientMessageSchema, { id: "1" })),
  ).rejects.toMatchObject({ reason: "closed" });
});

/** Stands in for a plugin that keeps each `send` pending. */
function pendingPlugin() {
  const calls: string[] = [];
  const sends: PromiseWithResolvers<void>[] = [];
  let emit: Emit = () => {};
  mockIPC((command, payload) => {
    calls.push(command);
    if (command === "plugin:byoa|connect") {
      const { events } = payload as { events: Channel };
      emit = (event) => events.onmessage(event);
      return 7;
    }
    if (command === "plugin:byoa|send") {
      const send = Promise.withResolvers<void>();
      sends.push(send);
      return send.promise;
    }
  });
  return { calls, sends, emit: (event: unknown) => emit(event) };
}

/** The plugin rejects a line for a connection that it removed with `null`. */
const notConnected = null;

test("rejects a pending send as closed after close()", async () => {
  for (const error of [notConnected, "the line was not written"]) {
    const { sends, emit } = pendingPlugin();
    const target = handlers();
    const connection = await createTauriTransport().connect(target);
    await nextTask();
    const sending = connection.send(create(ClientMessageSchema, { id: "1" }));
    const rejected = expect(sending).rejects.toMatchObject({
      name: "TransportError",
      reason: "closed",
      cause: error,
    });
    await rs.waitFor(() => expect(sends).toHaveLength(1));
    await connection.close();
    sends[0]?.reject(error);
    await rejected;
    emit(line("late"));
    emit({ type: "closed", reason: "unexpected-exit" });
    expect(target.reasons).toEqual(["closed"]);
    expect(target.messages).toEqual([]);
  }
});

test("rejects a queued send as closed after close()", async () => {
  const { sends } = pendingPlugin();
  const target = handlers();
  const connection = await createTauriTransport().connect(target);
  await nextTask();
  const first = connection.send(create(ClientMessageSchema, { id: "1" }));
  const second = connection.send(create(ClientMessageSchema, { id: "2" }));
  const rejected = expect(second).rejects.toMatchObject({ reason: "closed" });
  await rs.waitFor(() => expect(sends).toHaveLength(1));
  await connection.close();
  sends[0]?.resolve();
  await first;
  await rs.waitFor(() => expect(sends).toHaveLength(2));
  sends[1]?.reject(notConnected);
  await rejected;
  expect(target.reasons).toEqual(["closed"]);
});

test("rejects a pending send as an unexpected exit", async () => {
  const { sends, emit } = pendingPlugin();
  const target = handlers();
  const connection = await createTauriTransport().connect(target);
  await nextTask();
  const sending = connection.send(create(ClientMessageSchema, { id: "1" }));
  const rejected = expect(sending).rejects.toMatchObject({
    reason: "unexpected-exit",
  });
  await rs.waitFor(() => expect(sends).toHaveLength(1));
  emit({ type: "closed", reason: "unexpected-exit" });
  // A later close() does not change why the connection ended.
  await connection.close();
  sends[0]?.reject(notConnected);
  await rejected;
  expect(target.reasons).toEqual(["unexpected-exit"]);
});

test("does not send after close()", async () => {
  const { calls } = pendingPlugin();
  const connection = await createTauriTransport().connect(handlers());
  await connection.close();
  await expect(
    connection.send(create(ClientMessageSchema, { id: "1" })),
  ).rejects.toMatchObject({ reason: "closed" });
  expect(calls).toEqual(["plugin:byoa|connect", "plugin:byoa|close"]);
});

test("closes the connection", async () => {
  const { calls, emit } = plugin();
  const target = handlers();
  const connection = await createTauriTransport().connect(target);
  await connection.close();
  await connection.close();
  emit({ type: "closed", reason: "closed" });
  expect(target.reasons).toEqual(["closed"]);
  expect(calls.map(([command]) => command)).toEqual([
    "plugin:byoa|connect",
    "plugin:byoa|close",
  ]);
});

test("reports why the command did not start", async () => {
  for (const [error, reason] of [
    ["command-not-found", "command-not-found"],
    ["plugin byoa not found", "start-failed"],
  ]) {
    mockIPC(() => {
      throw error;
    });
    const target = handlers();
    await expect(createTauriTransport().connect(target)).rejects.toMatchObject({
      reason,
    });
    expect(target.reasons).toEqual([]);
  }
});

test("skips a malformed line without its content", async () => {
  const error = rs.spyOn(console, "error").mockImplementation(() => {});
  const { emit } = plugin();
  const target = handlers();
  await createTauriTransport().connect(target);
  await nextTask();
  emit({ type: "line", line: "secret" });
  emit(line("next"));
  expect(target.messages).toHaveLength(1);
  expect(JSON.stringify(error.mock.calls)).not.toContain("secret");
});
