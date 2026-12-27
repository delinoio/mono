// SPDX-License-Identifier: Apache-2.0
//
// The BYOA transport for the Tauri plugin `tauri-plugin-byoa`. The owning
// contract is docs/crates-tauri-plugin-byoa-foundation.md.
import { fromJson, type JsonValue, toJson } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  type TransportConnection,
  TransportError,
  type TransportHandlers,
} from "@delino/byoa-protocol/transport";
import {
  type ClientMessage,
  ClientMessageSchema,
  type ServerMessage,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";
import { Channel, invoke } from "@tauri-apps/api/core";

/** The events of the Rust plugin. */
enum EventType {
  Line = "line",
  Closed = "closed",
}

type PluginEvent =
  | { type: EventType.Line; line: string }
  | { type: EventType.Closed; reason: unknown };

/**
 * Returns a transport that runs the `byoa` command through the Tauri plugin.
 * The Rust code of the application selects the command and its policy.
 */
export function createTauriTransport(): Transport {
  return { connect };
}

async function connect(
  handlers: TransportHandlers,
): Promise<TransportConnection> {
  // Set when the connection ends. A rejected send reports the same reason.
  let endReason: TransportCloseReason | undefined;
  const finish = (reason: TransportCloseReason) => {
    if (endReason !== undefined) return;
    endReason = reason;
    handlers.onClose(reason);
  };
  // The events can arrive before `connect` returns the ID of the connection.
  // Hold them, because no handler runs before the caller has the connection.
  let waiting: PluginEvent[] | undefined = [];
  const handle = (event: PluginEvent) => {
    if (endReason !== undefined) return;
    if (event.type === EventType.Closed) {
      finish(closeReason(event.reason, TransportCloseReason.UnexpectedExit));
      return;
    }
    const message = parse(event.line);
    if (message) handlers.onMessage(message);
  };
  const events = new Channel<PluginEvent>((event) => {
    if (waiting) waiting.push(event);
    else handle(event);
  });

  let connection: number;
  try {
    connection = await invoke<number>("plugin:byoa|connect", { events });
  } catch (error) {
    throw new TransportError(
      closeReason(error, TransportCloseReason.StartFailed),
      { cause: error },
    );
  }
  // A microtask would run before the code after the `await` of the caller.
  setTimeout(() => {
    const events = waiting ?? [];
    waiting = undefined;
    for (const event of events) handle(event);
  }, 0);

  // Tauri runs async commands at the same time, so wait for the earlier line.
  // A cancellation must not arrive before the request that it names.
  let sent: Promise<unknown> = Promise.resolve();
  return {
    async send(message: ClientMessage) {
      if (endReason !== undefined) {
        throw new TransportError(TransportCloseReason.Closed);
      }
      const line = JSON.stringify(toJson(ClientMessageSchema, message));
      const sending = sent.then(() =>
        invoke("plugin:byoa|send", { connection, line }),
      );
      sent = sending.catch(() => {});
      try {
        await sending;
      } catch (error) {
        // After `close()`, the plugin refuses a pending line. That is not an
        // unexpected exit.
        throw new TransportError(
          endReason ?? TransportCloseReason.UnexpectedExit,
          { cause: error },
        );
      }
    },
    async close() {
      if (endReason !== undefined) return;
      // Report the end now: the process can need some seconds to stop its
      // agents, and nothing that it sends in this time matters.
      finish(TransportCloseReason.Closed);
      await invoke("plugin:byoa|close", { connection });
    },
  };
}

function parse(line: string): ServerMessage | undefined {
  try {
    return fromJson(ServerMessageSchema, JSON.parse(line) as JsonValue, {
      ignoreUnknownFields: true,
    });
  } catch {
    // Do not log the line: it can hold a prompt or a login URL.
    console.error("byoa_message_invalid", { length: line.length });
    return undefined;
  }
}

const closeReasons = new Set<unknown>(Object.values(TransportCloseReason));

function closeReason(
  value: unknown,
  fallback: TransportCloseReason,
): TransportCloseReason {
  return closeReasons.has(value) ? (value as TransportCloseReason) : fallback;
}
