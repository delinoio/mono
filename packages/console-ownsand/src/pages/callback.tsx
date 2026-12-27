// SPDX-License-Identifier: Apache-2.0
import { PersistKey, useHandleSignInCallback } from "@logto/react";
import { logtoSignInSessionState, SignInSessionState } from "delino-auth";
import { useEffect, useRef, useState } from "react";
import { ErrorNotice, Loading } from "../components/ui.tsx";
import { useI18n } from "../i18n.ts";
import { pendingInvitation } from "../invitation.ts";
import { RouteId, routePath, useRouter } from "../router.tsx";

/** Where to go after sign-in: back to a pending invitation, or home. */
export function afterSignInPath(): string {
  return pendingInvitation.read() !== undefined
    ? routePath({ id: RouteId.Invitation })
    : routePath({ id: RouteId.Organizations });
}

/**
 * Shown for a stored sign-in session that the SDK cannot read. A fixed error
 * keeps the notice text independent of the SDK's parse error.
 */
const UNREADABLE_SESSION = new Error(
  "The saved sign-in session is not readable",
);

/**
 * Route `callback` with Logto: completes the sign-in redirect. A visit with
 * no sign-in redirect in progress (a typed address, a bookmark or a reload
 * after the SDK finished the sign-in) leaves the route for the same target.
 * The error of a failed callback drops the pending invitation secret. A
 * stored sign-in session that the SDK cannot read shows the same notice and
 * drops the secret too, without mounting the SDK hook, which would reject
 * outside its error handling for such a session.
 */
export function LogtoCallbackPage({ appId }: { appId: string }) {
  // Decide once on mount, before the hook completes a redirect and the SDK
  // removes its stored sign-in session.
  const [state] = useState(() =>
    logtoSignInSessionState(appId, PersistKey.SignInSession, window.location),
  );
  if (state === SignInSessionState.Invalid) {
    return <UnreadableSessionNotice />;
  }
  return <CompleteSignIn pending={state === SignInSessionState.Pending} />;
}

function UnreadableSessionNotice() {
  useEffect(() => {
    pendingInvitation.clear();
  }, []);
  return (
    <main className="content content-narrow">
      <ErrorNotice error={UNREADABLE_SESSION} />
    </main>
  );
}

function CompleteSignIn({ pending }: { pending: boolean }) {
  const { navigate, isCurrentVisit: currentVisit } = useRouter();
  const { t } = useI18n();
  // Keep the check of the visit that mounted this page. A later render may
  // see a newer visit, and a sign-in that completes after Back must not pull
  // the user away from the page they returned to.
  const [isCurrentVisit] = useState(() => currentVisit);
  const { isLoading, error } = useHandleSignInCallback(() => {
    if (!isCurrentVisit()) return;
    navigate(afterSignInPath(), { replace: true });
  });
  // StrictMode runs effects twice and keeps refs between the runs.
  const left = useRef(false);
  useEffect(() => {
    if (pending || left.current || !isCurrentVisit()) return;
    left.current = true;
    navigate(afterSignInPath(), { replace: true });
  }, [pending, navigate, isCurrentVisit]);
  useEffect(() => {
    if (error) pendingInvitation.clear();
  }, [error]);
  if (error) {
    return (
      <main className="content content-narrow">
        <ErrorNotice error={error} />
      </main>
    );
  }
  return isLoading ? (
    <main className="content content-narrow">
      <Loading label={t("callback.signingIn")} />
    </main>
  ) : null;
}

/** Route `callback` with the mock API. */
export function MockCallbackPage() {
  const { navigate, isCurrentVisit } = useRouter();
  const { t } = useI18n();
  useEffect(() => {
    if (!isCurrentVisit()) return;
    navigate(afterSignInPath(), { replace: true });
  }, [navigate, isCurrentVisit]);
  return <Loading label={t("callback.signingIn")} />;
}
