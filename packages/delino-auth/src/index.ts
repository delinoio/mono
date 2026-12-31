// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";

export { createAuthContext } from "./auth-context.tsx";
export { canReadLogtoSession } from "./session-storage.ts";
export {
  logtoSignInSessionState,
  SignInSessionState,
} from "./sign-in-session.ts";
export {
  isTransientTokenError,
  responseStatus,
  TokenRefreshError,
} from "./token-refresh.ts";

const SIGN_OUT_RETURN = "delino.sign-out-return";

function consumeSignOutReturn(): boolean {
  try {
    const returning = window.sessionStorage.getItem(SIGN_OUT_RETURN) === "1";
    if (returning) window.sessionStorage.removeItem(SIGN_OUT_RETURN);
    return returning && window.location.pathname === "/";
  } catch {
    // Logto also needs session storage for a redirect. Keep manual recovery.
    return true;
  }
}

export async function signOutToOrigin(
  signOut: (origin: string) => Promise<void>,
): Promise<void> {
  try {
    window.sessionStorage.setItem(SIGN_OUT_RETURN, "1");
  } catch {
    // A blocked store must never prevent sign-out.
  }
  try {
    await signOut(window.location.origin);
  } catch (error) {
    consumeSignOutReturn();
    throw error;
  }
}

interface Session {
  isLoading: boolean;
  isAuthenticated: boolean;
  storageUnavailable?: boolean;
  /** Reports failures in the app's retry UI and resolves on either outcome. */
  signIn(): Promise<void>;
}

/** Return true while the initial automatic sign-in is starting. */
export function useSignInOnEntry(
  { isLoading, isAuthenticated, storageUnavailable, signIn }: Session,
  enabled: boolean,
): boolean {
  const [pending, setPending] = useState(enabled);
  const checked = useRef(false);
  useEffect(() => {
    // Decide once, including when a callback navigates away before the SDK
    // finishes restoring the session. Strict Mode can replay this effect.
    if (checked.current) return;
    if (enabled && isLoading) return;
    checked.current = true;
    if (
      !enabled ||
      storageUnavailable ||
      consumeSignOutReturn() ||
      isAuthenticated
    ) {
      setPending(false);
      return;
    }
    void signIn().then(() => setPending(false));
  }, [enabled, isLoading, isAuthenticated, storageUnavailable, signIn]);
  return (
    pending && enabled && !isLoading && !isAuthenticated && !storageUnavailable
  );
}
