// SPDX-License-Identifier: Apache-2.0
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { useEffect, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { SIGN_IN_NOT_CONFIGURED, useAuth } from "../auth.tsx";
import { PublicTopBar } from "../components/shell.tsx";
import {
  ErrorNotice,
  PageHeader,
  SignInFailureNotice,
} from "../components/ui.tsx";
import { useI18n } from "../i18n.ts";
import {
  openInvitationFromAddress,
  pendingInvitation,
  secretFromFragment,
  takeSecretFromAddress,
} from "../invitation.ts";
import { refreshOrganizations } from "../organizations.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";

/**
 * Route `invitation`: accepts an invitation secret as the signed-in user.
 * The secret comes from the URL fragment, which the page removes at once,
 * or from `sessionStorage` after the sign-in redirect. A build without a
 * sign-in configuration cannot sign the user in, so the page shows the
 * not-configured notice and never stores the secret.
 */
export function InvitationPage({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { t } = useI18n();
  const { isCurrentVisit, navigate } = useRouter();
  const [invitation, setInvitation] = useState(() => ({
    secret:
      openInvitationFromAddress(window.location, window.history) ??
      pendingInvitation.read(),
    generation: 0,
  }));
  const { secret, generation } = invitation;
  const [recoveryGeneration, setRecoveryGeneration] = useState<number>();
  const currentInvitation = useRef(invitation);
  const signingIn = useRef(false);
  const queryClient = useQueryClient();
  const accept = useMutation(MemberService.method.acceptInvitation, {
    // Refresh after every success, even when the user has left the page.
    // Navigation uses the mutation response while the lists refetch.
    onSuccess: () => {
      void refreshOrganizations(queryClient);
      void invalidateServices(queryClient, MemberService);
    },
  });
  const resetAccept = accept.reset;
  // Identifies the invitation attempt that the page currently shows. A new
  // link or the unmount of the page replaces it, so that the late success of
  // an earlier accept request does not navigate away from what the user sees.
  const currentAttempt = useRef(0);

  useEffect(() => {
    return () => {
      currentAttempt.current += 1;
      signingIn.current = false;
    };
  }, []);

  useEffect(() => {
    if (auth.signInFailed) {
      signingIn.current = false;
    }
  }, [auth.signInFailed]);

  useEffect(() => {
    const onHash = () => {
      if (!isCurrentVisit()) return;
      const secret = takeSecretFromAddress(window.location, window.history);
      if (secret === undefined || secret === currentInvitation.current.secret) {
        return;
      }
      // A different link gets its own button and mutation state. The
      // previous button may still be waiting for its request to settle.
      currentAttempt.current += 1;
      const next = { secret, generation: currentAttempt.current };
      currentInvitation.current = next;
      pendingInvitation.clear();
      if (signingIn.current) {
        pendingInvitation.save(secret);
      }
      resetAccept();
      setInvitation(next);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, [isCurrentVisit, resetAccept]);

  function signIn() {
    const currentSecret = currentInvitation.current.secret;
    if (!isCurrentVisit() || currentSecret === undefined) {
      return;
    }
    // The fragment does not survive the redirect. Save the current secret
    // and keep the saved copy up to date until sign-in fails or the page leaves.
    signingIn.current = true;
    pendingInvitation.save(currentSecret);
    return auth.signIn();
  }

  if (secret === undefined) {
    return (
      <>
        <PublicTopBar />
        <main className="content content-narrow">
          <PageHeader
            title={t("invitation.title")}
            description={t("invitation.missingLink")}
          />
          <Link to="/">{t("common.goToOrganizations")}</Link>
        </main>
      </>
    );
  }

  if (recoveryGeneration === generation) {
    return (
      <>
        <PublicTopBar />
        <main className="content content-narrow">
          <PageHeader title={t("invitation.join")} />
          <div className="notice">
            <p role="alert">{t("invitation.mayHaveJoined")}</p>
            <Link to="/">{t("common.goToOrganizations")}</Link>
          </div>
        </main>
      </>
    );
  }

  if (!auth.isAuthenticated && !configured) {
    // The secret stays in memory only: there is no sign-in redirect that it
    // would have to survive. The fragment is already gone from the address.
    return (
      <>
        <PublicTopBar />
        <main className="content content-narrow">
          <PageHeader title={t("invitation.invited")} />
          <p role="alert">{t(SIGN_IN_NOT_CONFIGURED)}</p>
        </main>
      </>
    );
  }

  if (!auth.isAuthenticated) {
    return (
      <>
        <PublicTopBar />
        <main className="content content-narrow">
          <PageHeader
            title={t("invitation.invited")}
            description={t("invitation.signInToAccept")}
          />
          <Button pendingAnnouncement={t("common.loading")} onClick={signIn}>
            {t("invitation.signInButton")}
          </Button>
          <SignInFailureNotice />
        </main>
      </>
    );
  }

  return (
    <>
      <PublicTopBar />
      <main className="content content-narrow">
        <PageHeader
          title={t("invitation.join")}
          description={t("invitation.joinDescription")}
        />
        {accept.error ? (
          <ErrorNotice error={accept.error} onSignIn={signIn} />
        ) : null}
        <div className="actions">
          <Button
            key={generation}
            pendingAnnouncement={t("common.loading")}
            onClick={async () => {
              if (
                !isCurrentVisit() ||
                invitation !== currentInvitation.current
              ) {
                return;
              }
              const attempt = currentAttempt.current;
              // Whether the attempt still belongs to the shown invitation,
              // read the moment its request settles: the navigation below
              // unmounts the page and so ends the attempt, and a current
              // success must still delete its stored copy.
              let current = false;
              try {
                let res;
                try {
                  res = await accept.mutateAsync({ invitationSecret: secret });
                } finally {
                  // The address can change before hashchange runs. Leave the
                  // fragment in place for the listener to consume.
                  const addressSecret = secretFromFragment(
                    window.location.hash,
                  );
                  current =
                    isCurrentVisit() &&
                    attempt === currentAttempt.current &&
                    (addressSecret === undefined || addressSecret === secret);
                }
                // The server request is not aborted. Only a result that still
                // belongs to the shown invitation may change the page.
                if (!current) {
                  return;
                }
                const organizationId = res.organization?.organizationId?.trim();
                if (!organizationId) {
                  setRecoveryGeneration(generation);
                  return;
                }
                navigate(
                  routePath({
                    id: RouteId.Sandboxes,
                    organizationId,
                  }),
                  { replace: true },
                );
              } catch {
                // accept.error shows the failure above. The in-memory secret
                // stays so that the user can accept again: the server leaves
                // the invitation unused when AcceptInvitation fails. Only the
                // stored copy is deleted (below).
              } finally {
                // The stored secret may belong to a newer link whose sign-in
                // redirect is pending. A settled request of an earlier link
                // must not delete it.
                if (current) {
                  pendingInvitation.clear();
                }
              }
            }}
          >
            {t("invitation.accept")}
          </Button>
          <Link to="/">{t("invitation.notNow")}</Link>
        </div>
      </main>
    </>
  );
}
