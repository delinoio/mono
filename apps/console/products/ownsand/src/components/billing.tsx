// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@connectrpc/connect-query";
import {
  BillingPhase,
  BillingService,
  type OrganizationBilling,
} from "@delino/ownsand-protos/v1/billing_pb";
import { BillingReason, Role } from "@delino/ownsand-protos/v1/common_pb";
import { ACCOUNTS_URL } from "../config.ts";
import { formatTime, formatCredits } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { Link, RouteId, routePath } from "../router.tsx";
import type { Text } from "../text.ts";
import { ErrorNotice, showsFullError } from "./ui.tsx";

/** The host name of the billing site, which link texts show. */
export const ACCOUNTS_HOST = new URL(ACCOUNTS_URL).host;

/** The heading of the billing section of Settings, which billing links name. */
export const BILLING_SECTION_TITLE_ID = "billing-title";

function useBillingStatus(organizationId: string) {
  return useQuery(BillingService.method.getBillingStatus, {
    organizationId,
  });
}

export function useOrganizationBilling(organizationId: string) {
  const status = useBillingStatus(organizationId);
  return showsFullError(status) ? undefined : status.data?.billing;
}

export function billingBlocksCreation(phase: BillingPhase | undefined) {
  return phase === BillingPhase.BLOCKED || phase === BillingPhase.SUSPENDED;
}

/** Why the organization is blocked, in plain words. */
function reasonText(billing: OrganizationBilling, text: Text): string {
  // The threshold balance of an unpaid billing account.
  const amount = formatCredits(0n, text);
  switch (billing.reason) {
    case BillingReason.ACCOUNT_REQUIRED:
      return text.t("billingBanner.reason.accountRequired");
    case BillingReason.BLOCKED:
      return text.t("billingBanner.reason.blocked", { amount });
    case BillingReason.SUSPENDED:
      return billing.linked
        ? text.t("billingBanner.reason.suspendedUnpaid", { amount })
        : text.t("billingBanner.reason.suspendedUnlinked");
    default:
      return text.t("billingBanner.reason.other");
  }
}

/**
 * The billing banner of every organization page. Every member sees it while
 * the organization is `BLOCKED` or `SUSPENDED`. It reads `GetBillingStatus`,
 * which the console reads again after any call fails with a billing reason
 * (`watchBillingErrors` in `src/api.ts`). When the first status read fails,
 * the banner area shows a scoped error notice with a retry so the workspace
 * stays open and the member can recover without a reload. After a loaded
 * status, a terminal refresh error hides the banner and a transient refresh
 * error keeps the last loaded banner.
 */
export function BillingBanner({
  mockBilling,
  organizationId,
  role,
}: {
  organizationId: string;
  role: Role;
  mockBilling: boolean;
}) {
  const i18n = useI18n();
  const { t, lang } = i18n;
  const status = useBillingStatus(organizationId);
  if (
    status.data === undefined &&
    status.error !== null &&
    status.error !== undefined
  ) {
    return (
      <ErrorNotice
        error={status.error}
        onRetry={() => void status.refetch()}
        subject={t("billing.title")}
      />
    );
  }
  const billing = showsFullError(status) ? undefined : status.data?.billing;
  if (billing === undefined || !billingBlocksCreation(billing.phase)) {
    return null;
  }
  const suspended = billing.phase === BillingPhase.SUSPENDED;
  return (
    <section
      className="billing-banner"
      data-phase={suspended ? "suspended" : "blocked"}
      aria-labelledby="billing-banner-title"
    >
      <h2 id="billing-banner-title">
        {suspended
          ? t("billingBanner.suspendedTitle")
          : t("billingBanner.blockedTitle")}
      </h2>
      <p>{reasonText(billing, i18n)}</p>
      {suspended ? (
        <p>
          {t("billingBanner.suspendedEffects")}
          {billing.suspendTime
            ? ` ${t("billingBanner.suspendedSince", {
                time: formatTime(billing.suspendTime, lang),
              })}`
            : null}
        </p>
      ) : (
        <p>
          {t("billingBanner.blockedEffects")}
          {billing.suspendTime
            ? ` ${t("billingBanner.suspendOn", {
                time: formatTime(billing.suspendTime, lang),
              })}`
            : null}
        </p>
      )}
      <p className="billing-banner-actions">
        {billing.linked ||
        (!mockBilling && role === Role.OWNER) ? null : role === Role.OWNER ? (
          <Link
            to={`${routePath({ id: RouteId.Settings, organizationId })}?tab=billing`}
            revealId={BILLING_SECTION_TITLE_ID}
          >
            {t("billingBanner.linkAccount")}
          </Link>
        ) : (
          <span>{t("billingBanner.ownerMustLink")}</span>
        )}
        <a
          href={mockBilling ? ACCOUNTS_URL : `${ACCOUNTS_URL}/billing`}
          target="_blank"
          rel="noreferrer"
        >
          {t("billingBanner.manageBilling", { site: ACCOUNTS_HOST })}
        </a>
      </p>
    </section>
  );
}
