// SPDX-License-Identifier: Apache-2.0
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize } from "delino-ui/button";
import { useState } from "react";
import { billingAccountLabel, sharedNameAccountIds } from "../account-names.ts";
import { useAuth } from "../auth.tsx";
import { Page } from "../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  Loading,
  MorePages,
  PageHeader,
  RefetchNotice,
  SignInButton,
  SignInFailureNotice,
  SignInUnavailableNotice,
} from "../components/ui.tsx";
import { suiteAppUrls } from "../config.ts";
import { formatDate, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { useAllPages } from "../paging.ts";
import { AccountSection, Link, RouteId, routePath } from "../router.tsx";
import { CreateBillingAccountDialog } from "./billing-accounts.tsx";

const HOME_ACCOUNT_PREVIEW_LIMIT = 5;

function ServiceIcon({ kind }: { kind: "ownsand" | "sandrun" | "sandcrew" }) {
  if (kind === "ownsand") {
    return (
      <svg
        viewBox="0 0 20 20"
        width="18"
        height="18"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.7"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M10 2.5 16.5 6v8L10 17.5 3.5 14V6L10 2.5z" />
        <path d="M10 10v7.5M10 10 16.5 6M10 10 3.5 6" />
      </svg>
    );
  }
  if (kind === "sandrun") {
    return (
      <svg
        viewBox="0 0 20 20"
        width="18"
        height="18"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.7"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M11 2.5 4.5 11H10l-1 6.5L15.5 9H10l1-6.5z" />
      </svg>
    );
  }
  return (
    <svg
      viewBox="0 0 20 20"
      width="18"
      height="18"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="2.5" y="3.5" width="15" height="13" rx="2" />
      <path d="m6 8 2.5 2L6 12M10.5 12H14" />
    </svg>
  );
}

function BillingAccountsPreview({ onCreate }: { onCreate: () => void }) {
  const accounts = useAllPages(
    BillingAccountService.method.listBillingAccounts,
    {},
    (page) => ({
      items: page.billingAccounts,
      nextPageToken: page.nextPageToken,
    }),
    (account) => account.billingAccountId,
  );
  const { lang, t } = useI18n();
  const visible = accounts.items.slice(0, HOME_ACCOUNT_PREVIEW_LIMIT);
  const sharedNameIds = sharedNameAccountIds(accounts.items);
  return (
    <section className="section" aria-labelledby="home-billing-title">
      <div className="section-header">
        <h2 id="home-billing-title">{t("home.yourBillingAccounts")}</h2>
        <div className="section-header-actions">
          <Link to={routePath({ id: RouteId.Billing })}>
            {t("home.billing.manage")}
          </Link>
          <Button size={ButtonSize.Small} onClick={onCreate}>
            {t("billingAccounts.create")}
          </Button>
        </div>
      </div>
      <RefetchNotice error={accounts.refreshError} onRetry={accounts.refetch} />
      {accounts.isPending ? (
        <Loading label={t("billingAccounts.loading")} />
      ) : accounts.error ? (
        <ErrorNotice error={accounts.error} onRetry={accounts.refetch} />
      ) : visible.length === 0 && accounts.isExhausted ? (
        <Empty title={t("billingAccounts.empty.title")}>
          {t("billingAccounts.empty.description")}
        </Empty>
      ) : (
        <>
          {visible.length > 0 ? (
            <ul
              className="list"
              role="list"
              aria-label={t("home.yourBillingAccounts")}
            >
              {visible.map((account) => (
                <li key={account.billingAccountId} className="list-row">
                  <Link
                    to={routePath({
                      id: RouteId.BillingAccount,
                      billingAccountId: account.billingAccountId,
                    })}
                    className="list-link"
                  >
                    <div className="list-main">
                      <span className="list-title">
                        {billingAccountLabel(account)}
                      </span>
                      {account.createTime !== undefined ? (
                        <span className="muted">
                          {t("billingAccounts.created", {
                            date: formatDate(account.createTime, lang),
                          })}
                        </span>
                      ) : null}
                      {sharedNameIds.has(account.billingAccountId) ? (
                        <span className="muted account-id">
                          {t("billingAccounts.accountId", {
                            id: account.billingAccountId,
                          })}
                        </span>
                      ) : null}
                    </div>
                    <div className="list-actions">
                      <Badge
                        variant={
                          account.callerRole === BillingAccountRole.OWNER
                            ? BadgeVariant.AccentSubtle
                            : BadgeVariant.Neutral
                        }
                      >
                        {t(labels.role(account.callerRole))}
                      </Badge>
                      <span className="chevron" aria-hidden="true">
                        ›
                      </span>
                    </div>
                  </Link>
                </li>
              ))}
            </ul>
          ) : null}
          {/* Later pages can only change a preview that is not full. */}
          {visible.length < HOME_ACCOUNT_PREVIEW_LIMIT ? (
            <MorePages pages={accounts} />
          ) : null}
        </>
      )}
    </section>
  );
}

/** Route `home`: Account & Billing Hub with quick access to Delino services. */
export function HomePage({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { t } = useI18n();
  const [creating, setCreating] = useState(false);
  const urls = suiteAppUrls();
  const services = [
    {
      id: "ownsand" as const,
      name: "OwnSand",
      description: t("home.services.ownsand"),
      href: urls.ownsand,
    },
    {
      id: "sandrun" as const,
      name: "SandRun",
      description: t("home.services.sandrun"),
      href: urls.sandrun,
    },
    {
      id: "sandcrew" as const,
      name: "SandCrew",
      description: t("home.services.sandcrew"),
      href: urls.sandcrew,
    },
  ];

  return (
    <Page showSidebar={auth.isAuthenticated} narrow={!auth.isAuthenticated}>
      <PageHeader title="Delino Accounts" description={t("home.description")} />
      <div className="stack">
        {auth.isAuthenticated ? (
          <BillingAccountsPreview onCreate={() => setCreating(true)} />
        ) : (
          <section className="section" aria-labelledby="home-billing-title">
            <h2 id="home-billing-title">{t("home.billing.title")}</h2>
            <p className="muted">{t("home.billing.description")}</p>
            <div className="actions">
              {auth.storageUnavailable ? (
                <SignInUnavailableNotice />
              ) : configured ? (
                <>
                  <SignInButton />
                  <SignInFailureNotice />
                </>
              ) : null}
              <Link to={routePath({ id: RouteId.Billing })}>
                {t("home.billing.manage")}
              </Link>
            </div>
          </section>
        )}

        <section
          className="services-section"
          aria-labelledby="home-services-title"
        >
          <h2 id="home-services-title" className="services-heading">
            {t("home.services.title")}
          </h2>
          <ul className="services-grid" role="list">
            {services.map((service) => (
              <li key={service.id} className="service-card">
                <span className="service-card-icon">
                  <ServiceIcon kind={service.id} />
                </span>
                <h3>{service.name}</h3>
                <p className="muted">{service.description}</p>
                <a
                  href={service.href}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="service-card-link"
                >
                  {t("home.services.open", { service: service.name })} →
                </a>
              </li>
            ))}
          </ul>
        </section>

        <section className="section" aria-labelledby="home-account-title">
          <div className="profile-teaser">
            <div className="profile-teaser-main">
              <span className="service-card-icon" aria-hidden="true">
                <svg
                  viewBox="0 0 20 20"
                  width="18"
                  height="18"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.7"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                >
                  <circle cx="10" cy="7" r="3" />
                  <path d="M4.5 16.5c0-2.7 2.5-4.5 5.5-4.5s5.5 1.8 5.5 4.5" />
                </svg>
              </span>
              <div>
                <h2 id="home-account-title">{t("home.account.title")}</h2>
                <p className="muted">{t("home.account.description")}</p>
              </div>
            </div>
            <div className="section-header-actions">
              <Link
                to={routePath({
                  id: RouteId.Account,
                  section: AccountSection.Security,
                })}
              >
                {t("home.account.managePasskeys")}
              </Link>
              <Link
                to={routePath({
                  id: RouteId.Account,
                  section: AccountSection.Profile,
                })}
              >
                {t("home.account.manage")} →
              </Link>
            </div>
          </div>
        </section>
      </div>
      {auth.isAuthenticated ? (
        <CreateBillingAccountDialog
          open={creating}
          onOpenChange={setCreating}
        />
      ) : null}
    </Page>
  );
}
