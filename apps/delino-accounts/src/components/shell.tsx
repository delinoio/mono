// SPDX-License-Identifier: Apache-2.0
import type { QueryKey } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { createContext, type ReactNode, useContext } from "react";
import { useAuth } from "../auth.tsx";
import { useI18n } from "../i18n.ts";
import type { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";
import { LanguageSelect } from "./language-select.tsx";

/** The top bar: product name, billing link, language menu and sign-out. */
export function TopBar() {
  const auth = useAuth();
  const { t } = useI18n();
  const { route } = useRouter();
  const inBilling =
    route.id === RouteId.Billing || route.id === RouteId.BillingAccount;
  return (
    <header className="topbar">
      <Link to={routePath({ id: RouteId.Home })} className="brand">
        Delino Accounts
      </Link>
      <nav className="topbar-links" aria-label={t("nav.main")}>
        <Link
          to={routePath({ id: RouteId.Billing })}
          aria-current={route.id === RouteId.Billing ? "page" : undefined}
          className={inBilling ? "topbar-link-active" : undefined}
        >
          {t("nav.billing")}
        </Link>
        <LanguageSelect />
        {auth.isAuthenticated && !auth.signOutFailed ? (
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            pendingAnnouncement={t("common.loading")}
            onClick={() => auth.signOut()}
          >
            {t("nav.signOut")}
          </Button>
        ) : null}
      </nav>
    </header>
  );
}

/** A page with the top bar. */
export function Page({
  children,
  narrow = false,
}: {
  children: ReactNode;
  narrow?: boolean;
}) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <>
      <TopBar />
      <main className={narrow ? "content content-narrow" : "content"}>
        {auth.signOutFailed ? (
          <div className="notice notice-error" role="alert">
            <p>{t("auth.sharedSignOutFailed")}</p>
            <Button
              variant={ButtonVariant.Secondary}
              pendingAnnouncement={t("common.loading")}
              onClick={auth.signOut}
            >
              {t("auth.retrySignOut")}
            </Button>
          </div>
        ) : null}
        {children}
      </main>
    </>
  );
}

export interface BillingAccountContextValue {
  billingAccountId: string;
  name: string;
  /** The role of the signed-in user in the billing account. */
  role: BillingAccountRole;
  queryKey: QueryKey;
  readVersion: number;
}

const BillingAccountContext = createContext<
  BillingAccountContextValue | undefined
>(undefined);

export const BillingAccountProvider = BillingAccountContext.Provider;

/** The billing account of the current page and the caller's role in it. */
export function useBillingAccount(): BillingAccountContextValue {
  const value = useContext(BillingAccountContext);
  if (value === undefined) {
    throw new Error("useBillingAccount needs a billing account page");
  }
  return value;
}
