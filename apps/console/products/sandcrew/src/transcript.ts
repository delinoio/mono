// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  AgentActivity,
  BridgeErrorKind,
  InputRejectionReason,
  PermissionOutcome,
  PermissionResponseSchema,
  StopReason,
  ToolCallStatus,
  ToolKind,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import type {
  ConfigOption,
  ContentBlock,
  PermissionOption,
  PermissionResponse,
  PlanEntry,
  SessionMode,
  ToolCallContent,
  ToolCallLocation,
  ToolCallUpdate,
} from "@delino/sandcrew-protos/v1/bridge_pb";
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import type { TranscriptEvent } from "@delino/sandcrew-protos/v1/session_pb";

/** The kinds of chat items that the chat view renders. */
export enum ChatItemKind {
  UserMessage = "user-message",
  AgentMessage = "agent-message",
  AgentThought = "agent-thought",
  ToolCall = "tool-call",
  Plan = "plan",
  Permission = "permission",
  TurnEnded = "turn-ended",
  ModeChanged = "mode-changed",
  BridgeError = "bridge-error",
  InputRejected = "input-rejected",
  AgentExited = "agent-exited",
  Unknown = "unknown",
}

/** A message, a thought: the content blocks of consecutive chunks. */
export interface ContentItem {
  kind:
    | ChatItemKind.UserMessage
    | ChatItemKind.AgentMessage
    | ChatItemKind.AgentThought;
  key: string;
  /** Adjacent text blocks are joined into one. */
  blocks: ContentBlock[];
}

export interface ToolCallItem {
  kind: ChatItemKind.ToolCall;
  key: string;
  toolCallId: string;
  title: string;
  toolKind: ToolKind;
  status: ToolCallStatus;
  content: ToolCallContent[];
  locations: ToolCallLocation[];
  rawInput: string;
  rawOutput: string;
}

export interface PlanItem {
  kind: ChatItemKind.Plan;
  key: string;
  entries: PlanEntry[];
}

export interface PermissionItem {
  kind: ChatItemKind.Permission;
  key: string;
  permissionRequestId: string;
  toolCallId: string;
  /** The title of the tool call, when the transcript has it. */
  toolTitle: string;
  options: PermissionOption[];
  /** Unset while the request waits for an answer. */
  response: PermissionResponse | undefined;
}

export interface TurnEndedItem {
  kind: ChatItemKind.TurnEnded;
  key: string;
  stopReason: StopReason;
}

export interface ModeChangedItem {
  kind: ChatItemKind.ModeChanged;
  key: string;
  modeName: string;
  permissionMode: PermissionMode;
}

export interface BridgeErrorItem {
  kind: ChatItemKind.BridgeError;
  key: string;
  errorKind: BridgeErrorKind;
  message: string;
}

export interface InputRejectedItem {
  kind: ChatItemKind.InputRejected;
  key: string;
  reason: InputRejectionReason;
}

export interface AgentExitedItem {
  kind: ChatItemKind.AgentExited;
  key: string;
  exitCode: number | undefined;
  signal: string | undefined;
}

export interface UnknownItem {
  kind: ChatItemKind.Unknown;
  key: string;
  sessionUpdate: string;
  rawJson: string;
}

export type ChatItem =
  | ContentItem
  | ToolCallItem
  | PlanItem
  | PermissionItem
  | TurnEndedItem
  | ModeChangedItem
  | BridgeErrorItem
  | InputRejectedItem
  | AgentExitedItem
  | UnknownItem;

/** The chat items and the agent state that the transcript describes. */
export interface Transcript {
  items: ChatItem[];
  /** Inbox IDs whose local receipt can be dismissed. */
  settledInputIds: ReadonlySet<string>;
  /** Inbox IDs whose old receipt is hidden until a bridge reports it queued again. */
  uncertainReceiptInputIds: ReadonlySet<string>;
  /** The latest activity that the bridge reported. */
  activity: AgentActivity;
  currentModeId: string;
  availableModes: SessionMode[];
  /**
   * True once a mode event arrived. An empty `availableModes` list and an
   * empty `currentModeId` after that event are an explicit clear, not a
   * missing update, so the session metadata must not supply modes again.
   */
  modeSnapshotSeen: boolean;
  configOptions: ConfigOption[];
  /**
   * True once a config options event arrived. An empty `configOptions` list
   * after that event is an explicit clear, not a missing update, so the
   * session metadata must not supply options again.
   */
  configOptionsSeen: boolean;
  /** Unset until the bridge reports a permission mode. */
  permissionMode: PermissionMode | undefined;
  /** IDs of permission requests without a response. */
  pendingPermissionIds: string[];
  /** The bridge could not install the agent (download or checksum). */
  agentInstallFailed: boolean;
  /** The greatest sequence of the events. */
  lastSequence: bigint;
}

const INSTALL_FAILURES: ReadonlySet<BridgeErrorKind> = new Set([
  BridgeErrorKind.AGENT_INSTALL_FAILED,
  BridgeErrorKind.CHECKSUM_MISMATCH,
]);

/** Appends a block, joining it to the previous text block. */
function appendBlock(blocks: ContentBlock[], block: ContentBlock | undefined) {
  if (block === undefined) return;
  const last = blocks.at(-1);
  if (
    block.block.case === "text" &&
    last !== undefined &&
    last.block.case === "text"
  ) {
    blocks[blocks.length - 1] = {
      ...last,
      block: { case: "text", value: last.block.value + block.block.value },
    };
    return;
  }
  blocks.push(block);
}

/**
 * Builds the chat items from transcript events. Events are applied in
 * sequence order; a repeated sequence is ignored, so a reconnect that sends
 * an event again does not duplicate it.
 */
export function buildTranscript(
  events: readonly TranscriptEvent[],
): Transcript {
  const sorted = [...events].sort((a, b) =>
    a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0,
  );
  const items: ChatItem[] = [];
  const toolCalls = new Map<string, ToolCallItem>();
  const permissions = new Map<string, PermissionItem>();
  const admittedInputIds = new Set<string>();
  const priorProcessInputIds = new Set<string>();
  const queuedPromptIds = new Set<string>();
  const unmatchedInputIds = new Set<string>();
  const possibleLegacyTurnInputIds = new Set<string>();
  const settledInputIds = new Set<string>();
  const uncertainReceiptInputIds = new Set<string>();
  const settleInput = (id: string) => {
    admittedInputIds.delete(id);
    priorProcessInputIds.delete(id);
    queuedPromptIds.delete(id);
    unmatchedInputIds.delete(id);
    possibleLegacyTurnInputIds.delete(id);
    uncertainReceiptInputIds.delete(id);
    settledInputIds.add(id);
  };
  const result: Transcript = {
    items,
    settledInputIds,
    uncertainReceiptInputIds,
    activity: AgentActivity.UNSPECIFIED,
    currentModeId: "",
    availableModes: [],
    modeSnapshotSeen: false,
    configOptions: [],
    configOptionsSeen: false,
    permissionMode: undefined,
    pendingPermissionIds: [],
    agentInstallFailed: false,
    lastSequence: 0n,
  };
  // Merges a tool call update into the tool call state. An update for an
  // unknown tool call adds the tool call at the current position.
  const applyToolCallUpdate = (update: ToolCallUpdate, key: string) => {
    let item = toolCalls.get(update.toolCallId);
    if (item === undefined) {
      item = {
        kind: ChatItemKind.ToolCall,
        key,
        toolCallId: update.toolCallId,
        title: "",
        toolKind: ToolKind.UNSPECIFIED,
        status: ToolCallStatus.UNSPECIFIED,
        content: [],
        locations: [],
        rawInput: "",
        rawOutput: "",
      };
      items.push(item);
      toolCalls.set(update.toolCallId, item);
    }
    const next: ToolCallItem = {
      ...item,
      title: update.title ?? item.title,
      toolKind: update.kind ?? item.toolKind,
      status: update.status ?? item.status,
      content: update.content?.items ?? item.content,
      locations: update.locations?.items ?? item.locations,
      rawInput: update.rawInput ?? item.rawInput,
      rawOutput: update.rawOutput ?? item.rawOutput,
    };
    items[items.indexOf(item)] = next;
    toolCalls.set(update.toolCallId, next);
  };
  let previous: bigint | undefined;
  let identifiedTurn = false;
  let endedUnidentifiedTurn = false;
  let awaitingPromptStart = false;
  let latestAdmissionId: string | undefined;
  let possibleLegacyStart: string | undefined;
  const recordLegacyStart = () => {
    if (possibleLegacyStart && unmatchedInputIds.delete(possibleLegacyStart)) {
      possibleLegacyTurnInputIds.add(possibleLegacyStart);
    }
    possibleLegacyStart = undefined;
  };
  for (const event of sorted) {
    if (event.sequence === previous) continue;
    previous = event.sequence;
    result.lastSequence = event.sequence;
    const key = `e${event.sequence}`;
    const e = event.event;
    switch (e.case) {
      case "userMessageChunk":
      case "agentMessageChunk":
      case "agentThoughtChunk": {
        if (e.case === "userMessageChunk") {
          if (e.value.promptInputId) {
            possibleLegacyStart = undefined;
            settleInput(e.value.promptInputId);
            identifiedTurn = true;
          } else if (awaitingPromptStart) {
            // An idle bridge can start the input it just accepted. A
            // follow-up without an idle transition comes from its queue.
            // Retain a single candidate in input order, ignoring the text.
            possibleLegacyStart =
              result.activity === AgentActivity.IDLE &&
              latestAdmissionId &&
              unmatchedInputIds.has(latestAdmissionId)
                ? latestAdmissionId
                : unmatchedInputIds.values().next().value;
          }
          awaitingPromptStart = false;
        }
        const kind =
          e.case === "userMessageChunk"
            ? ChatItemKind.UserMessage
            : e.case === "agentMessageChunk"
              ? ChatItemKind.AgentMessage
              : ChatItemKind.AgentThought;
        const last = items.at(-1);
        if (last !== undefined && last.kind === kind) {
          appendBlock(last.blocks, e.value.content);
        } else {
          const item: ContentItem = { kind, key, blocks: [] };
          appendBlock(item.blocks, e.value.content);
          items.push(item);
        }
        break;
      }
      case "toolCall": {
        const call = e.value;
        const existing = toolCalls.get(call.toolCallId);
        const item: ToolCallItem = {
          kind: ChatItemKind.ToolCall,
          key: existing?.key ?? key,
          toolCallId: call.toolCallId,
          title: call.title,
          toolKind: call.kind,
          status: call.status,
          content: call.content,
          locations: call.locations,
          rawInput: call.rawInput,
          // An omitted raw output defaults to an empty string on a full call.
          rawOutput: call.rawOutput || (existing?.rawOutput ?? ""),
        };
        if (existing === undefined) {
          items.push(item);
        } else {
          items[items.indexOf(existing)] = item;
        }
        toolCalls.set(call.toolCallId, item);
        break;
      }
      case "toolCallUpdate":
        applyToolCallUpdate(e.value, key);
        break;
      case "plan": {
        // A plan replaces the previous plan: show only the latest one. An
        // empty entry list clears the plan, so it leaves no Plan item.
        const old = items.findIndex((i) => i.kind === ChatItemKind.Plan);
        if (old !== -1) items.splice(old, 1);
        if (e.value.entries.length > 0) {
          items.push({
            kind: ChatItemKind.Plan,
            key,
            entries: e.value.entries,
          });
        }
        break;
      }
      case "permissionRequest": {
        const request = e.value;
        // The agent can send the tool call details only with the request,
        // without a separate tool call event: show them as the tool call.
        if (request.toolCall !== undefined) {
          applyToolCallUpdate(
            {
              ...request.toolCall,
              toolCallId: request.toolCall.toolCallId || request.toolCallId,
            },
            // The permission item below uses the event key.
            `${key}-tool`,
          );
        }
        const item: PermissionItem = {
          kind: ChatItemKind.Permission,
          key,
          permissionRequestId: request.permissionRequestId,
          toolCallId: request.toolCallId,
          toolTitle: toolCalls.get(request.toolCallId)?.title ?? "",
          options: request.options,
          response: undefined,
        };
        items.push(item);
        permissions.set(request.permissionRequestId, item);
        break;
      }
      case "permissionResponse": {
        const response = e.value;
        const item = permissions.get(response.permissionRequestId);
        if (
          latestAdmissionId &&
          item &&
          item.response === undefined &&
          response.outcome === PermissionOutcome.SELECTED &&
          !response.autoApproved
        ) {
          // The bridge accepts the explicit answer immediately before it
          // reports the selection. That input cannot open a queued turn.
          unmatchedInputIds.delete(latestAdmissionId);
        }
        if (item === undefined) {
          // An answer without its request still records the decision.
          const orphan: PermissionItem = {
            kind: ChatItemKind.Permission,
            key,
            permissionRequestId: response.permissionRequestId,
            toolCallId: "",
            toolTitle: "",
            options: [],
            response,
          };
          items.push(orphan);
          permissions.set(response.permissionRequestId, orphan);
        } else {
          const next = { ...item, response };
          items[items.indexOf(item)] = next;
          permissions.set(response.permissionRequestId, next);
        }
        break;
      }
      case "turnEnded":
        recordLegacyStart();
        awaitingPromptStart = true;
        endedUnidentifiedTurn ||= !identifiedTurn;
        identifiedTurn = false;
        items.push({
          kind: ChatItemKind.TurnEnded,
          key,
          stopReason: e.value.stopReason,
        });
        break;
      case "modeChanged": {
        const changed = e.value;
        if (changed.permissionInputId)
          unmatchedInputIds.delete(changed.permissionInputId);
        const modeChanged =
          result.currentModeId !== "" &&
          changed.currentModeId !== result.currentModeId;
        const permissionChanged =
          changed.permissionMode !== PermissionMode.UNSPECIFIED &&
          result.permissionMode !== undefined &&
          changed.permissionMode !== result.permissionMode;
        result.currentModeId = changed.currentModeId;
        result.availableModes = changed.availableModes;
        result.modeSnapshotSeen = true;
        if (changed.permissionMode !== PermissionMode.UNSPECIFIED) {
          result.permissionMode = changed.permissionMode;
        }
        if (modeChanged || permissionChanged) {
          items.push({
            kind: ChatItemKind.ModeChanged,
            key,
            modeName:
              changed.availableModes.find(
                (m) => m.modeId === changed.currentModeId,
              )?.name ?? changed.currentModeId,
            permissionMode: result.permissionMode ?? changed.permissionMode,
          });
        }
        break;
      }
      case "configOptions":
        result.configOptions = e.value.options;
        result.configOptionsSeen = true;
        break;
      case "sessionState":
        // A state of a newer protocol minor, or an unset one, keeps its
        // sequence but leaves the last known activity in effect. Replacing
        // that activity would end a running turn in the console, and with it
        // the Stop button, while the session still runs.
        if (isKnownActivity(e.value.state)) {
          result.activity = e.value.state;
          if (
            e.value.state === AgentActivity.WORKING ||
            e.value.state === AgentActivity.WAITING_FOR_PERMISSION
          ) {
            recordLegacyStart();
          }
          // An older bridge or collector can omit start and cancellation
          // metadata. IDLE proves this process drained the inputs it admitted.
          if (e.value.state === AgentActivity.IDLE) {
            latestAdmissionId = undefined;
            possibleLegacyStart = undefined;
            awaitingPromptStart = true;
            for (const id of admittedInputIds) settleInput(id);
            // Recovery does not repeat input acceptance. If the bridge or
            // collector omitted turn identities, dismiss the old process's
            // receipts once an unidentified turn has ended and the queue is
            // idle. Startup idle and an identified turn give no such signal.
            if (endedUnidentifiedTurn) {
              for (const id of priorProcessInputIds) settleInput(id);
            }
            endedUnidentifiedTurn = false;
          }
        }
        break;
      case "bridgeError":
        if (INSTALL_FAILURES.has(e.value.kind)) {
          result.agentInstallFailed = true;
        }
        items.push({
          kind: ChatItemKind.BridgeError,
          key,
          errorKind: e.value.kind,
          message: e.value.message,
        });
        break;
      case "inputRejected":
        settleInput(e.value.inputId);
        items.push({
          kind: ChatItemKind.InputRejected,
          key,
          reason: e.value.reason,
        });
        break;
      case "agentExited":
        items.push({
          kind: ChatItemKind.AgentExited,
          key,
          exitCode: e.value.exitCodeUnsigned,
          signal:
            e.value.result.case === "signal" ? e.value.result.value : undefined,
        });
        break;
      case "unknownUpdate":
        items.push({
          kind: ChatItemKind.Unknown,
          key,
          sessionUpdate: e.value.sessionUpdate,
          rawJson: e.value.rawJson,
        });
        break;
      case "hello":
        // Keep old admissions separate from the new process's queue. Its
        // startup idle must not dismiss them, and its Stop only drops the
        // prompts it reports queuing.
        for (const id of admittedInputIds) priorProcessInputIds.add(id);
        admittedInputIds.clear();
        queuedPromptIds.clear();
        // The old transcript cannot confirm whether a candidate was
        // delivered. Stop showing its notice without settling the input.
        for (const id of possibleLegacyTurnInputIds)
          uncertainReceiptInputIds.add(id);
        possibleLegacyTurnInputIds.clear();
        latestAdmissionId = undefined;
        possibleLegacyStart = undefined;
        awaitingPromptStart = false;
        identifiedTurn = false;
        endedUnidentifiedTurn = false;
        // A hello starts a new bridge process. The collector drops the
        // requests that the previous process left open, so the API rejects an
        // answer to them: close each one as cancelled instead of leaving its
        // buttons actionable. A request that follows the hello is not affected.
        // Tool call IDs are scoped to one bridge process, so a later tool call
        // that reuses an ID must add a new item and must not overwrite or
        // inherit the output of the earlier process's tool call.
        toolCalls.clear();
        for (const [id, item] of permissions) {
          if (item.response !== undefined) continue;
          const next: PermissionItem = {
            ...item,
            response: create(PermissionResponseSchema, {
              permissionRequestId: id,
              outcome: PermissionOutcome.CANCELLED,
            }),
          };
          items[items.indexOf(item)] = next;
          permissions.set(id, next);
        }
        break;
      case "agentReady":
        break;
      case "inputAccepted":
        admittedInputIds.add(e.value.inputId);
        if (e.value.droppedQueuedPrompts) {
          for (const id of queuedPromptIds) settleInput(id);
        } else if (!settledInputIds.has(e.value.inputId)) {
          latestAdmissionId = e.value.inputId;
          unmatchedInputIds.add(e.value.inputId);
        }
        break;
      case "promptQueued":
        admittedInputIds.add(e.value.inputId);
        queuedPromptIds.add(e.value.inputId);
        uncertainReceiptInputIds.delete(e.value.inputId);
        possibleLegacyTurnInputIds.delete(e.value.inputId);
        if (!settledInputIds.has(e.value.inputId))
          unmatchedInputIds.add(e.value.inputId);
        break;
      case undefined:
        // These cases keep their sequence and show no chat content.
        break;
    }
  }
  result.pendingPermissionIds = [...permissions.values()]
    .filter((p) => p.response === undefined)
    .map((p) => p.permissionRequestId);
  return result;
}

/**
 * Whether the console recognizes an activity that the bridge reported. The
 * unset value and a value that a newer protocol minor added are not known.
 */
function isKnownActivity(activity: AgentActivity): boolean {
  return (
    activity !== AgentActivity.UNSPECIFIED &&
    AgentActivity[activity] !== undefined
  );
}

/** Whether the agent works on a turn that the user can stop. */
export function isTurnRunning(transcript: Transcript): boolean {
  return (
    transcript.activity === AgentActivity.WORKING ||
    transcript.activity === AgentActivity.WAITING_FOR_PERMISSION
  );
}

/**
 * Adds events to a list ordered by sequence, ignoring sequences that it
 * already holds. Returns the same array when nothing changed.
 */
export function mergeEvents(
  current: readonly TranscriptEvent[],
  added: readonly TranscriptEvent[],
): readonly TranscriptEvent[] {
  if (added.length === 0) return current;
  const known = new Set(current.map((e) => e.sequence));
  const fresh = added.filter((e) => {
    if (known.has(e.sequence)) return false;
    known.add(e.sequence);
    return true;
  });
  if (fresh.length === 0) return current;
  return [...current, ...fresh].sort((a, b) =>
    a.sequence < b.sequence ? -1 : a.sequence > b.sequence ? 1 : 0,
  );
}
