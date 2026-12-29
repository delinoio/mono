// SPDX-License-Identifier: Apache-2.0
//
// The state of one run as plain values, and how each event changes it.
import {
  type FileDiff,
  type PermissionOption,
  PermissionOptionKind,
  type RunEvent,
  RunOutcome,
  type ToolCall,
  ToolCallStatus,
  ToolKind,
} from "@delino/byoa-protocol/v1/run_pb";
import type { ByoaError } from "./client.ts";

export enum RunStatus {
  Idle = "idle",
  /** The request was sent, and the agent did not start yet. */
  Starting = "starting",
  Running = "running",
  /** At least one permission request is open. */
  WaitingForPermission = "waiting-for-permission",
  Completed = "completed",
  /** The model refused the request. */
  Refused = "refused",
  /** The agent stopped at its own limit of tokens or steps. */
  LimitReached = "limit-reached",
  /** The agent stopped after the user rejected an action. */
  Rejected = "rejected",
  /** The user stopped the run. */
  Cancelled = "cancelled",
  Failed = "failed",
}

export enum RunItemType {
  Message = "message",
  Reasoning = "reasoning",
  ToolCall = "tool-call",
}

export type RunItem =
  | { type: RunItemType.Message; id: string; text: string }
  | { type: RunItemType.Reasoning; id: string; text: string }
  | { type: RunItemType.ToolCall; id: string; call: ToolCallView };

export interface ToolCallView {
  id: string;
  title: string;
  kind: ToolKind;
  status: ToolCallStatus;
  command: string;
  paths: readonly string[];
  diffs: readonly { path: string; unifiedDiff: string }[];
  output: string;
  truncated: boolean;
  workingDirectory?: string;
  workingDirectoryOutsideRun?: boolean;
}

export interface PermissionView {
  id: string;
  call: ToolCallView;
  reason: string;
  options: readonly { id: string; label: string; kind: PermissionOptionKind }[];
}

export interface RunState {
  status: RunStatus;
  /** Empty until the agent started. A later run can continue it. */
  sessionId: string;
  model: string;
  /** The output in the order of the agent. */
  items: readonly RunItem[];
  /** The open permission requests. */
  permissions: readonly PermissionView[];
  /** Set when the status is `Failed`. */
  error: ByoaError | undefined;
}

export const idleRun: RunState = {
  status: RunStatus.Idle,
  sessionId: "",
  model: "",
  items: [],
  permissions: [],
  error: undefined,
};

export function isActive(status: RunStatus): boolean {
  return (
    status === RunStatus.Starting ||
    status === RunStatus.Running ||
    status === RunStatus.WaitingForPermission
  );
}

/** Applies an event. An unknown event does not change the state. */
export function applyRunEvent(state: RunState, event: RunEvent): RunState {
  const body = event.event;
  switch (body.case) {
    case "started":
      return {
        ...state,
        status: RunStatus.Running,
        sessionId: body.value.sessionId,
        model: body.value.model,
      };
    case "messageChunk":
      return appendText(state, RunItemType.Message, body.value);
    case "reasoningChunk":
      return appendText(state, RunItemType.Reasoning, body.value);
    case "toolCall": {
      const item: RunItem = {
        type: RunItemType.ToolCall,
        id: body.value.toolCallId,
        call: toolCallView(body.value),
      };
      return { ...state, items: replaceItem(state.items, item) };
    }
    case "permissionRequest": {
      const { permissionRequestId, toolCall, reason, options } = body.value;
      if (!toolCall) return state;
      const permission: PermissionView = {
        id: permissionRequestId,
        call: toolCallView(toolCall),
        reason,
        options: options.map(optionView),
      };
      return withPermissions(state, [...state.permissions, permission]);
    }
    case "permissionResolved": {
      const { permissionRequestId } = body.value;
      return withPermissions(
        state,
        state.permissions.filter(({ id }) => id !== permissionRequestId),
      );
    }
    default:
      return state;
  }
}

/** The state after the final message of the run. */
export function finishRun(
  state: RunState,
  status: RunStatus,
  error?: ByoaError,
): RunState {
  // A tool call that has no end now never gets one.
  const items = state.items.map((item) =>
    item.type === RunItemType.ToolCall && isOpen(item.call.status)
      ? { ...item, call: { ...item.call, status: ToolCallStatus.FAILED } }
      : item,
  );
  return { ...state, items, status, error, permissions: [] };
}

export function statusOfOutcome(outcome: RunOutcome): RunStatus {
  switch (outcome) {
    case RunOutcome.REFUSED:
      return RunStatus.Refused;
    case RunOutcome.LIMIT_REACHED:
      return RunStatus.LimitReached;
    case RunOutcome.REJECTED:
      return RunStatus.Rejected;
    default:
      return RunStatus.Completed;
  }
}

export function isOpen(status: ToolCallStatus): boolean {
  return (
    status === ToolCallStatus.PENDING || status === ToolCallStatus.IN_PROGRESS
  );
}

function withPermissions(
  state: RunState,
  permissions: readonly PermissionView[],
): RunState {
  return {
    ...state,
    permissions,
    status:
      permissions.length > 0
        ? RunStatus.WaitingForPermission
        : RunStatus.Running,
  };
}

function appendText(
  state: RunState,
  type: RunItemType.Message | RunItemType.Reasoning,
  { textId: id, text }: { textId: string; text: string },
): RunState {
  const known = state.items.findLast(
    (item) => item.type === type && item.id === id,
  );
  const before = known && "text" in known ? known.text : "";
  return {
    ...state,
    items: replaceItem(state.items, { type, id, text: before + text }),
  };
}

function replaceItem(items: readonly RunItem[], item: RunItem): RunItem[] {
  const index = items.findLastIndex(
    ({ type, id }) => type === item.type && id === item.id,
  );
  return index < 0 ? [...items, item] : items.with(index, item);
}

/** The name of an enum value for a `data-` attribute, such as `allow-once`. */
export function enumName(
  type: Record<number, string | undefined>,
  value: number,
): string {
  return (type[value] ?? "unspecified").toLowerCase().replaceAll("_", "-");
}

function toolCallView(call: ToolCall): ToolCallView {
  const { toolCallId: id, title, kind, status, command } = call;
  const {
    paths,
    output,
    truncated,
    workingDirectory,
    workingDirectoryOutsideRun,
  } = call;
  return {
    id,
    title,
    kind,
    status,
    command,
    paths,
    diffs: call.diffs.map(({ path, unifiedDiff }: FileDiff) => ({
      path,
      unifiedDiff,
    })),
    output,
    truncated,
    workingDirectory: sanitizePath(workingDirectory),
    workingDirectoryOutsideRun,
  };
}

function sanitizePath(path: string): string {
  return path.replace(
    /[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g,
    "",
  );
}

function optionView({ optionId: id, label, kind }: PermissionOption) {
  return { id, label, kind };
}

export { ToolCallStatus, ToolKind };
