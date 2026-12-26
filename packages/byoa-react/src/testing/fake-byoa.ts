// SPDX-License-Identifier: Apache-2.0
//
// A `byoa` in memory for the tests and the playground.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  type Transport,
  TransportCloseReason,
  TransportError,
  type TransportHandlers,
} from "@delino/byoa-protocol/transport";
import {
  AccountKind,
  Agent,
  AgentCapability,
  AgentStatusSchema,
  InstallState,
  LoginMethod,
  LoginState,
} from "@delino/byoa-protocol/v1/agent_pb";
import type { RunEventSchema } from "@delino/byoa-protocol/v1/run_pb";
import {
  type ClientMessage,
  ErrorCode,
  type ServerMessage,
  ServerMessageSchema,
} from "@delino/byoa-protocol/v1/wire_pb";

// The plain form of the message, so that an object can extend another one.
type AgentInit = Exclude<
  MessageInitShape<typeof AgentStatusSchema>,
  { $typeName: string }
>;
type RunEventInit = NonNullable<
  MessageInitShape<typeof RunEventSchema>["event"]
>;
type ServerInit = NonNullable<
  MessageInitShape<typeof ServerMessageSchema>["message"]
>;

const capabilities = [
  AgentCapability.PERMISSION_REQUESTS,
  AgentCapability.RESUME_SESSION,
];

export function readyAgent(agent: Agent, more: AgentInit = {}): AgentInit {
  return {
    agent,
    installState: InstallState.INSTALLED,
    version: "1.0.0",
    minimumVersion: "1.0.0",
    loginState: LoginState.LOGGED_IN,
    account: { kind: AccountKind.SUBSCRIPTION },
    capabilities,
    ...more,
  };
}

export function loggedOutAgent(agent: Agent, more: AgentInit = {}): AgentInit {
  return readyAgent(agent, {
    loginState: LoginState.LOGGED_OUT,
    account: undefined,
    ...more,
  });
}

export function missingAgent(agent: Agent): AgentInit {
  return {
    agent,
    installState: InstallState.NOT_INSTALLED,
    minimumVersion: "1.0.0",
    loginState: LoginState.UNKNOWN,
  };
}

/** One agent in each state. */
export const exampleAgents: AgentInit[] = [
  readyAgent(Agent.CODEX, {
    account: {
      kind: AccountKind.SUBSCRIPTION,
      displayName: "dana@example.com",
      planName: "Plus",
    },
    loginMethods: [LoginMethod.BROWSER, LoginMethod.DEVICE_CODE],
    capabilities: [...capabilities, AgentCapability.LOGOUT],
  }),
  loggedOutAgent(Agent.CLAUDE_CODE),
  loggedOutAgent(Agent.GROK, { loginMethods: [LoginMethod.DEVICE_CODE] }),
  {
    ...missingAgent(Agent.ANTIGRAVITY),
    installState: InstallState.INCOMPATIBLE,
    version: "0.9.0",
  },
  missingAgent(Agent.OPENCODE),
];

/** Lets a test or the playground decide each answer. */
export class FakeByoa implements Transport {
  agents: AgentInit[] = exampleAgents;
  /** When set, `connect` rejects with this reason. */
  failure: TransportCloseReason | undefined;
  protocolSupported = true;
  /** All requests of the client. */
  readonly requests: ClientMessage[] = [];
  /** Called for each request that the fake does not answer itself. */
  onRequest: (message: ClientMessage, byoa: FakeByoa) => void = () => {};
  connections = 0;
  #handlers: TransportHandlers | undefined;
  #sequence = 0;

  connect = async (handlers: TransportHandlers) => {
    this.connections++;
    if (this.failure) throw new TransportError(this.failure);
    this.#handlers = handlers;
    return {
      send: async (message: ClientMessage) => {
        if (this.#handlers !== handlers) {
          throw new TransportError(TransportCloseReason.Closed);
        }
        this.requests.push(message);
        queueMicrotask(() => this.#receive(message));
      },
      close: async () => {
        if (this.#handlers === handlers) this.end(TransportCloseReason.Closed);
      },
    };
  };

  #receive(message: ClientMessage) {
    switch (message.request.case) {
      case "hello":
        if (this.protocolSupported) {
          this.answer(message.id, {
            case: "hello",
            value: { protocolVersion: { major: 1 } },
          });
        } else {
          this.fail(message.id, ErrorCode.UNSUPPORTED_PROTOCOL);
        }
        break;
      case "listAgents":
        this.answer(message.id, {
          case: "listAgents",
          value: { agents: this.agents },
        });
        break;
      case "cancel":
        this.answer(message.id, { case: "cancel", value: {} });
        this.fail(message.request.value.targetId, ErrorCode.CANCELLED);
        break;
      case "answerPermission": {
        const { runId, permissionRequestId, optionId } = message.request.value;
        this.answer(message.id, { case: "answerPermission", value: {} });
        this.event(runId, {
          case: "permissionResolved",
          value: { permissionRequestId, optionId },
        });
        this.onRequest(message, this);
        break;
      }
      default:
        this.onRequest(message, this);
    }
  }

  /** Sends the final or a progress message of a request. */
  answer(requestId: string, message: ServerInit) {
    this.#handlers?.onMessage(
      create(ServerMessageSchema, { requestId, message }) as ServerMessage,
    );
  }

  fail(requestId: string, code: ErrorCode, retry?: Date) {
    this.answer(requestId, {
      case: "error",
      value: {
        code,
        message: "",
        retryTime: retry && {
          seconds: BigInt(Math.floor(retry.getTime() / 1000)),
        },
      },
    });
  }

  event(runId: string, event: RunEventInit) {
    this.answer(runId, {
      case: "runEvent",
      value: { sequence: ++this.#sequence, event },
    });
  }

  /** Ends the connection. */
  end(reason: TransportCloseReason) {
    const handlers = this.#handlers;
    this.#handlers = undefined;
    handlers?.onClose(reason);
  }
}
