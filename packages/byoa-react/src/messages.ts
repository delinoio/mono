// SPDX-License-Identifier: Apache-2.0
//
// All text of the components. An application replaces it with the `messages`
// property of the provider.
import { AccountKind } from "@delino/byoa-protocol/v1/agent_pb";
import { ErrorCode } from "@delino/byoa-protocol/v1/wire_pb";
import { AgentState, type AgentView } from "./agents.ts";
import type { ByoaError } from "./client.ts";
import { RunStatus, ToolCallStatus, ToolKind } from "./run-state.ts";

export interface Messages {
  setupTitle: string;
  loading: string;
  noAgents: string;
  checkAgain: string;
  setUp: string;
  update: string;
  showLogin: string;
  close: string;
  copy: string;
  copied: string;
  cancel: string;

  commandMissingTitle: string;
  commandMissingDetail: string;
  commandIncompatibleTitle: string;
  commandIncompatibleDetail: string;
  connectionFailedTitle: string;
  connectionFailedDetail: string;

  /** The line below the name of an agent. */
  agentStatus: (agent: AgentView) => string;
  installHint: (agent: string) => string;
  updateHint: (agent: string) => string;
  /** For an agent whose login BYOA does not start. */
  ownLoginHint: (agent: string) => string;

  logIn: string;
  loginStarting: string;
  loginBrowserHint: string;
  /** The agent opened the browser itself. */
  loginBrowserOpenedHint: string;
  loginCodeHint: string;
  openLoginPage: string;
  copyCode: string;
  loginError: (error: ByoaError, agent: string) => string;

  logOut: string;
  loggingOut: string;
  logOutHint: (agent: string) => string;
  keepLoggedIn: string;

  reasoning: string;
  output: string;
  truncated: string;
  workingDirectoryOutsideRun?: string;
  toolAction: (kind: ToolKind) => string;
  toolStatus: (status: ToolCallStatus) => string;
  permissionTitle: (agent: string, kind: ToolKind) => string;
  stop: string;
  runStatus: (
    status: RunStatus,
    agent: string,
    error: ByoaError | undefined,
  ) => string;
  /** Explains an ended run. Empty when the status says enough. */
  runDetail: (
    status: RunStatus,
    agent: string,
    error: ByoaError | undefined,
  ) => string;
}

export const defaultMessages: Messages = {
  setupTitle: "Choose an agent",
  loading: "Looking for your agents",
  noAgents: "This version of BYOA does not support any agents.",
  checkAgain: "Check again",
  setUp: "Set up",
  update: "Update",
  showLogin: "Log in",
  close: "Close",
  copy: "Copy",
  copied: "Copied",
  cancel: "Cancel",

  commandMissingTitle: "BYOA is not installed",
  commandMissingDetail:
    "This app uses the BYOA command to run your agents. Install it, then check again.",
  commandIncompatibleTitle: "BYOA needs an update",
  commandIncompatibleDetail:
    "The installed BYOA command does not work with this app. Update BYOA and this app, then check again.",
  connectionFailedTitle: "BYOA stopped",
  connectionFailedDetail:
    "The BYOA command did not start or ended unexpectedly. Check again to restart it.",

  agentStatus: ({ state, version, minimumVersion, account }) => {
    switch (state) {
      case AgentState.NotInstalled:
        return "Not installed";
      case AgentState.Incompatible:
        return `Version ${version} is too old. Update to ${minimumVersion} or later.`;
      case AgentState.LoggedOut:
        return "Not logged in";
      case AgentState.LoggingIn:
        return "Waiting for your login";
      case AgentState.Unknown:
        return "The login state is unknown";
      case AgentState.Ready: {
        const plan = account?.planName ? `${account.planName} plan` : "";
        const details = [plan, account?.displayName].filter(Boolean);
        if (details.length > 0) return details.join(", ");
        switch (account?.kind) {
          case AccountKind.SUBSCRIPTION:
            return "Subscription";
          case AccountKind.API_KEY:
            return "API key";
          default:
            return "Ready";
        }
      }
    }
  },
  installHint: () => "Run this command in a terminal, then check again.",
  updateHint: () => "Run this command in a terminal, then check again.",
  ownLoginHint: (agent) =>
    `${agent} handles its own login. Run this command in a terminal, then check again.`,

  logIn: "Log in",
  loginStarting: "Starting the login",
  loginBrowserHint: "Complete the login in your browser.",
  loginBrowserOpenedHint:
    "Complete the login in the browser window that opened. If no window opened, use the button.",
  loginCodeHint: "Open the login page and confirm this code.",
  openLoginPage: "Open login page",
  copyCode: "Copy code",
  loginError: (error, agent) => {
    switch (error.code) {
      case ErrorCode.LOGIN_FAILED:
        return `${agent} did not complete the login. Try again.`;
      case ErrorCode.LOGIN_IN_PROGRESS:
        return `A login or logout of ${agent} is already in progress. Complete or cancel it first.`;
      default:
        return `${agent} did not respond. Check again, then retry.`;
    }
  },

  logOut: "Log out",
  loggingOut: "Logging out",
  logOutHint: (agent) =>
    `Logging out here also logs you out of ${agent} in your terminal and other apps.`,
  keepLoggedIn: "Keep me logged in",

  reasoning: "Reasoning",
  output: "Output",
  truncated: "This was too long, so only part of it is shown.",
  workingDirectoryOutsideRun: "This tool is working outside the run directory.",
  toolAction: (kind) => {
    switch (kind) {
      case ToolKind.READ:
        return "Read";
      case ToolKind.EDIT:
        return "Edit";
      case ToolKind.SEARCH:
        return "Search";
      case ToolKind.EXECUTE:
        return "Run";
      case ToolKind.FETCH:
        return "Fetch";
      default:
        return "Use";
    }
  },
  toolStatus: (status) => {
    switch (status) {
      case ToolCallStatus.COMPLETED:
        return "Done";
      case ToolCallStatus.FAILED:
        return "Failed";
      case ToolCallStatus.IN_PROGRESS:
        return "Running";
      default:
        return "Waiting";
    }
  },
  permissionTitle: (agent, kind) => {
    switch (kind) {
      case ToolKind.EXECUTE:
        return `${agent} wants to run a command`;
      case ToolKind.EDIT:
        return `${agent} wants to change files`;
      case ToolKind.READ:
        return `${agent} wants to read files`;
      case ToolKind.FETCH:
        return `${agent} wants to use the network`;
      default:
        return `${agent} asks for permission`;
    }
  },
  stop: "Stop",
  runStatus: (status, agent, error) => {
    switch (status) {
      case RunStatus.Idle:
        return "";
      case RunStatus.Starting:
        return `Starting ${agent}`;
      case RunStatus.Running:
        return `${agent} is working`;
      case RunStatus.WaitingForPermission:
        return "Waiting for your answer";
      case RunStatus.Completed:
        return "Finished";
      case RunStatus.Refused:
        return "The model refused this request";
      case RunStatus.LimitReached:
        return `${agent} stopped at its own limit`;
      case RunStatus.Rejected:
        return `${agent} stopped after you rejected an action`;
      case RunStatus.Cancelled:
        return "You stopped this run";
      case RunStatus.Failed:
        return error?.code === ErrorCode.USAGE_LIMIT_REACHED
          ? `Your ${agent} plan has no usage left`
          : "The run failed";
    }
  },
  runDetail: (status, agent, error) => {
    switch (status) {
      case RunStatus.Cancelled:
        return `Changes that ${agent} already made stay in your files.`;
      case RunStatus.LimitReached:
        return "Send another message to continue.";
      case RunStatus.Failed:
        return failureDetail(agent, error);
      default:
        return "";
    }
  },
};

function failureDetail(agent: string, error: ByoaError | undefined): string {
  switch (error?.code) {
    case undefined:
      return "BYOA stopped before the run ended. Changes that were already made stay in your files.";
    case ErrorCode.USAGE_LIMIT_REACHED:
      return error.retryTime
        ? `You can run it again after ${formatTime(error.retryTime)}.`
        : "";
    case ErrorCode.LOGIN_REQUIRED:
      return `Log in to ${agent}, then run it again.`;
    case ErrorCode.AGENT_NOT_INSTALLED:
      return `${agent} is not installed.`;
    case ErrorCode.AGENT_INCOMPATIBLE:
      return `Update ${agent}, then run it again.`;
    case ErrorCode.NOT_FOUND:
      return `${agent} cannot continue this conversation. Start a new one.`;
    case ErrorCode.DIRECTORY_NOT_ALLOWED:
      return "This app does not permit runs in this folder.";
    case ErrorCode.AUTO_APPROVE_NOT_ALLOWED:
      return "This app does not permit runs without your approval.";
    case ErrorCode.INVALID_REQUEST:
      return `${agent} cannot run this request. Check the model and the folder.`;
    default:
      return `${agent} ended unexpectedly. Changes that it already made stay in your files.`;
  }
}

/** The time, with the date when it is not today. */
function formatTime(time: Date): string {
  const today = new Date().toDateString() === time.toDateString();
  return today
    ? time.toLocaleTimeString([], { timeStyle: "short" })
    : time.toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
}
