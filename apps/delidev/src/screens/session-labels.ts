// SPDX-License-Identifier: Apache-2.0
import {
  PermissionMode,
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { BadgeVariant } from "delino-ui/badge";
import type { MessageKey } from "../i18n.ts";

export const states: MessageKey[] = [
  "enum.unknown",
  "enum.sessionState.queued",
  "enum.sessionState.starting",
  "enum.sessionState.running",
  "enum.sessionState.waitingForInput",
  "enum.sessionState.pausing",
  "enum.sessionState.paused",
  "enum.sessionState.resumeQueued",
  "enum.sessionState.resuming",
  "enum.sessionState.disconnected",
  "enum.sessionState.ended",
];

/** The label of a session's permission policy. */
export function permissionModeKey(mode: PermissionMode): MessageKey {
  switch (mode) {
    case PermissionMode.ASK:
      return "enum.permissionMode.ask";
    case PermissionMode.READ_ONLY:
      return "enum.permissionMode.readOnly";
    default:
      return "enum.permissionMode.autoApprove";
  }
}

export const vendors: Record<number, string> = {
  [AgentVendor.CLAUDE_CODE]: "Claude Code",
  [AgentVendor.OPENAI_CODEX]: "OpenAI Codex",
};

export function sessionStateTone(state: SessionState): BadgeVariant {
  if (state === SessionState.RUNNING) return BadgeVariant.Success;
  if (state === SessionState.WAITING_FOR_INPUT) return BadgeVariant.Warning;
  if (state === SessionState.DISCONNECTED) return BadgeVariant.DangerSubtle;
  if (
    state === SessionState.QUEUED ||
    state === SessionState.STARTING ||
    state === SessionState.RESUME_QUEUED ||
    state === SessionState.RESUMING
  ) {
    return BadgeVariant.AccentSubtle;
  }
  return BadgeVariant.Neutral;
}
