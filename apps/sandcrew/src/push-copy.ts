// SPDX-License-Identifier: Apache-2.0
import type { MessageKey } from "./i18n.ts";

const reasonKeys = {
  TURN_ENDED: "push.turnEnded",
  PERMISSION_REQUESTED: "push.permissionRequested",
  DEVICE_LOST: "push.deviceLost",
  RESTORE_FAILED: "push.restoreFailed",
  PAUSED_RETENTION_EXPIRED: "push.pausedRetentionExpired",
  BRIDGE_UNSUPPORTED: "push.bridgeUnsupported",
} as const satisfies Record<string, MessageKey>;

export const pushKeys = [
  ...Object.values(reasonKeys),
  "push.attention",
  "session.untitled",
] as const satisfies readonly MessageKey[];

export type PushCatalog = Record<(typeof pushKeys)[number], string>;

export function pushBodyKey(reason: unknown): keyof PushCatalog {
  if (typeof reason === "string" && Object.hasOwn(reasonKeys, reason)) {
    return reasonKeys[reason as keyof typeof reasonKeys];
  }
  return "push.attention";
}
