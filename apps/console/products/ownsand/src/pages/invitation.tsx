// SPDX-License-Identifier: Apache-2.0
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { SIGN_IN_NOT_CONFIGURED, useAuth } from "../auth.tsx";
import { PublicTopBar } from "../components/shell.tsx";
import {
  ErrorNotice,
  PageHeader,
  SignInFailureNotice,
  SignInStorageNotice,
} from "../components/ui.tsx";
import {
  secretFromFragment,
  takeSecretFromAddress,
} from "../../../../src/shared/invitation-secret.ts";
import { useI18n } from "../i18n.ts";
import { openInvitationFromAddress, pendingInvitation } from "../invitation.ts";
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
  const [secret, setSecret] = useState(
    () =>
      openInvitationFromAddress(window.location, window.history) ??
      pendingInvitation.read(),
  );
  const currentSecret = useRef(secret);
  const [pendingSecrets, setPendingSecrets] = useState(() => new Set<string>());
  const [acceptError, setAcceptError] = useState<unknown>();
  const [showRecovery, setShowRecovery] = useState(false);
  const [storageRetryBlocked, setStorageRetryBlocked] = useState(false);
  const mounted = useRef(false);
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
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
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
      if (secret === undefined || secret === currentSecret.current) {
        return;
      }
      currentSecret.current = secret;
      pendingInvitation.clear();
      if (signingIn.current) {
        pendingInvitation.save(secret);
      }
      setAcceptError(undefined);
      setShowRecovery(false);
      setSecret(secret);
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, [isCurrentVisit]);

  function signIn() {
    const invitationSecret = currentSecret.current;
    if (!isCurrentVisit() || invitationSecret === undefined) {
      return;
    }
    // The fragment does not survive the redirect. Save the current secret
    // and keep the saved copy up to date until sign-in fails or the page leaves.
    signingIn.current = true;
    pendingInvitation.save(invitationSecret);
    return auth.signIn();
  }

  function retryAfterStorage() {
    const invitationSecret = currentSecret.current;
    if (invitationSecret !== undefined) {
      // The fragment is already gone from the address, so a reload would
      // lose the secret. Keep it for the reload, as the sign-in redirect
      // does. If the browser blocks this storage too, a reload cannot help:
      // tell the user to open the original link again.
      pendingInvitation.save(invitationSecret);
      if (pendingInvitation.read() !== invitationSecret) {
        setStorageRetryBlocked(true);
        return;
      }
    }
    window.location.reload();
  }

  async function acceptInvitation(invitationSecret: string) {
    if (!isCurrentVisit() || invitationSecret !== currentSecret.current) {
      return;
    }
    setAcceptError(undefined);
    setPendingSecrets((secrets) => new Set(secrets).add(invitationSecret));
    const result = await accept.mutateAsync({ invitationSecret }).then(
      (response) => ({ response }),
      (error: unknown) => ({ error }),
    );
    if (!mounted.current || !isCurrentVisit()) return;

    setPendingSecrets((secrets) => {
      const remaining = new Set(secrets);
      remaining.delete(invitationSecret);
      return remaining;
    });
    // The address can change before hashchange runs. Leave the fragment
    // for the listener to consume.
    const addressSecret = secretFromFragment(window.location.hash);
    if (
      invitationSecret !== currentSecret.current ||
      (addressSecret !== undefined && addressSecret !== invitationSecret)
    ) {
      return;
    }
    if (pendingInvitation.read() === invitationSecret) {
      pendingInvitation.clear();
    }
    if ("error" in result) {
      setAcceptError(result.error);
      return;
    }
    const organizationId = result.response.organization?.organizationId?.trim();
    if (!organizationId) {
      setShowRecovery(true);
      return;
    }
    navigate(routePath({ id: RouteId.Sandboxes, organizationId }), {
      replace: true,
    });
  }

  let content: ReactNode;
  let showAccept = false;
  if (auth.storageUnavailable) {
    content = (
      <>
        <PageHeader title={t("invitation.title")} />
        <SignInStorageNotice onRetry={retryAfterStorage} />
        {storageRetryBlocked ? (
          <p role="alert">{t("invitation.reopenLink")}</p>
        ) : null}
      </>
    );
  } else if (secret === undefined) {
    content = (
      <>
        <PageHeader
          title={t("invitation.title")}
          description={t("invitation.missingLink")}
        />
        <Link to="/">{t("common.goToOrganizations")}</Link>
      </>
    );
  } else if (showRecovery) {
    content = (
      <>
        <PageHeader title={t("invitation.join")} />
        <div className="notice">
          <p role="alert">{t("invitation.mayHaveJoined")}</p>
          <Link to="/">{t("common.goToOrganizations")}</Link>
        </div>
      </>
    );
  } else if (!auth.isAuthenticated && !configured) {
    // The secret stays in memory only: there is no sign-in redirect that it
    // would have to survive. The fragment is already gone from the address.
    content = (
      <>
        <PageHeader title={t("invitation.invited")} />
        <p role="alert">{t(SIGN_IN_NOT_CONFIGURED)}</p>
      </>
    );
  } else if (!auth.isAuthenticated) {
    content = (
      <>
        <PageHeader
          title={t("invitation.invited")}
          description={t("invitation.signInToAccept")}
        />
        <Button pendingAnnouncement={t("common.loading")} onClick={signIn}>
          {t("invitation.signInButton")}
        </Button>
        <SignInFailureNotice />
      </>
    );
  } else {
    showAccept = true;
    content = (
      <>
        <PageHeader
          title={t("invitation.join")}
          description={t("invitation.joinDescription")}
        />
        {acceptError ? (
          <ErrorNotice error={acceptError} onSignIn={signIn} />
        ) : null}
      </>
    );
  }

  // Keep each pending button mounted so its Promise still prevents another
  // press if the user returns to the same secret.
  const acceptSecrets = [
    ...new Set(secret === undefined ? [] : [secret, ...pendingSecrets]),
  ];
  return (
    <>
      <PublicTopBar />
      <main className="content content-narrow">
        {content}
        <div hidden={!showAccept}>
          <div className="actions">
            {acceptSecrets.map((invitationSecret) => (
              <span key={invitationSecret} hidden={invitationSecret !== secret}>
                <Button
                  pendingAnnouncement={t("common.loading")}
                  onClick={() => acceptInvitation(invitationSecret)}
                >
                  {t("invitation.accept")}
                </Button>
              </span>
            ))}
            <Link to="/">{t("invitation.notNow")}</Link>
          </div>
        </div>
      </main>
    </>
  );
}
