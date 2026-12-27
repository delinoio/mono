// SPDX-License-Identifier: Apache-2.0
import { PersistKey, useHandleSignInCallback } from "@logto/react";
import { logtoSignInSessionState, SignInSessionState } from "delino-auth";
import { useEffect, useRef, useState } from "react";
import { SignedOutTopBar } from "../components/shell.tsx";
import { ErrorNotice, Loading } from "../components/ui.tsx";
import { useI18n } from "../i18n.ts";
import { RouteId, routePath, useRouter } from "../router.tsx";

const UNREADABLE_SESSION = new Error(
  "The saved sign-in session is not readable",
);

/** Complete a pending redirect, show its error notice, or leave an idle callback. */
export function LogtoCallbackPage({ appId }: { appId: string }) {
  // Capture the state before the SDK can complete and remove the session.
  const [state] = useState(() =>
    logtoSignInSessionState(appId, PersistKey.SignInSession, window.location),
  );
  // The SDK checks the session before its callback error handler runs.
  if (state === SignInSessionState.Invalid) {
    return <CallbackError error={UNREADABLE_SESSION} />;
  }
  if (state === SignInSessionState.None) return <LeaveCallback />;
  return <CompleteSignIn />;
}

function LeaveCallback() {
  const { navigate } = useRouter();
  const left = useRef(false);
  useEffect(() => {
    // StrictMode reruns the effect and preserves the ref.
    if (left.current) return;
    left.current = true;
    navigate(routePath({ id: RouteId.Organizations }), { replace: true });
  }, [navigate]);
  return null;
}

/** A failed sign-in, with the language menu of the signed-out pages. */
function CallbackError({ error }: { error: unknown }) {
  return (
    <>
      <SignedOutTopBar />
      <main className="content content-narrow">
        <ErrorNotice error={error} />
      </main>
    </>
  );
}

function CompleteSignIn() {
  const { t } = useI18n();
  const { navigate, isCurrentVisit } = useRouter();
  const { isLoading, error } = useHandleSignInCallback(() => {
    // The code exchange can finish after the user has left the callback route.
    // Sign-in still completes, but it must not move the user to the list.
    if (!isCurrentVisit()) return;
    navigate(routePath({ id: RouteId.Organizations }), { replace: true });
  });
  if (error) return <CallbackError error={error} />;
  return isLoading ? <Loading label={t("signIn.signingIn")} /> : null;
}

/** Route `callback` with the mock API. */
export function MockCallbackPage() {
  const { t } = useI18n();
  const { navigate } = useRouter();
  useEffect(() => {
    navigate(routePath({ id: RouteId.Organizations }), { replace: true });
  }, [navigate]);
  return <Loading label={t("signIn.signingIn")} />;
}
