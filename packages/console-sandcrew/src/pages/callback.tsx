// SPDX-License-Identifier: Apache-2.0
import { PersistKey, useHandleSignInCallback } from "@logto/react";
import { logtoSignInSessionState, SignInSessionState } from "delino-auth";
import { useEffect, useState } from "react";
import {
  saveSignInDestination,
  takeSignInDestination,
  useAuth,
} from "../auth.tsx";
import { SignedOutTopBar } from "../components/shell.tsx";
import { ErrorNotice, Loading, SignInAction } from "../components/ui.tsx";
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
  if (state === SignInSessionState.None)
    return <LeaveCallback restoreSession={false} />;
  return <CompleteSignIn />;
}

const ORGANIZATION_PICK_PATH = routePath({ id: RouteId.OrganizationPick });

function LeaveCallback({ restoreSession }: { restoreSession: boolean }) {
  const { navigate, isCurrentVisit } = useRouter();
  useEffect(() => {
    if (!isCurrentVisit()) return;
    const path = takeSignInDestination();
    navigate((restoreSession ? path : undefined) ?? ORGANIZATION_PICK_PATH, {
      replace: true,
    });
  }, [navigate, isCurrentVisit, restoreSession]);
  return null;
}

function CallbackError({ error }: { error: Error }) {
  const { isCurrentVisit } = useRouter();
  useEffect(() => {
    if (isCurrentVisit()) saveSignInDestination();
  }, [isCurrentVisit]);
  return (
    <>
      <SignedOutTopBar />
      <ErrorNotice error={error} />
      {/* Both callback failures leave no session to retry, so offer a new attempt. */}
      <SignInAction />
    </>
  );
}

function CompleteSignIn() {
  const { navigate, isCurrentVisit } = useRouter();
  const { t } = useI18n();
  const { isLoading, error } = useHandleSignInCallback(() => {
    if (!isCurrentVisit()) return;
    navigate(takeSignInDestination() ?? ORGANIZATION_PICK_PATH, {
      replace: true,
    });
  });
  if (error) return <CallbackError error={error} />;
  return isLoading ? <Loading label={t("auth.signingIn")} /> : null;
}

/** Route `callback` with the mock API. */
export function MockCallbackPage() {
  const { isAuthenticated } = useAuth();
  return <LeaveCallback restoreSession={isAuthenticated} />;
}
