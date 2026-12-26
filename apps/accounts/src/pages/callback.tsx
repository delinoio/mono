// SPDX-License-Identifier: Apache-2.0
import { useHandleSignInCallback } from "@logto/react";
import { useEffect, useRef, useState } from "react";
import { ButtonVariant } from "delino-ui/button";
import { LogtoSignInRedirect, readLogtoSignInRedirect } from "../auth.tsx";
import { Page } from "../components/shell.tsx";
import {
  Loading,
  SignInButton,
  SignInFailureNotice,
} from "../components/ui.tsx";
import { useI18n } from "../i18n.ts";
import { pendingInvitation } from "../invitation.ts";
import { RouteId, routePath, useRouter } from "../router.tsx";

/** Where to go after sign-in: back to a pending invitation, or billing. */
export function afterSignInPath(): string {
  return pendingInvitation.read() !== undefined
    ? routePath({ id: RouteId.BillingInvitation })
    : routePath({ id: RouteId.Billing });
}

/**
 * Route `callback`: completes the Logto sign-in redirect. A visit with no
 * sign-in redirect in progress (a typed address, a bookmark or a reload after
 * the SDK finished the sign-in) leaves the route for the same target. A stored
 * sign-in session that cannot be read or a failed callback clears the
 * pending invitation token and offers a way to sign in again.
 */
export function LogtoCallbackPage({ appId }: { appId: string }) {
  // Decide once on mount, before the hook completes a redirect and the SDK
  // removes its stored sign-in session.
  const [redirect] = useState(() =>
    readLogtoSignInRedirect(appId, window.location),
  );
  // The SDK throws for an unreadable session before the hook can report it,
  // so the hook must not mount for it.
  return redirect === LogtoSignInRedirect.Unreadable ? (
    <UnreadableSignInSession />
  ) : (
    <CompleteSignIn pending={redirect === LogtoSignInRedirect.Pending} />
  );
}

/** The failure for a stored sign-in session that the SDK cannot read. */
function UnreadableSignInSession() {
  // The failed return ends the redirect, so the pending invitation token has
  // no reason to stay.
  useEffect(() => {
    pendingInvitation.clear();
  }, []);
  return <SignInRecovery />;
}

function SignInRecovery() {
  const { t } = useI18n();
  return (
    <Page narrow>
      <div className="notice notice-error" role="alert">
        <p>{t("auth.callbackFailed")}</p>
        <SignInButton variant={ButtonVariant.Secondary} />
      </div>
      <SignInFailureNotice />
    </Page>
  );
}

function CompleteSignIn({ pending }: { pending: boolean }) {
  const { navigate, beginVisit } = useRouter();
  const { t } = useI18n();
  // The callback visit that started the exchange. A finished exchange leaves
  // the route only while this visit is still the current one.
  const [isCurrentVisit] = useState(beginVisit);
  const { isLoading, error } = useHandleSignInCallback(() => {
    if (isCurrentVisit()) {
      navigate(afterSignInPath(), { replace: true });
    }
  });
  // StrictMode runs effects twice and keeps refs between the runs.
  const left = useRef(false);
  useEffect(() => {
    if (pending || left.current) {
      return;
    }
    left.current = true;
    if (isCurrentVisit()) {
      navigate(afterSignInPath(), { replace: true });
    }
  }, [pending, navigate, isCurrentVisit]);
  // A failed return ends the redirect, so the pending invitation token has no
  // reason to stay. A successful return keeps it until the callback navigates.
  useEffect(() => {
    if (error) {
      pendingInvitation.clear();
    }
  }, [error]);
  if (error) {
    return <SignInRecovery />;
  }
  return isLoading ? <Loading label={t("auth.signingIn")} /> : null;
}
