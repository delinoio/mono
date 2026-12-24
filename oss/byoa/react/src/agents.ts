// SPDX-License-Identifier: Apache-2.0
//
// What the UI knows about each agent: its name and the commands that the user
// runs in a terminal. BYOA never runs these commands itself.
import {
  type Account,
  Agent,
  AgentCapability,
  type AgentStatus,
  InstallState,
  type LoginMethod,
  LoginState,
} from "@delino/byoa-protocol/v1/agent_pb";

export enum Platform {
  MacOS = "macos",
  Linux = "linux",
  Windows = "windows",
}

/** The platform of the browser. */
export function detectPlatform(): Platform {
  const name = globalThis.navigator?.platform ?? "";
  if (/^mac|^iphone|^ipad/i.test(name)) return Platform.MacOS;
  if (/^win/i.test(name)) return Platform.Windows;
  return Platform.Linux;
}

interface AgentGuide {
  name: string;
  install: Record<Platform, string>;
  update: string;
  /** The login command of the agent itself. */
  login: string;
}

const script = (unix: string, windows: string) => ({
  [Platform.MacOS]: unix,
  [Platform.Linux]: unix,
  [Platform.Windows]: windows,
});

// The commands come from the official documentation of each agent.
const guides: ReadonlyMap<Agent, AgentGuide> = new Map([
  [
    Agent.CODEX,
    {
      name: "Codex",
      install: script(
        "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
        "irm https://chatgpt.com/codex/install.ps1 | iex",
      ),
      update: "codex update",
      login: "codex login",
    },
  ],
  [
    Agent.CLAUDE_CODE,
    {
      name: "Claude Code",
      install: script(
        "curl -fsSL https://claude.ai/install.sh | bash",
        "irm https://claude.ai/install.ps1 | iex",
      ),
      update: "claude update",
      login: "claude auth login",
    },
  ],
  [
    Agent.GROK,
    {
      name: "Grok",
      install: script(
        "curl -fsSL https://x.ai/cli/install.sh | bash",
        "irm https://x.ai/cli/install.ps1 | iex",
      ),
      update: "grok update",
      login: "grok login",
    },
  ],
  [
    Agent.ANTIGRAVITY,
    {
      name: "Antigravity",
      install: script(
        "curl -fsSL https://antigravity.google/cli/install.sh | bash",
        "irm https://antigravity.google/cli/install.ps1 | iex",
      ),
      update: "agy update",
      login: "agy login",
    },
  ],
  [
    Agent.OPENCODE,
    {
      name: "OpenCode",
      install: script(
        "curl -fsSL https://opencode.ai/install | bash",
        "npm install -g opencode-ai",
      ),
      update: "opencode upgrade",
      login: "opencode auth login",
    },
  ],
]);

/** Undefined for an agent of a newer protocol version. */
export function agentGuide(agent: Agent): AgentGuide | undefined {
  return guides.get(agent);
}

export function agentName(agent: Agent): string {
  return guides.get(agent)?.name ?? Agent[agent] ?? String(agent);
}

/** What the user must do before an agent can run. */
export enum AgentState {
  NotInstalled = "not-installed",
  Incompatible = "incompatible",
  LoggedOut = "logged-out",
  LoggingIn = "logging-in",
  Ready = "ready",
  /** `byoa` could not read the login state. */
  Unknown = "unknown",
}

export interface AgentView {
  agent: Agent;
  name: string;
  state: AgentState;
  /** Empty when it is unknown. */
  version: string;
  minimumVersion: string;
  /** Set when the state is `Ready`. */
  account: Account | undefined;
  /** Empty when the user logs in with the agent itself. */
  loginMethods: readonly LoginMethod[];
  canLogOut: boolean;
}

export function agentView(status: AgentStatus, loggingIn: boolean): AgentView {
  return {
    agent: status.agent,
    name: agentName(status.agent),
    state: stateOf(status, loggingIn),
    version: status.version,
    minimumVersion: status.minimumVersion,
    account: status.account,
    loginMethods: status.loginMethods,
    canLogOut: status.capabilities.includes(AgentCapability.LOGOUT),
  };
}

function stateOf(status: AgentStatus, loggingIn: boolean): AgentState {
  if (status.installState === InstallState.NOT_INSTALLED) {
    return AgentState.NotInstalled;
  }
  if (status.installState === InstallState.INCOMPATIBLE) {
    return AgentState.Incompatible;
  }
  if (loggingIn) return AgentState.LoggingIn;
  switch (status.loginState) {
    case LoginState.LOGGED_IN:
      return AgentState.Ready;
    case LoginState.LOGGED_OUT:
      return AgentState.LoggedOut;
    default:
      return AgentState.Unknown;
  }
}
