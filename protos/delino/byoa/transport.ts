// SPDX-License-Identifier: Apache-2.0
//
// The connection between a client and `byoa serve --stdio`. The owning
// contract is docs/protos-byoa-contract.md. This module knows neither Tauri,
// stdio nor React.
import type { ClientMessage, ServerMessage } from "./v1/wire_pb.ts";

/** Why a connection ended. */
export enum TransportCloseReason {
  /** The `byoa` command is not installed. */
  CommandNotFound = "command-not-found",
  /** The `byoa` command did not start. */
  StartFailed = "start-failed",
  /** The connection ended although the client did not close it. */
  UnexpectedExit = "unexpected-exit",
  /** The client closed the connection. */
  Closed = "closed",
}

export interface TransportHandlers {
  onMessage(message: ServerMessage): void;
  /** Called exactly once. No message follows it. */
  onClose(reason: TransportCloseReason): void;
}

export interface TransportConnection {
  /** Rejects when the connection is closed. */
  send(message: ClientMessage): Promise<void>;
  close(): Promise<void>;
}

export interface Transport {
  /**
   * Opens a connection. Messages arrive in their order.
   *
   * When the connection cannot open, the promise rejects with a
   * {@link TransportError} and no handler is called.
   */
  connect(handlers: TransportHandlers): Promise<TransportConnection>;
}

/** Thrown by {@link Transport.connect} when the connection cannot open. */
export class TransportError extends Error {
  override readonly name = "TransportError";
  readonly reason: TransportCloseReason;

  constructor(reason: TransportCloseReason, options?: ErrorOptions) {
    super(`byoa connection failed: ${reason}`, options);
    this.reason = reason;
  }
}
