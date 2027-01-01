// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { createQueryOptions, useTransport } from "@connectrpc/connect-query";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import { useEffect } from "react";
import { billingAccountLabel } from "../account-names.ts";
import {
  BillingAccountProvider,
  Page,
  useBillingAccount,
} from "../components/shell.tsx";
import {
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../components/ui.tsx";
import { labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import {
  BillingSection,
  Link,
  RouteId,
  routePath,
  useRouter,
} from "../router.tsx";
import { InvoicesSection } from "./billing/invoices.tsx";
import { MembersSection } from "./billing/members.tsx";
import { OrganizationsSection } from "./billing/organizations.tsx";
import { OverviewSection } from "./billing/overview.tsx";
import { SettingsSection } from "./billing/settings.tsx";
import { TopUpQueueProvider } from "./billing/top-up.tsx";
import { UsageSection } from "./billing/usage.tsx";

/**
 * Route `billing-account`: one billing account with URL-synced sidebar
 * sections for overview, usage, linked organizations, members, invoices and
 * settings.
 */
export function BillingAccountPage({
  billingAccountId,
  section,
}: {
  billingAccountId: string;
  section: BillingSection;
}) {
  const transport = useTransport();
  const queryClient = useQueryClient();
  const { t } = useI18n();
  const accountQuery = createQueryOptions(
    BillingAccountService.method.getBillingAccount,
    { billingAccountId },
    { transport },
  );
  const account = useQuery({
    ...accountQuery,
    queryFn: async (context) => {
      const response = await accountQuery.queryFn(context);
      const { billingAccount } = response;
      if (billingAccount === undefined) {
        throw new ConnectError(
          "GetBillingAccount response is missing the billing account",
          Code.Internal,
        );
      }
      return { ...response, billingAccount };
    },
    // Observe fetch completion even when data and its timestamp stay the same.
    notifyOnChangeProps: "all",
  });
  const retryAccount = () => account.refetch({ cancelRefetch: false });

  if (account.isPending) {
    return (
      <Page showSidebar billingAccount={{ id: billingAccountId, section }}>
        <Loading label={t("billingAccount.loading")} />
      </Page>
    );
  }
  // A failed refetch of an account that has loaded keeps the page, its active
  // section and its dialogs, and shows a retryable notice above it. Only a
  // first-load failure, or a refetch that says the account is gone or no
  // longer readable for the caller, replaces the page.
  if (
    account.isLoadingError ||
    (account.isRefetchError && accountGone(account.error))
  ) {
    return (
      <Page showSidebar>
        <ErrorNotice error={account.error} onRetry={retryAccount} />
        <Link to={routePath({ id: RouteId.Billing })}>
          {t("common.goToBillingAccounts")}
        </Link>
      </Page>
    );
  }
  const billingAccount = account.data.billingAccount;
  const effectiveSection =
    section === BillingSection.Invoices &&
    !can(billingAccount.callerRole, Permission.ReadInvoices)
      ? BillingSection.Overview
      : section;

  return (
    <Page
      showSidebar
      billingAccount={{
        id: billingAccount.billingAccountId,
        name: billingAccount.name,
        role: billingAccount.callerRole,
        section: effectiveSection,
      }}
    >
      {/* Keep the page shell mounted when the account details arrive. */}
      <BillingAccountProvider
        value={{
          billingAccountId: billingAccount.billingAccountId,
          name: billingAccount.name,
          role: billingAccount.callerRole,
          queryKey: accountQuery.queryKey,
          readVersion:
            queryClient.getQueryState(accountQuery.queryKey)?.dataUpdateCount ??
            0,
        }}
      >
        <RefetchNotice
          error={account.isRefetchError ? account.error : undefined}
          onRetry={retryAccount}
        />
        <TopUpQueueProvider key={billingAccount.billingAccountId}>
          <BillingAccountBody
            requestedSection={section}
            section={effectiveSection}
          />
        </TopUpQueueProvider>
      </BillingAccountProvider>
    </Page>
  );
}

/**
 * Whether a failed refetch means that the caller cannot use the account any
 * more: it was deleted, or the caller was removed from it. Showing its stale
 * data would be wrong then. Any other failure is transient.
 */
function accountGone(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    (error.code === Code.NotFound || error.code === Code.PermissionDenied)
  );
}

function BillingAccountBody({
  requestedSection,
  section,
}: {
  requestedSection: BillingSection;
  section: BillingSection;
}) {
  const { billingAccountId, name, role } = useBillingAccount();
  const { navigate } = useRouter();
  const { t } = useI18n();
  const label = billingAccountLabel({ billingAccountId, name });

  // Persist the fallback in the URL so restoring invoice access later does
  // not unexpectedly reopen Invoices after the user landed on Overview. This
  // corrects the shown address, so it keeps the keyboard focus where it is, as
  // on the initial page load.
  useEffect(() => {
    if (requestedSection !== section) {
      navigate(
        routePath({
          id: RouteId.BillingAccount,
          billingAccountId,
          section,
        }),
        { replace: true, preserveFocus: true },
      );
    }
  }, [billingAccountId, navigate, requestedSection, section]);

  const headerTitle =
    section === BillingSection.Overview
      ? label
      : section === BillingSection.Usage
        ? t("billingAccount.tab.usage")
        : section === BillingSection.Organizations
          ? t("organizations.title")
          : section === BillingSection.Members
            ? t("members.title")
            : section === BillingSection.Invoices
              ? t("invoices.title")
              : t("billingAccount.tab.settings");

  const headerDescription =
    section === BillingSection.Overview
      ? t("billingAccount.yourRole", { role: t(labels.role(role)) })
      : section === BillingSection.Usage
        ? t("usage.pageDescription")
        : section === BillingSection.Organizations
          ? t("organizations.description")
          : section === BillingSection.Members
            ? t("members.pageDescription")
            : section === BillingSection.Invoices
              ? t("invoices.description")
              : t("settings.description");

  return (
    <>
      {section !== BillingSection.Overview ? (
        <p className="breadcrumb">
          <Link
            to={routePath({
              id: RouteId.BillingAccount,
              billingAccountId,
              section: BillingSection.Overview,
            })}
          >
            {label}
          </Link>
          <span className="muted" aria-hidden="true">
            {" · "}
          </span>
          <span className="muted">
            {t("billingAccount.yourRole", { role: t(labels.role(role)) })}
          </span>
        </p>
      ) : null}
      <PageHeader title={headerTitle} description={headerDescription} />
      {section === BillingSection.Overview ? (
        <OverviewSection />
      ) : section === BillingSection.Usage ? (
        <UsageSection />
      ) : section === BillingSection.Organizations ? (
        <OrganizationsSection />
      ) : section === BillingSection.Members ? (
        <MembersSection />
      ) : section === BillingSection.Invoices &&
        can(role, Permission.ReadInvoices) ? (
        <InvoicesSection />
      ) : (
        <SettingsSection />
      )}
    </>
  );
}
