// SPDX-License-Identifier: Apache-2.0

/**
 * Whether the browser allows the Logto SDK to read its stored session. An app
 * checks this before it mounts the SDK provider, and reports that sign-in is
 * unavailable when it returns false. The read does not change storage.
 *
 * Workaround: `@logto/react` 4.1.3 leaves its provider loading if the initial
 * ID token read from `localStorage` rejects. Remove this check when the SDK
 * handles denied storage.
 *
 * `idTokenKeyName` is the SDK's `PersistKey.IdToken`. The app passes it,
 * because this package does not import the Logto SDK.
 */
export function canReadLogtoSession(
  appId: string,
  idTokenKeyName: string,
): boolean {
  try {
    window.localStorage.getItem(`logto:${appId}:${idTokenKeyName}`);
    return true;
  } catch {
    return false;
  }
}
