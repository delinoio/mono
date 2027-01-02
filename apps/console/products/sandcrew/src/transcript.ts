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
import { agentChoiceLabel } from "./agent-choice-labels.ts";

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
  /** Inbox IDs of prompts that the bridge reports queued and has not started or settled. */
  queuedInputIds: ReadonlySet<string>;
  /**
   * Counts prompt starts, turn ends and bridge process starts. A confirmation
   * for one active turn is dismissed when this boundary advances.
   */
  turnBoundary: number;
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
  /**
   * Unset until a mode event reports a permission mode. An explicit empty
   * mode snapshot sets UNSPECIFIED, which clears the previous selection and
   * stops the session metadata from supplying it.
   */
  permissionMode: PermissionMode | undefined;
  /** IDs of permission requests without a response. */
  pendingPermissionIds: string[];
  /** The bridge could not install the agent (download or checksum). */
  agentInstallFailed: boolean;
  /** The greatest sequence of the events. */
  lastSequence: bigint;
  /**
   * Number of `turn_ended` events. The next queued turn starts immediately
   * after `turn_ended` while activity stays `WORKING`, so this count
   * identifies the current transcript turn independently of activity.
   */
  turnEndedCount: number;
  /**
   * Number of bridge `hello` events. Each bridge process starts with a
   * `hello`, and a replacement process can start another turn before the
   * stopped turn emits `turn_ended`, so this count marks a turn boundary.
   */
  bridgeGeneration: number;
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
  // Permission requests of the current bridge process. A permission item of
  // an earlier process keeps its title when a later process reuses the tool
  // call ID.
  const currentPermissionIds = new Set<string>();
  const admittedInputIds = new Set<string>();
  const queuedPromptIds = new Set<string>();
  const admissionSequences = new Map<string, bigint>();
  const settledInputIds = new Set<string>();
  const uncertainReceiptInputIds = new Set<string>();
  const settleInput = (id: string) => {
    admittedInputIds.delete(id);
    queuedPromptIds.delete(id);
    admissionSequences.delete(id);
    uncertainReceiptInputIds.delete(id);
    settledInputIds.add(id);
  };
  const recordAdmission = (id: string, sequence: bigint) => {
    if (settledInputIds.has(id)) return;
    admittedInputIds.add(id);
    // Keep the map ordered by the most recent evidence for each admission.
    admissionSequences.delete(id);
    admissionSequences.set(id, sequence);
  };
  const hideUncertainReceipts = (turnStart: bigint | undefined) => {
    if (turnStart === undefined) return;
    // A legacy acceptance can represent a prompt or a control input. At
    // most we know which admissions could have preceded this turn. Hide
    // those notices without settling any input or matching by text.
    for (const [id, admittedAt] of admissionSequences) {
      if (admittedAt >= turnStart) break;
      uncertainReceiptInputIds.add(id);
      admissionSequences.delete(id);
    }
  };
  let turnBoundary = 0;
  const result: Transcript = {
    items,
    settledInputIds,
    queuedInputIds: queuedPromptIds,
    turnBoundary,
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
    turnEndedCount: 0,
    bridgeGeneration: 0,
  };
  // A permission prompt shows the title of its tool call. The agent can send
  // the title with the permission request and change it in a later tool
  // update, so a prompt of the current bridge process follows the tool card's
  // title instead of keeping the first value it received.
  const syncPermissionTitles = (toolCallId: string, title: string) => {
    if (toolCallId === "") return;
    for (const [id, item] of permissions) {
      if (
        !currentPermissionIds.has(id) ||
        item.toolCallId !== toolCallId ||
        item.toolTitle === title
      ) {
        continue;
      }
      const next: PermissionItem = { ...item, toolTitle: title };
      items[items.indexOf(item)] = next;
      permissions.set(id, next);
    }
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
    if (next.title !== item.title) {
      syncPermissionTitles(update.toolCallId, next.title);
    }
  };
  let previous: bigint | undefined;
  let activityAtPromptBoundary: AgentActivity | undefined;
  let possibleLegacyStart: bigint | undefined;
  let activeLegacyStart: bigint | undefined;
  let endedLegacyStart: bigint | undefined;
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
            turnBoundary += 1;
            possibleLegacyStart = undefined;
            activeLegacyStart = undefined;
            settleInput(e.value.promptInputId);
          } else if (activityAtPromptBoundary === AgentActivity.WORKING) {
            // Queued turns can start directly after turnEnded without a new
            // WORKING event. Keep that start even if the bridge stops here.
            activeLegacyStart = event.sequence;
          } else if (activityAtPromptBoundary !== undefined) {
            possibleLegacyStart = event.sequence;
          }
          activityAtPromptBoundary = undefined;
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
        if (existing === undefined || existing.title !== item.title) {
          syncPermissionTitles(call.toolCallId, item.title);
        }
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
        currentPermissionIds.add(request.permissionRequestId);
        break;
      }
      case "permissionResponse": {
        const response = e.value;
        const item = permissions.get(response.permissionRequestId);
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
        turnBoundary += 1;
        endedLegacyStart =
          activeLegacyStart ?? possibleLegacyStart ?? endedLegacyStart;
        possibleLegacyStart = undefined;
        activeLegacyStart = undefined;
        activityAtPromptBoundary = result.activity;
        result.turnEndedCount += 1;
        items.push({
          kind: ChatItemKind.TurnEnded,
          key,
          stopReason: e.value.stopReason,
        });
        break;
      case "modeChanged": {
        const changed = e.value;
        const emptyModeSnapshot =
          changed.currentModeId === "" && changed.availableModes.length === 0;
        // The first mode event is the initial snapshot. A later event is a
        // change even when the snapshot reported an empty current mode.
        const modeChanged =
          result.modeSnapshotSeen &&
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
        } else if (emptyModeSnapshot) {
          // An explicit empty mode snapshot clears the previous permission
          // selection instead of restoring the session metadata value.
          result.permissionMode = PermissionMode.UNSPECIFIED;
        }
        if (modeChanged || permissionChanged) {
          const currentMode = changed.availableModes.find(
            (mode) => mode.modeId === changed.currentModeId,
          );
          // An explicit clear has no selected mode. Every other selection
          // names its mode by display name, or by ID when the name is empty.
          const modeName =
            changed.currentModeId === ""
              ? ""
              : agentChoiceLabel({
                  id: changed.currentModeId,
                  name: currentMode?.name ?? "",
                  description: currentMode?.description ?? "",
                });
          items.push({
            kind: ChatItemKind.ModeChanged,
            key,
            modeName,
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
            activeLegacyStart ??= possibleLegacyStart;
            possibleLegacyStart = undefined;
          }
          // An older bridge or collector can omit start and cancellation
          // metadata. IDLE proves this process drained the inputs it admitted.
          if (e.value.state === AgentActivity.IDLE) {
            possibleLegacyStart = undefined;
            activeLegacyStart = undefined;
            activityAtPromptBoundary = AgentActivity.IDLE;
            for (const id of admittedInputIds) settleInput(id);
            // Recovery does not repeat the old acceptance. Startup idle
            // leaves earlier notices alone until a legacy turn has ended.
            hideUncertainReceipts(endedLegacyStart);
            endedLegacyStart = undefined;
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
        // The agent process is gone, so the old working state has no turn for
        // Stop even while session metadata catches up after a disconnect.
        result.activity = AgentActivity.IDLE;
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
        // A new bridge process cannot cancel a turn of the previous process.
        turnBoundary += 1;
        // Keep old admissions separate from the new process's queue. Its
        // startup idle must not dismiss them, and its Stop only drops the
        // prompts it reports queuing.
        result.bridgeGeneration += 1;
        admittedInputIds.clear();
        queuedPromptIds.clear();
        hideUncertainReceipts(activeLegacyStart ?? endedLegacyStart);
        possibleLegacyStart = undefined;
        activeLegacyStart = undefined;
        endedLegacyStart = undefined;
        activityAtPromptBoundary = undefined;
        // A hello starts a new bridge process. The collector drops the
        // requests that the previous process left open, so the API rejects an
        // answer to them: close each one as cancelled instead of leaving its
        // buttons actionable. A request that follows the hello is not affected.
        // Tool call IDs are scoped to one bridge process, so a later tool call
        // that reuses an ID must add a new item and must not overwrite or
        // inherit the output of the earlier process's tool call, and its
        // title must not change the permission prompts of the earlier process.
        toolCalls.clear();
        currentPermissionIds.clear();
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
        if (e.value.droppedQueuedPrompts) {
          // An accepted cancellation drops every prompt waiting behind the
          // active turn. Older bridges report only admission, so settle the
          // admitted inputs as well as the explicitly queued prompts.
          for (const id of new Set([...queuedPromptIds, ...admittedInputIds])) {
            settleInput(id);
          }
        } else {
          recordAdmission(e.value.inputId, event.sequence);
        }
        break;
      case "promptQueued":
        recordAdmission(e.value.inputId, event.sequence);
        queuedPromptIds.add(e.value.inputId);
        uncertainReceiptInputIds.delete(e.value.inputId);
        break;
      case undefined:
        // These cases keep their sequence and show no chat content.
        break;
    }
  }
  result.pendingPermissionIds = [...permissions.values()]
    .filter((p) => p.response === undefined)
    .map((p) => p.permissionRequestId);
  result.turnBoundary = turnBoundary;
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
