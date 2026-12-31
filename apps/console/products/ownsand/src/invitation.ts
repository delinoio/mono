// SPDX-License-Identifier: Apache-2.0
import { takeSecretFromAddress } from "../../../src/shared/invitation-secret.ts";

/**
 * Invitation secrets arrive in the URL fragment, so they do not reach the
 * static host's logs. The console removes the fragment after it reads it and
 * keeps the secret in `sessionStorage` only across the Logto sign-in
 * redirect (docs/apps-ownsand-console-foundation.md).
 */

/** The only browser storage key the console writes itself. */
export const PENDING_INVITATION_KEY = "ownsand.pending-invitation";

type SessionStore = Pick<Storage, "getItem" | "setItem" | "removeItem">;

function store(): SessionStore | undefined {
  try {
    return window.sessionStorage;
  } catch {
    return undefined;
  }
}

/**
 * Reads the secret of a newly opened invitation link from the address and
 * drops any secret that an earlier link left in `sessionStorage`, so that a
 * later load with an empty fragment cannot accept the earlier invitation.
 * The new secret stays in memory; only the Sign in button saves it for the
 * redirect. An address without a secret leaves the stored secret alone,
 * because the sign-in return reads it.
 */
export function openInvitationFromAddress(
  location: Pick<Location, "origin" | "hash" | "pathname" | "search">,
  history: Pick<History, "replaceState">,
  storage: SessionStore | undefined = store(),
): string | undefined {
  const secret = takeSecretFromAddress(location, history);
  if (secret !== undefined) {
    pendingInvitation.clear(storage);
  }
  return secret;
}

/** The secret that waits for the sign-in redirect to return. */
export const pendingInvitation = {
  save(secret: string, storage: SessionStore | undefined = store()): void {
    try {
      storage?.setItem(PENDING_INVITATION_KEY, secret);
    } catch {
      // Without storage, the user opens the link again after sign-in.
    }
  },
  read(storage: SessionStore | undefined = store()): string | undefined {
    try {
      return storage?.getItem(PENDING_INVITATION_KEY) ?? undefined;
    } catch {
      return undefined;
    }
  },
  clear(storage: SessionStore | undefined = store()): void {
    try {
      storage?.removeItem(PENDING_INVITATION_KEY);
    } catch {
      // Nothing to clear.
    }
  },
};
