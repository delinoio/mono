// SPDX-License-Identifier: Apache-2.0

// The transport to the byoa command through the Tauri plugin
// `tauri-plugin-byoa`.
import { fromJsonString, toJsonString } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  type TransportConnection,
  TransportError,
  type TransportHandlers,
} from "@delino/byoa-protocol/transport";
import {
  ClientMessageSchema,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";
import { Channel, invoke } from "@tauri-apps/api/core";

/** The events of the plugin, as its Rust type `Event` writes them. */
type PluginEvent =
  | { type: "message"; line: string }
  | { type: "closed"; reason: "closed" | "exited" };

const closeReasons = {
  closed: TransportCloseReason.Closed,
  exited: TransportCloseReason.Exited,
} as const;

/**
 * Creates the transport for a Tauri window. The Rust code of the application
 * must register the plugin, and a capability must grant `byoa:default` to the
 * window.
 */
export function createTauriTransport(): Transport {
  return { connect };
}

async function connect(
  handlers: TransportHandlers,
): Promise<TransportConnection> {
  let closed = false;
  const end = (reason: TransportCloseReason) => {
    if (closed) return;
    closed = true;
    handlers.onClose(reason);
  };
  const channel = new Channel<PluginEvent>();
  channel.onmessage = (event) => {
    if (closed) return;
    if (event.type === "closed") {
      end(closeReasons[event.reason]);
      return;
    }
    handlers.onMessage(
      fromJsonString(ServerMessageSchema, event.line, {
        ignoreUnknownFields: true,
      }),
    );
  };

  let connection: number;
  try {
    connection = await invoke<number>("plugin:byoa|connect", {
      onEvent: channel,
    });
  } catch (error) {
    throw new TransportError(
      error === "notFound"
        ? TransportCloseReason.CommandMissing
        : TransportCloseReason.StartFailed,
      { cause: error },
    );
  }

  return {
    async send(message) {
      if (closed) throw new TransportError(TransportCloseReason.Closed);
      await invoke("plugin:byoa|send", {
        connection,
        line: toJsonString(ClientMessageSchema, message),
      });
    },
    async close() {
      if (closed) return;
      // The plugin reports the end after byoa stopped its agents. The client
      // does not wait for it.
      end(TransportCloseReason.Closed);
      await invoke("plugin:byoa|disconnect", { connection });
    },
  };
}
