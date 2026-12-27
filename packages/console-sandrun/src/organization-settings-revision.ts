// SPDX-License-Identifier: Apache-2.0
import type { Organization } from "@delino/sandrun-protos/v1/organization_pb";

/**
 * Orders organization responses by `settings_revision`. A response whose
 * revision is zero comes from a control plane that reports no revision, so it
 * cannot be ordered against any other response.
 */
export function isNewerSettings(
  candidate: Organization,
  current: Organization | undefined,
): boolean {
  return (
    current !== undefined &&
    candidate.settingsRevision > 0n &&
    candidate.settingsRevision > current.settingsRevision
  );
}

/**
 * Returns `incoming` with the settings of `current` when `current` holds a
 * newer settings revision. A read that started before a save committed can
 * arrive after the save reply was applied. It still carries the other fields
 * of the organization (name and caller role), but not the older settings.
 */
export function keepNewestSettings(
  incoming: Organization,
  current: Organization | undefined,
): Organization {
  if (
    current === undefined ||
    incoming.settingsRevision <= 0n ||
    current.settingsRevision <= incoming.settingsRevision
  ) {
    return incoming;
  }
  return {
    ...incoming,
    settings: current.settings,
    settingsRevision: current.settingsRevision,
  };
}
