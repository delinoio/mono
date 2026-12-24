// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  TransportCloseReason,
  TransportError,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  type ServerMessage,
} from "@delino/byoa-protocol/v1/wire_pb";
import { afterEach, expect, test } from "@rstest/core";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { createTauriTransport } from "./index.ts";

afterEach(() => clearMocks());

type Call = { command: string; args: Record<string, unknown> };

// Stands for the plugin. `emit` sends an event through the channel of the
// last `connect`.
function fakePlugin(connect: () => unknown = () => 7) {
  const calls: Call[] = [];
  let index = 0;
  let channel = 0;
  mockIPC((command, args) => {
    const values = args as Record<string, unknown>;
    calls.push({ command, args: values });
    if (command === "plugin:byoa|connect") {
      channel = (values.onEvent as { id: number }).id;
      return connect();
    }
    return undefined;
  });
  return {
    calls,
    emit(message: unknown) {
      (
        window as unknown as {
          __TAURI_INTERNALS__: {
            runCallback(id: number, data: unknown): void;
          };
        }
      ).__TAURI_INTERNALS__.runCallback(channel, { index: index++, message });
    },
  };
}

function recorder() {
  const messages: ServerMessage[] = [];
  const reasons: TransportCloseReason[] = [];
  return {
    messages,
    reasons,
    onMessage: (message: ServerMessage) => void messages.push(message),
    onClose: (reason: TransportCloseReason) => void reasons.push(reason),
  };
}

test("passes messages in both directions", async () => {
  const plugin = fakePlugin();
  const client = recorder();
  const connection = await createTauriTransport().connect(client);
  await connection.send(
    create(ClientMessageSchema, {
      id: "1",
      request: { case: "cancel", value: { targetId: "2" } },
    }),
  );
  expect(plugin.calls[1]).toEqual({
    command: "plugin:byoa|send",
    args: { connection: 7, line: '{"id":"1","cancel":{"targetId":"2"}}' },
  });
  // A newer byoa can send fields that this version does not know.
  plugin.emit({
    type: "message",
    line: '{"requestId":"1","cancel":{},"futureField":[1]}',
  });
  expect(client.messages[0]?.requestId).toBe("1");
  expect(client.messages[0]?.message.case).toBe("cancel");
});

test("reports the end one time", async () => {
  const plugin = fakePlugin();
  const client = recorder();
  const connection = await createTauriTransport().connect(client);
  plugin.emit({ type: "closed", reason: "exited" });
  expect(client.reasons).toEqual([TransportCloseReason.Exited]);
  await expect(
    connection.send(create(ClientMessageSchema, { id: "1" })),
  ).rejects.toThrow(TransportError);
  await connection.close();
  expect(client.reasons).toHaveLength(1);
  expect(plugin.calls).toHaveLength(1);
});

test("close stops byoa and ignores its last messages", async () => {
  const plugin = fakePlugin();
  const client = recorder();
  const connection = await createTauriTransport().connect(client);
  await connection.close();
  await connection.close();
  plugin.emit({ type: "message", line: '{"requestId":"1"}' });
  plugin.emit({ type: "closed", reason: "closed" });
  expect(client.reasons).toEqual([TransportCloseReason.Closed]);
  expect(client.messages).toEqual([]);
  expect(plugin.calls.map((call) => call.command)).toEqual([
    "plugin:byoa|connect",
    "plugin:byoa|disconnect",
  ]);
});

test("separates a missing command from a failed start", async () => {
  for (const [error, reason] of [
    ["notFound", TransportCloseReason.CommandMissing],
    ["startFailed", TransportCloseReason.StartFailed],
    ["byoa.connect not allowed", TransportCloseReason.StartFailed],
  ] as const) {
    fakePlugin(() => {
      throw error;
    });
    const client = recorder();
    await expect(createTauriTransport().connect(client)).rejects.toMatchObject({
      name: "TransportError",
      reason,
    });
    expect(client.reasons).toEqual([]);
  }
});
