// SPDX-License-Identifier: Apache-2.0
//
// The React components of BYOA. The owning contract is
// docs/packages-byoa-react-foundation.md.
export { AgentSetup, type AgentSetupProps } from "./agent-setup.tsx";
export { AgentState, type AgentView, agentName, Platform } from "./agents.ts";
export {
  ByoaError,
  type ClientOptions,
  ConnectionStatus,
  type LoginAttempt,
} from "./client.ts";
export {
  type AgentsResult,
  type LoginResult,
  type RunRequest,
  type RunResult,
  useAgents,
  useLogin,
  useRun,
} from "./hooks.ts";
export { defaultMessages, type Messages } from "./messages.ts";
export * as Agent from "./parts/agent.tsx";
export type { PartProps } from "./parts/element.tsx";
export * as Login from "./parts/login.tsx";
export * as Run from "./parts/run.tsx";
export * as Setup from "./parts/setup.tsx";
export { ByoaProvider, type ByoaProviderProps } from "./provider.tsx";
export {
  type PermissionView,
  type RunItem,
  RunItemType,
  type RunState,
  RunStatus,
  type ToolCallView,
} from "./run-state.ts";
export { RunView, type RunViewProps } from "./run-view.tsx";
export {
  AccountKind,
  Agent as AgentId,
  LoginMethod,
} from "@delino/byoa-protocol/v1/agent_pb";
export {
  PermissionOptionKind,
  ToolCallStatus,
  ToolKind,
} from "@delino/byoa-protocol/v1/run_pb";
export { ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
