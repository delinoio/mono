// SPDX-License-Identifier: Apache-2.0

// The connection between a client and the byoa command. An implementation
// passes the messages and does not interpret them. The owning contract is
// docs/protos-byoa-contract.md.
import type { ClientMessage, ServerMessage } from "./v1/wire_pb.ts";

/** Why a connection ended or did not open. */
export enum TransportCloseReason {
  /** The byoa command is not installed. */
  CommandMissing = "command-missing",
  /** The byoa command is installed but did not start. */
  StartFailed = "start-failed",
  /** The byoa command ended by itself. */
  Exited = "exited",
  /** The client or the application closed the connection. */
  Closed = "closed",
}

/** The error of `connect` when no connection opened. */
export class TransportError extends Error {
  readonly reason: TransportCloseReason;

  constructor(reason: TransportCloseReason, options?: ErrorOptions) {
    super(`No connection to byoa: ${reason}`, options);
    this.name = "TransportError";
    this.reason = reason;
  }
}

export interface TransportHandlers {
  /** Receives each message in the order in which byoa wrote it. */
  onMessage(message: ServerMessage): void;
  /**
   * Runs one time when an open connection ended. No message follows. It does
   * not run when `connect` rejects.
   */
  onClose(reason: TransportCloseReason): void;
}

export interface TransportConnection {
  /** Rejects when the connection is closed. */
  send(message: ClientMessage): Promise<void>;
  /** Stops byoa and its agents. A second call has no effect. */
  close(): Promise<void>;
}

export interface Transport {
  /**
   * Opens a connection. Rejects with a `TransportError` when no connection
   * opened.
   */
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}
