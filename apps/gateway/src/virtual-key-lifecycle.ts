// SPDX-License-Identifier: Apache-2.0
import { asArray, isZeroTime } from "./format";
import type { Values } from "./operations";
import { deadline, useRefreshAt } from "./refresh-at";

export enum VirtualKeyStatus {
  Active,
  Expired,
  Revoked,
  ParentUnavailable,
}

export function isKeyVersionActive(version: Values, now: number) {
  return now < deadline(version.RevokedAt);
}

function ownKeyStatus(key: Values, now: number): VirtualKeyStatus {
  if (!isZeroTime(key.RevokedAt)) return VirtualKeyStatus.Revoked;
  const versions = asArray<Values>(key.Versions);
  const hasActiveVersion = versions.some((version) =>
    isKeyVersionActive(version, now),
  );
  if (versions.length > 0 && !hasActiveVersion) return VirtualKeyStatus.Revoked;
  if (!(now < deadline(key.ExpiresAt))) return VirtualKeyStatus.Expired;
  return hasActiveVersion ? VirtualKeyStatus.Active : VirtualKeyStatus.Revoked;
}

export function virtualKeyStatus(
  key: Values,
  byId: ReadonlyMap<string, Values>,
  now: number,
): VirtualKeyStatus {
  const status = ownKeyStatus(key, now);
  if (status !== VirtualKeyStatus.Active || !key.ParentID) return status;
  const parent = byId.get(String(key.ParentID));
  // Derived keys require an active primary key owned by the same identity.
  if (
    !parent ||
    parent.ParentID ||
    parent.Owner !== key.Owner ||
    ownKeyStatus(parent, now) !== VirtualKeyStatus.Active
  ) {
    return VirtualKeyStatus.ParentUnavailable;
  }
  return status;
}

export function virtualKeysById(rows: readonly Values[]) {
  return new Map(rows.map((row) => [String(row.ID ?? ""), row]));
}

export function useVirtualKeyClock(keys: readonly Values[] = []) {
  return useRefreshAt(
    keys.flatMap((key) => [
      deadline(key.ExpiresAt),
      ...asArray<Values>(key.Versions).map((version) =>
        deadline(version.RevokedAt),
      ),
    ]),
  );
}
