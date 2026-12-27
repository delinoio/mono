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

/**
 * Selects the notification title. The server sends the session label only
 * when the user set one; an omitted or empty label is the unlabeled form, for
 * which the title is the generated, localized text of the receiving locale. A
 * user label is kept as is, even when it equals the English generated text.
 */
export function pushTitle(
  label: unknown,
  catalog: Pick<PushCatalog, "session.untitled">,
): string {
  return typeof label === "string" && label !== ""
    ? label
    : catalog["session.untitled"];
}
