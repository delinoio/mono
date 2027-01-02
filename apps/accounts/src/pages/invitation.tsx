// SPDX-License-Identifier: Apache-2.0
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { refreshBillingAccounts } from "../api.ts";
import { useAuth } from "../auth.tsx";
import { Page } from "../components/shell.tsx";
import {
  ErrorNotice,
  PageHeader,
  SignInButton,
  SignInFailureNotice,
  SignInUnavailableNotice,
} from "../components/ui.tsx";
import { isInvalidInvitationError } from "../format.ts";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { useI18n } from "../i18n.ts";
import {
  openInvitationFromAddress,
  pendingInvitation,
  tokenFromFragment,
} from "../invitation.ts";
import { Link, parseRoute, RouteId, routePath, useRouter } from "../router.tsx";

/**
 * Route `billing-invitation`: accepts a billing account invitation as the
 * signed-in user. The token comes from the URL fragment, which the page
 * removes at once, or from `sessionStorage` after the sign-in redirect.
 */
export function InvitationPage({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { navigate, beginVisit } = useRouter();
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const [token, setToken] = useState<string | undefined>(() => {
    const fromAddress = openInvitationFromAddress(
      window.location,
      window.history,
    );
    return fromAddress ?? pendingInvitation.read();
  });
  // Track the latest token even if another hashchange runs before React renders.
  const activeToken = useRef(token);
  const [pendingTokens, setPendingTokens] = useState<string[]>([]);
  const [acceptError, setAcceptError] = useState<unknown>();
  const [needsRecovery, setNeedsRecovery] = useState(false);
  const { mutateAsync } = useMutation(
    BillingAccountService.method.acceptInvitation,
  );
  const signingIn = useRef(false);
  const mounted = useRef(false);
  const acceptButtonRef = useRef<HTMLButtonElement>(null);
  const recoveryHeadingRef = useRef<HTMLHeadingElement>(null);
  const focusReplacedButton = useRef(false);
  const focusRecovery = useRef(false);

  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // Another invitation replaces the button that may hold focus. Move focus to
  // the new button after it renders, unless the user is on another control.
  useLayoutEffect(() => {
    if (!focusReplacedButton.current) return;
    focusReplacedButton.current = false;
    acceptButtonRef.current?.focus({ preventScroll: true });
  }, [token]);

  // An incomplete success replaces the acceptance button with the recovery
  // view. Move focus to the recovery heading when the button had it.
  useLayoutEffect(() => {
    if (!needsRecovery || !focusRecovery.current) return;
    focusRecovery.current = false;
    recoveryHeadingRef.current?.focus({ preventScroll: true });
  }, [needsRecovery]);

  // A retryable failure inserts the alert above the acceptance actions and can
  // move the focused button below a compact viewport. Reveal the focused
  // button so the error and the next Enter target stay visible.
  useLayoutEffect(() => {
    if (acceptError === undefined) return;
    const focused = document.activeElement;
    if (focused instanceof HTMLElement && focused === acceptButtonRef.current) {
      focused.scrollIntoView?.({ block: "nearest" });
      // Nearest alignment can leave a fraction of the border past the viewport
      // edge when the layout position has a fractional pixel.
      const { top, bottom } = focused.getBoundingClientRect();
      if (bottom > window.innerHeight) {
        window.scrollBy?.(0, Math.ceil(bottom - window.innerHeight));
      } else if (top < 0) {
        window.scrollBy?.(0, -Math.ceil(-top));
      }
    }
  }, [acceptError]);

  useEffect(() => {
    if (auth.signInFailed) {
      signingIn.current = false;
    }
  }, [auth.signInFailed]);

  useEffect(() => {
    const selectToken = (next: string) => {
      pendingInvitation.clear();
      if (signingIn.current) {
        pendingInvitation.save(next);
      }
      if (next === activeToken.current) return;

      focusReplacedButton.current =
        document.activeElement === acceptButtonRef.current;
      activeToken.current = next;
      setToken(next);
      setAcceptError(undefined);
      setNeedsRecovery(false);
    };
    // An invitation link opened while the page is shown. The Navigation API
    // cancels a pushed fragment navigation before it adds a history entry, so
    // reopening an invitation keeps the single invitation entry in browser
    // history. The hashchange listener handles browsers without the Navigation
    // API and fragment updates that do not push a history entry.
    const onNavigate = (event: NavigateEvent) => {
      if (
        !event.cancelable ||
        !event.hashChange ||
        event.navigationType !== "push"
      ) {
        return;
      }
      const next = tokenFromFragment(new URL(event.destination.url).hash);
      if (next === undefined) return;
      event.preventDefault();
      selectToken(next);
    };
    const onHash = () => {
      const next = openInvitationFromAddress(window.location, window.history);
      if (next === undefined) return;
      selectToken(next);
    };
    const navigation: Navigation | undefined = window.navigation;
    window.addEventListener("hashchange", onHash);
    navigation?.addEventListener("navigate", onNavigate);
    return () => {
      window.removeEventListener("hashchange", onHash);
      navigation?.removeEventListener("navigate", onNavigate);
    };
  }, []);

  async function acceptInvitation(invitationToken: string) {
    // The route visit that sent the request. The same page can stay mounted
    // while the user leaves and returns, so a later visit must not receive
    // this result.
    const isCurrentVisit = beginVisit();
    setPendingTokens((tokens) => [...tokens, invitationToken]);
    setAcceptError(undefined);
    const result = await mutateAsync({ invitationToken }).then(
      (response) => ({ response }),
      (error: unknown) => ({ error }),
    );
    if ("response" in result) {
      // A successful request changes membership even after the user leaves.
      void refreshBillingAccounts(
        queryClient,
        BillingAccountService.method.listBillingAccounts,
      ).catch(() => undefined);
    }
    if (!mounted.current) return;
    setPendingTokens((tokens) =>
      tokens.filter((pendingToken) => pendingToken !== invitationToken),
    );

    // The address can change before React unmounts or hashchange runs.
    // Leave a replacement fragment and its token for the listener.
    const { pathname, hash } = window.location;
    const addressToken = tokenFromFragment(hash);
    if (
      !isCurrentVisit() ||
      activeToken.current !== invitationToken ||
      parseRoute(pathname).id !== RouteId.BillingInvitation ||
      (addressToken !== undefined && addressToken !== invitationToken)
    ) {
      return;
    }
    pendingInvitation.clear();
    if ("error" in result) {
      setAcceptError(() => result.error);
      return;
    }
    const billingAccountId =
      result.response.billingAccount?.billingAccountId.trim();
    if (!billingAccountId) {
      focusRecovery.current =
        document.activeElement === acceptButtonRef.current;
      setNeedsRecovery(true);
      return;
    }
    navigate(routePath({ id: RouteId.BillingAccount, billingAccountId }), {
      replace: true,
    });
  }

  if (token === undefined) {
    return (
      <Page narrow>
        <PageHeader
          title={t("invitation.missing.title")}
          description={t("invitation.missing.description")}
        />
        <Link to={routePath({ id: RouteId.Billing })}>
          {t("common.goToBillingAccounts")}
        </Link>
      </Page>
    );
  }

  if (needsRecovery) {
    return (
      <Page narrow>
        <PageHeader
          title={t("invitation.join.title")}
          headingRef={recoveryHeadingRef}
        />
        <div className="notice">
          <p role="alert">{t("invitation.mayHaveJoined")}</p>
          <Link to={routePath({ id: RouteId.Billing })}>
            {t("common.goToBillingAccounts")}
          </Link>
        </div>
      </Page>
    );
  }

  function signIn(invitationToken: string) {
    // The fragment does not survive the redirect. Keep the handoff active
    // until the page leaves or sign-in reports a failure.
    signingIn.current = true;
    pendingInvitation.save(invitationToken);
    return auth.signIn();
  }

  if (!auth.isAuthenticated) {
    return (
      <Page narrow>
        <PageHeader
          title={t("invitation.signIn.title")}
          description={t("invitation.signIn.description")}
        />
        {configured && !auth.storageUnavailable ? (
          <>
            <SignInButton
              pendingAnnouncement={t("common.loading")}
              onSignIn={() => signIn(token)}
            >
              {t("invitation.signIn.action")}
            </SignInButton>
            <SignInFailureNotice />
          </>
        ) : (
          <SignInUnavailableNotice />
        )}
      </Page>
    );
  }

  if (isInvalidInvitationError(acceptError)) {
    return (
      <Page narrow>
        <PageHeader title={t("invitation.join.title")} />
        <div className="notice">
          <p role="alert">{t("invitation.noLongerValid")}</p>
          <Link to={routePath({ id: RouteId.Billing })}>
            {t("common.goToBillingAccounts")}
          </Link>
        </div>
      </Page>
    );
  }

  const isPending = pendingTokens.includes(token);
  return (
    <Page narrow>
      <section className="section sign-in-card">
        <PageHeader
          title={t("invitation.join.title")}
          description={t("invitation.join.description")}
        />
        {auth.userLabel ? (
          <p className="muted">
            {t("invitation.signedInAs", { account: auth.userLabel })}
          </p>
        ) : null}
        {isPending ? (
          <p className="muted" role="status">
            {t("invitation.pending.notice")}
          </p>
        ) : null}
        {acceptError ? (
          <ErrorNotice error={acceptError} onSignIn={() => signIn(token)} />
        ) : null}
        <div className="actions">
          <Button
            key={token}
            ref={acceptButtonRef}
            disabled={isPending}
            focusableWhenDisabled
            aria-busy={isPending || undefined}
            data-pending={isPending ? "" : undefined}
            pendingAnnouncement={t("common.loading")}
            onClick={() => acceptInvitation(token)}
          >
            {t("invitation.accept")}
          </Button>
          <Link to={routePath({ id: RouteId.Billing })}>
            {isPending
              ? t("invitation.pending.returnToBillingAccounts")
              : t("invitation.notNow")}
          </Link>
        </div>
      </section>
    </Page>
  );
}
