// SPDX-License-Identifier: Apache-2.0
import { decodeAccessToken } from "@logto/react";

type SessionIdentity = { issuer: string; subject: string };

function tokenIdentity(token: string | null, appId: string) {
  if (!token || !/^[\w-]+\.[\w-]+\.[\w-]+$/.test(token)) return undefined;
  // The SDK exposes this JWT decoder for access tokens. Read the claims shared
  // with ID tokens to compare sessions whose tokens the SDK has already stored.
  const { iss, sub, aud, iat, exp } = decodeAccessToken(token);
  if (
    !iss ||
    !sub ||
    aud !== appId ||
    iat == null ||
    exp == null ||
    !(exp > iat)
  )
    return undefined;
  return { issuer: iss, subject: sub };
}

export function readStoredSessionIdentity(idTokenKey: string, appId: string) {
  try {
    return tokenIdentity(window.localStorage.getItem(idTokenKey), appId);
  } catch {
    return undefined;
  }
}

export function shouldReloadForStorageEvent(
  event: StorageEvent,
  idTokenKey: string,
  appId: string,
  established: SessionIdentity | undefined,
): boolean {
  if (event.key === null) return true;
  if (event.key !== idTokenKey) return false;
  if (!established) return true;

  try {
    const storage = window.localStorage;
    if (event.storageArea !== storage) return true;
    // Compare both sides of the event as well as the current value. Another
    // write may already have landed by the time this event reaches the tab.
    return [event.oldValue, event.newValue, storage.getItem(idTokenKey)].some(
      (token) => {
        const identity = tokenIdentity(token, appId);
        return (
          identity?.issuer !== established.issuer ||
          identity?.subject !== established.subject
        );
      },
    );
  } catch {
    return true;
  }
}
