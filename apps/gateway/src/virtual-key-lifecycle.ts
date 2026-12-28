// SPDX-License-Identifier: Apache-2.0
import { useEffect, useReducer } from "react";
import { asArray, isZeroTime } from "./format";
import type { Values } from "./operations";

export enum VirtualKeyStatus {
  Active,
  Expired,
  Revoked,
  ParentUnavailable,
}

function deadline(value: unknown) {
  return isZeroTime(value) ? Infinity : Date.parse(String(value));
}

export function isKeyVersionActive(version: Values, now: number) {
  return now < deadline(version.RevokedAt);
}

function ownKeyStatus(key: Values, now: number): VirtualKeyStatus {
  if (!isZeroTime(key.RevokedAt)) return VirtualKeyStatus.Revoked;
  if (!(now < deadline(key.ExpiresAt))) return VirtualKeyStatus.Expired;
  return asArray<Values>(key.Versions).some((version) =>
    isKeyVersionActive(version, now),
  )
    ? VirtualKeyStatus.Active
    : VirtualKeyStatus.Revoked;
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
  const [, update] = useReducer((value: number) => value + 1, 0);
  const now = Date.now();
  let next = Infinity;
  function consider(value: unknown) {
    const time = deadline(value);
    if (time > now && time < next) next = time;
  }
  for (const key of keys) {
    consider(key.ExpiresAt);
    for (const version of asArray<Values>(key.Versions)) {
      consider(version.RevokedAt);
    }
  }

  useEffect(() => {
    if (next === Infinity) return;
    let timer: ReturnType<typeof setTimeout>;
    function schedule() {
      // Browser timeouts accept at most a signed 32-bit delay.
      timer = setTimeout(
        () => {
          if (Date.now() >= next) update();
          else schedule();
        },
        Math.min(Math.max(next - Date.now(), 0), 2 ** 31 - 1),
      );
    }
    schedule();
    return () => clearTimeout(timer);
  }, [next]);

  return now;
}
