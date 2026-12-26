// SPDX-License-Identifier: Apache-2.0
//
// The client of the BYOA protocol. It owns one connection and the state that
// all components share. It does not know React.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import {
  type Transport,
  TransportCloseReason,
  type TransportConnection,
  TransportError,
} from "@delino/byoa-protocol/transport";
import type {
  Agent,
  AgentStatus,
  LoginMethod,
  LoginProgress,
} from "@delino/byoa-protocol/v1/agent_pb";
import type { RunEvent } from "@delino/byoa-protocol/v1/run_pb";
import {
  type ClientMessage,
  ClientMessageSchema,
  ErrorCode,
  type ServerMessage,
} from "@delino/byoa-protocol/v1/wire_pb";

/** The protocol version that this package was built for. */
const protocolVersion = { major: 1, minor: 0 };

export enum ConnectionStatus {
  Connecting = "connecting",
  Connected = "connected",
  /** The `byoa` command is not installed. */
  CommandNotFound = "command-not-found",
  /** The installed `byoa` has another protocol version. */
  Incompatible = "incompatible",
  /** The `byoa` command did not start or ended unexpectedly. */
  Failed = "failed",
  Closed = "closed",
}

/** A failed request. */
export class ByoaError extends Error {
  override readonly name = "ByoaError";
  /** Undefined when the connection ended before the answer arrived. */
  readonly code: ErrorCode | undefined;
  /** The earliest time when a retry can succeed. */
  readonly retryTime: Date | undefined;

  constructor(code: ErrorCode | undefined, message: string, retryTime?: Date) {
    super(message);
    this.code = code;
    this.retryTime = retryTime;
  }
}

/** Converts a rejection of a request. */
export function toByoaError(error: unknown): ByoaError {
  return error instanceof ByoaError
    ? error
    : new ByoaError(undefined, "the byoa connection ended");
}

export interface LoginAttempt {
  /** Undefined until the agent reports what the user must do. */
  progress: LoginProgress["step"] | undefined;
}

/** The shared state. Each change creates a new object. */
export interface ClientState {
  connection: ConnectionStatus;
  /** Undefined until the first answer. */
  agents: readonly AgentStatus[] | undefined;
  /** The client waits for the agents. */
  refreshing: boolean;
  /** The last refresh failed. */
  refreshError: ByoaError | undefined;
  logins: ReadonlyMap<Agent, LoginAttempt>;
  /** The error of the last login or logout of an agent. */
  loginErrors: ReadonlyMap<Agent, ByoaError>;
  /** Agents with an active logout. */
  logouts: ReadonlySet<Agent>;
}

const initialState: ClientState = {
  connection: ConnectionStatus.Connecting,
  agents: undefined,
  refreshing: false,
  refreshError: undefined,
  logins: new Map(),
  loginErrors: new Map(),
  logouts: new Set(),
};

type RequestInit = NonNullable<
  MessageInitShape<typeof ClientMessageSchema>["request"]
>;
type Answer = ServerMessage["message"];
type AnswerValue<Case extends Answer["case"]> = Extract<
  Answer,
  { case: Case }
>["value"];

interface Pending {
  answer: Answer["case"];
  progress?: (message: Answer) => void;
  resolve(message: Answer): void;
  reject(error: ByoaError): void;
}

export interface ClientOptions {
  /** The name and version of the application, for the log of `byoa`. */
  name?: string;
  version?: string;
}

export class ByoaClient {
  readonly #transport: Transport;
  readonly #options: ClientOptions;
  readonly #listeners = new Set<() => void>();
  readonly #pending = new Map<string, Pending>();
  readonly #loginRequests = new Map<Agent, string>();
  #state = initialState;
  #nextID = 1;
  #opening: Promise<void> | undefined;
  #connection: TransportConnection | undefined;
  /** Changes with each open and close, so that a late result is ignored. */
  #generation = 0;
  #refresh = 0;
  /** The agents whose login changed after the last refresh started. */
  readonly #changedAgents = new Map<Agent, AgentStatus>();

  constructor(transport: Transport, options: ClientOptions = {}) {
    this.#transport = transport;
    this.#options = options;
  }

  getState = (): ClientState => this.#state;

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  #update(change: Partial<ClientState>) {
    this.#state = { ...this.#state, ...change };
    for (const listener of this.#listeners) listener();
  }

  /** Opens the connection when it is not open, and reads the agents. */
  async refresh(): Promise<void> {
    if (this.#state.refreshing) return;
    this.#update({ refreshing: true, refreshError: undefined });
    // `close` changes the number, because the state then belongs to the next
    // connection.
    const refresh = ++this.#refresh;
    this.#changedAgents.clear();
    try {
      await this.#open();
      const { agents } = await this.request(
        { case: "listAgents", value: {} },
        "listAgents",
      );
      if (refresh === this.#refresh) {
        // `byoa` can read an agent before its login ends and answer later.
        this.#update({
          agents: agents.map(
            (entry) => this.#changedAgents.get(entry.agent) ?? entry,
          ),
          refreshing: false,
        });
      }
    } catch (error) {
      if (refresh === this.#refresh) {
        this.#update({ refreshing: false, refreshError: toByoaError(error) });
      }
    }
  }

  async #open(): Promise<void> {
    if (this.#connection) return;
    if (!this.#opening) {
      const opening = this.#connect().finally(() => {
        if (this.#opening === opening) this.#opening = undefined;
      });
      this.#opening = opening;
    }
    await this.#opening;
  }

  async #connect(): Promise<void> {
    const generation = ++this.#generation;
    this.#update({ connection: ConnectionStatus.Connecting });
    let connection: TransportConnection;
    try {
      connection = await this.#transport.connect({
        onMessage: (message) => this.#receive(message),
        onClose: (reason) => {
          if (generation === this.#generation) this.#end(reason);
        },
      });
    } catch (error) {
      const reason =
        error instanceof TransportError
          ? error.reason
          : TransportCloseReason.StartFailed;
      if (generation === this.#generation) this.#end(reason);
      throw error;
    }
    if (generation !== this.#generation) {
      void connection.close().catch(() => {});
      throw new ByoaError(undefined, "the client was closed");
    }
    this.#connection = connection;
    try {
      await this.request(
        {
          case: "hello",
          value: {
            protocolVersion,
            clientName: this.#options.name ?? "",
            clientVersion: this.#options.version ?? "",
          },
        },
        "hello",
      );
    } catch (error) {
      if (
        generation === this.#generation &&
        toByoaError(error).code === ErrorCode.UNSUPPORTED_PROTOCOL
      ) {
        this.#drop(ConnectionStatus.Incompatible);
      }
      throw error;
    }
    // The connection can end after the answer and before this line.
    if (generation !== this.#generation) {
      throw new ByoaError(undefined, "the byoa connection ended");
    }
    this.#update({ connection: ConnectionStatus.Connected });
  }

  /** Ends the connection. A later `refresh` opens a new one. */
  close(): void {
    this.#refresh++;
    this.#opening = undefined;
    this.#drop(ConnectionStatus.Closed);
    this.#update({
      ...initialState,
      agents: this.#state.agents,
      connection: ConnectionStatus.Closed,
    });
  }

  #drop(status: ConnectionStatus) {
    this.#generation++;
    const connection = this.#connection;
    this.#rejectAll(status);
    void connection?.close().catch(() => {});
  }

  #end(reason: TransportCloseReason) {
    this.#generation++;
    this.#rejectAll(
      reason === TransportCloseReason.CommandNotFound
        ? ConnectionStatus.CommandNotFound
        : ConnectionStatus.Failed,
    );
  }

  #rejectAll(connection: ConnectionStatus) {
    this.#connection = undefined;
    const pending = [...this.#pending.values()];
    this.#pending.clear();
    this.#update({ connection });
    for (const { reject } of pending) {
      reject(new ByoaError(undefined, "the byoa connection ended"));
    }
  }

  #receive(message: ServerMessage) {
    const pending = this.#pending.get(message.requestId);
    const body = message.message;
    // Ignore a message of a newer minor version, and an error about a line
    // that byoa could not read.
    if (!pending || body.case === undefined) return;
    if (body.case === "loginProgress" || body.case === "runEvent") {
      pending.progress?.(body);
      return;
    }
    this.#pending.delete(message.requestId);
    if (body.case === "error") {
      const { code, message: text, retryTime } = body.value;
      pending.reject(
        new ByoaError(
          code,
          text,
          retryTime ? timestampDate(retryTime) : undefined,
        ),
      );
    } else if (body.case === pending.answer) {
      pending.resolve(body);
    } else {
      pending.reject(new ByoaError(ErrorCode.INTERNAL, "unexpected answer"));
    }
  }

  /** Sends a request. `onID` gets its ID before the request is sent. */
  request<Case extends NonNullable<Answer["case"]>>(
    request: RequestInit,
    answer: Case,
    onProgress?: (message: Answer) => void,
    onID?: (id: string) => void,
  ): Promise<AnswerValue<Case>> {
    const connection = this.#connection;
    if (!connection) {
      return Promise.reject(
        new ByoaError(undefined, "the byoa connection is not open"),
      );
    }
    const id = String(this.#nextID++);
    onID?.(id);
    const message: ClientMessage = create(ClientMessageSchema, { id, request });
    return new Promise<AnswerValue<Case>>((resolve, reject) => {
      this.#pending.set(id, {
        answer,
        progress: onProgress,
        // `#receive` checked the case.
        resolve: (body) => (resolve as (value: unknown) => void)(body.value),
        reject,
      });
      connection.send(message).catch(() => {
        if (this.#pending.delete(id)) {
          reject(new ByoaError(undefined, "the byoa connection ended"));
        }
      });
    });
  }

  /** Cancels a login or a run. The target then ends with `CANCELLED`. */
  cancel(targetID: string): void {
    // The target can end before the cancellation arrives.
    this.request(
      { case: "cancel", value: { targetId: targetID } },
      "cancel",
    ).catch(() => {});
  }

  async login(agent: Agent, method: LoginMethod): Promise<void> {
    if (this.#state.logins.has(agent)) return;
    this.#setLogin(agent, { progress: undefined }, undefined);
    try {
      const { status } = await this.request(
        { case: "login", value: { agent, method } },
        "login",
        (message) => {
          if (message.case === "loginProgress") {
            this.#setLogin(agent, { progress: message.value.step }, undefined);
          }
        },
        (id) => this.#loginRequests.set(agent, id),
      );
      this.#replaceAgent(status);
      this.#setLogin(agent, undefined, undefined);
    } catch (error) {
      const failure = toByoaError(error);
      this.#setLogin(
        agent,
        undefined,
        failure.code === ErrorCode.CANCELLED ? undefined : failure,
      );
    } finally {
      this.#loginRequests.delete(agent);
    }
  }

  cancelLogin(agent: Agent): void {
    const id = this.#loginRequests.get(agent);
    if (id !== undefined) this.cancel(id);
  }

  async logout(agent: Agent): Promise<void> {
    if (this.#state.logouts.has(agent)) return;
    this.#update({ logouts: new Set(this.#state.logouts).add(agent) });
    this.#setLogin(agent, undefined, undefined);
    try {
      const { status } = await this.request(
        { case: "logout", value: { agent } },
        "logout",
      );
      this.#replaceAgent(status);
    } catch (error) {
      this.#setLogin(agent, undefined, toByoaError(error));
    } finally {
      const logouts = new Set(this.#state.logouts);
      logouts.delete(agent);
      this.#update({ logouts });
    }
  }

  #setLogin(
    agent: Agent,
    attempt: LoginAttempt | undefined,
    error: ByoaError | undefined,
  ) {
    const logins = new Map(this.#state.logins);
    const loginErrors = new Map(this.#state.loginErrors);
    if (attempt) logins.set(agent, attempt);
    else logins.delete(agent);
    if (error) loginErrors.set(agent, error);
    else loginErrors.delete(agent);
    this.#update({ logins, loginErrors });
  }

  #replaceAgent(status: AgentStatus | undefined) {
    if (!status) return;
    this.#changedAgents.set(status.agent, status);
    this.#update({
      agents: this.#state.agents?.map((entry) =>
        entry.agent === status.agent ? status : entry,
      ),
    });
  }

  /**
   * Starts a run, and opens the connection when it is not open. The promise
   * resolves with the outcome.
   */
  async run(
    request: Extract<RequestInit, { case: "startRun" }>["value"],
    onEvent: (event: RunEvent) => void,
    onID: (id: string) => void,
  ) {
    await this.#open();
    return this.request(
      { case: "startRun", value: request },
      "run",
      (message) => {
        if (message.case === "runEvent") onEvent(message.value);
      },
      onID,
    );
  }
}
