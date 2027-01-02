// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { createQueryOptions, useTransport } from "@connectrpc/connect-query";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  type BillingAccount,
  type BillingAccountRole,
  BillingAccountService,
  type GetBillingAccountResponse,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Ref, useEffect, useLayoutEffect, useRef } from "react";
import { billingAccountLabel, sharedNameAccountIds } from "../account-names.ts";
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
import { useAllPages } from "../paging.ts";
import { can, Permission } from "../roles.ts";
import {
  BillingSection,
  Link,
  RouteId,
  routePath,
  useRouter,
} from "../router.tsx";
import { sameBillingAccountId } from "../uuid.ts";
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
    queryFn: async (context): Promise<AccountRead> => {
      try {
        const response = await accountQuery.queryFn(context);
        const { billingAccount } = response;
        if (billingAccount === undefined) {
          throw new ConnectError(
            "GetBillingAccount response is missing the billing account",
            Code.Internal,
          );
        }
        return { ...response, billingAccount };
      } catch (error) {
        // A missing account is a successful read result, so it replaces the
        // cached account and stays until a read returns an account again.
        if (accountGone(error)) return { gone: error };
        throw error;
      }
    },
    // Observe fetch completion even when data and its timestamp stay the same.
    notifyOnChangeProps: "all",
  });
  const retryAccount = () => account.refetch({ cancelRefetch: false });
  const headingRef = useRef<HTMLHeadingElement>(null);
  const retryActionRef = useRef<HTMLButtonElement>(null);
  const retryActionFocused = useRef(false);
  const recovery =
    account.isLoadingError ||
    (account.data !== undefined && "gone" in account.data);
  const knownAccounts = useAllPages(
    BillingAccountService.method.listBillingAccounts,
    {},
    (page) => ({
      items: page.billingAccounts,
      nextPageToken: page.nextPageToken,
    }),
    (account) => account.billingAccountId,
    {
      enabled: false,
      refetchOnMount: false,
      refetchOnWindowFocus: false,
    },
  );
  const target = knownAccounts.items.find((item) =>
    sameBillingAccountId(item.billingAccountId, billingAccountId),
  );
  const sharedName =
    target !== undefined &&
    sharedNameAccountIds(knownAccounts.items).has(target.billingAccountId);

  // The router stops waiting for the delayed billing account heading when the
  // user focuses the recovery action. Track whether the user's focus is still
  // on that action so that a successful retry can restore it to the heading.
  useEffect(() => {
    if (!recovery) return;
    const onFocusIn = (event: FocusEvent) => {
      retryActionFocused.current = event.target === retryActionRef.current;
    };
    document.addEventListener("focusin", onFocusIn);
    return () => document.removeEventListener("focusin", onFocusIn);
  }, [recovery]);
  useLayoutEffect(() => {
    if (recovery || account.isPending) return;
    const focusHeading = retryActionFocused.current;
    retryActionFocused.current = false;
    if (focusHeading && document.activeElement === document.body) {
      headingRef.current?.focus({ preventScroll: true });
    }
  }, [account.isPending, recovery]);

  // A failed refetch of an account that has loaded keeps the page, its active
  // section and its dialogs, and shows a retryable notice above it. Only a
  // first-load failure, or a read that says the account is gone or no longer
  // readable for the caller, replaces the page content. That recovery view
  // stays until a successful read supplies the account again, so a failed
  // retry does not restore the stale account.
  const goneError =
    account.data !== undefined && "gone" in account.data
      ? account.data.gone
      : undefined;
  const billingAccount =
    !recovery && account.data !== undefined && !("gone" in account.data)
      ? account.data.billingAccount
      : undefined;
  const effectiveSection =
    billingAccount !== undefined &&
    section === BillingSection.Invoices &&
    !can(billingAccount.callerRole, Permission.ReadInvoices)
      ? BillingSection.Overview
      : section;
  const pageAccount = recovery
    ? {
        id: billingAccountId,
        name: target?.name ?? billingAccountId,
        role: target?.callerRole,
        section,
      }
    : billingAccount !== undefined
      ? {
          id: billingAccount.billingAccountId,
          name: billingAccount.name,
          role: billingAccount.callerRole,
          section: effectiveSection,
        }
      : { id: billingAccountId, section };

  return (
    <Page showSidebar billingAccount={pageAccount}>
      {/* Keep the page shell mounted across loading, recovery and loaded states. */}
      {account.isPending ? (
        <Loading label={t("billingAccount.loading")} />
      ) : recovery ? (
        <BillingAccountRecovery
          billingAccountId={billingAccountId}
          section={section}
          target={target}
          sharedName={sharedName}
          error={account.error ?? goneError}
          onRetry={retryAccount}
          retryRef={retryActionRef}
          headingRef={headingRef}
        />
      ) : billingAccount !== undefined ? (
        <BillingAccountProvider
          value={{
            billingAccountId: billingAccount.billingAccountId,
            name: billingAccount.name,
            role: billingAccount.callerRole,
            queryKey: accountQuery.queryKey,
            readVersion:
              queryClient.getQueryState(accountQuery.queryKey)
                ?.dataUpdateCount ?? 0,
          }}
        >
          <RefetchNotice
            error={account.isRefetchError ? account.error : undefined}
            onRetry={retryAccount}
          />
          <TopUpQueueProvider key={billingAccount.billingAccountId}>
            <BillingAccountBody
              headingRef={headingRef}
              requestedSection={section}
              section={effectiveSection}
            />
          </TopUpQueueProvider>
        </BillingAccountProvider>
      ) : null}
    </Page>
  );
}

/**
 * The content of a first-load or gone-account recovery view inside the
 * billing account page. Keep Page as its parent so the shell stays mounted
 * across recovery transitions. When the switcher has already listed the
 * target account, keep its name, role and section visible so the reader can
 * tell which page the retry reads.
 */
function BillingAccountRecovery({
  billingAccountId,
  section,
  target,
  sharedName,
  error,
  onRetry,
  retryRef,
  headingRef,
}: {
  billingAccountId: string;
  section: BillingSection;
  target: BillingAccount | undefined;
  sharedName: boolean;
  error: unknown;
  onRetry: () => Promise<unknown> | void;
  retryRef: Ref<HTMLButtonElement>;
  headingRef: Ref<HTMLHeadingElement>;
}) {
  const { t } = useI18n();
  const label =
    target === undefined ? billingAccountId : billingAccountLabel(target);
  const role = target?.callerRole;
  const roleText =
    role === undefined
      ? undefined
      : t("billingAccount.yourRole", { role: t(labels.role(role)) });
  const identity = sharedName
    ? t("billingAccounts.accountId", { id: billingAccountId })
    : undefined;
  const sectionDescription = billingSectionDescription(section, role, t);
  const description =
    section === BillingSection.Overview && identity !== undefined
      ? sectionDescription === undefined
        ? identity
        : `${sectionDescription} · ${identity}`
      : sectionDescription;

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
          {roleText !== undefined ? (
            <>
              <span className="muted" aria-hidden="true">
                {" · "}
              </span>
              <span className="muted">{roleText}</span>
            </>
          ) : null}
          {identity !== undefined ? (
            <>
              <span className="muted" aria-hidden="true">
                {" · "}
              </span>
              <span className="muted">{identity}</span>
            </>
          ) : null}
        </p>
      ) : null}
      <PageHeader
        headingRef={headingRef}
        title={billingSectionTitle(section, label, t)}
        description={description}
      />
      <ErrorNotice error={error} onRetry={onRetry} retryRef={retryRef} />
      <Link to={routePath({ id: RouteId.Billing })}>
        {t("common.goToBillingAccounts")}
      </Link>
    </>
  );
}

type Translate = ReturnType<typeof useI18n>["t"];

function billingSectionTitle(
  section: BillingSection,
  label: string,
  t: Translate,
): string {
  switch (section) {
    case BillingSection.Overview:
      return label;
    case BillingSection.Usage:
      return t("billingAccount.tab.usage");
    case BillingSection.Organizations:
      return t("organizations.title");
    case BillingSection.Members:
      return t("members.title");
    case BillingSection.Invoices:
      return t("invoices.title");
    case BillingSection.Settings:
      return t("billingAccount.tab.settings");
  }
}

function billingSectionDescription(
  section: BillingSection,
  role: BillingAccountRole | undefined,
  t: Translate,
): string | undefined {
  switch (section) {
    case BillingSection.Overview:
      return role === undefined
        ? undefined
        : t("billingAccount.yourRole", { role: t(labels.role(role)) });
    case BillingSection.Usage:
      return t("usage.pageDescription");
    case BillingSection.Organizations:
      return t("organizations.description");
    case BillingSection.Members:
      return t("members.pageDescription");
    case BillingSection.Invoices:
      return t("invoices.description");
    case BillingSection.Settings:
      if (role === undefined) return undefined;
      return can(role, Permission.DeleteAccount)
        ? t("settings.description.owner")
        : can(role, Permission.ManageMembers)
          ? t("settings.description.admin")
          : t("settings.description.viewer");
  }
}

/** The loaded account, or the error of a read that says it is gone. */
type AccountRead =
  | (GetBillingAccountResponse & { billingAccount: BillingAccount })
  | { gone: ConnectError };

/**
 * Whether a failed read means that the caller cannot use the account any
 * more: it was deleted, or the caller was removed from it. Showing its stale
 * data would be wrong then. Any other failure is transient.
 */
function accountGone(error: unknown): error is ConnectError {
  return (
    error instanceof ConnectError &&
    (error.code === Code.NotFound || error.code === Code.PermissionDenied)
  );
}

function BillingAccountBody({
  headingRef,
  requestedSection,
  section,
}: {
  headingRef: Ref<HTMLHeadingElement>;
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

  const headerTitle = billingSectionTitle(section, label, t);
  const headerDescription = billingSectionDescription(section, role, t);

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
      <PageHeader
        title={headerTitle}
        description={headerDescription}
        headingRef={headingRef}
      />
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
