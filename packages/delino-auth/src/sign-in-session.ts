// SPDX-License-Identifier: Apache-2.0

/** What the SDK's stored sign-in session says about this address. */
export enum SignInSessionState {
  /** No redirect is pending: there is no stored session, or it is for another address. */
  None = "none",
  /** A readable session names this address, so the SDK completes a redirect. */
  Pending = "pending",
  /**
   * The stored session cannot be read, or the browser denies access to the
   * storage that holds it, so the SDK hook would reject or cannot complete.
   */
  Invalid = "invalid",
}

/**
 * The Logto callback hook is idle both before a redirect starts and when
 * there is no redirect to complete, and `@logto/react` exposes neither its
 * client nor `isSignInRedirected`. Read the SDK's pending session using the
 * same keys, field checks and URI check as `@logto/client` 3.2.x. The hook
 * also checks the session outside its error handler and rejects if it is
 * unreadable. Inaccessible session storage or a failed read of a supported
 * key is also `Invalid`, because it does not prove that no redirect is
 * pending.
 *
 * `sessionKeyName` is the SDK's `PersistKey.SignInSession`. The app passes it,
 * because this package does not import the Logto SDK.
 *
 * Replace this reader when `@logto/react` exposes enough callback state to
 * distinguish idle, pending and unreadable sessions. Remove the unreadable
 * session guard when the hook handles that error itself.
 */
export function logtoSignInSessionState(
  appId: string,
  sessionKeyName: string,
  location: Pick<Location, "origin" | "pathname">,
  storage?: Pick<Storage, "getItem">,
): SignInSessionState {
  let stored: string | null;
  try {
    // Without a window there is no browser session to read. With one, a denied
    // or missing storage object is a read failure, not an empty store.
    const source = storage ?? browserSessionStorage();
    const key = `logto:${appId}`;
    stored =
      source?.getItem(`${key}:${sessionKeyName}`) ??
      source?.getItem(key) ??
      null;
  } catch {
    return SignInSessionState.Invalid;
  }
  if (stored === null || stored === "") return SignInSessionState.None;
  let session: unknown;
  try {
    session = JSON.parse(stored);
  } catch {
    return SignInSessionState.Invalid;
  }
  if (typeof session !== "object" || session === null) {
    return SignInSessionState.Invalid;
  }
  const { redirectUri, codeVerifier, state } = session as Record<
    string,
    unknown
  >;
  if (
    typeof redirectUri !== "string" ||
    typeof codeVerifier !== "string" ||
    typeof state !== "string"
  ) {
    return SignInSessionState.Invalid;
  }
  return redirectUri === `${location.origin}${location.pathname}`
    ? SignInSessionState.Pending
    : SignInSessionState.None;
}

/** The window's session storage. Throws when the browser denies access. */
function browserSessionStorage(): Storage | undefined {
  if (typeof window === "undefined") return undefined;
  const storage = window.sessionStorage as Storage | null | undefined;
  if (storage === null || storage === undefined) {
    throw new Error("Session storage is not available");
  }
  return storage;
}
