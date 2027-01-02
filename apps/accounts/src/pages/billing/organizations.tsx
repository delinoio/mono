// SPDX-License-Identifier: Apache-2.0
import { AccountService } from "@delino/accounts-protos/v1/account_pb";
import {
  ProductBillingAction,
  BillingStatus,
  BillingUsageService,
  type LinkedOrganization,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import {
  createConnectQueryKey,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  onlineManager,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { TextField } from "delino-ui/text-field";
import { Button, ButtonVariant } from "delino-ui/button";
import { toast } from "delino-ui/toast";
import { cancelPendingFirstRead, invalidateServices } from "../../api.ts";
import { useActionFailure } from "../../components/action-failure.tsx";
import { can, Permission } from "../../roles.ts";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { useBillingAccount } from "../../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  Loading,
  MorePages,
  RefetchNotice,
} from "../../components/ui.tsx";
import { suiteAppUrls } from "../../config.ts";
import { errorMessage, formatDate, labels, serviceName } from "../../format.ts";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import { useAllPages } from "../../paging.ts";

function StatusBadge({ org }: { org: LinkedOrganization }) {
  const { t } = useI18n();
  const status = org.status?.status ?? BillingStatus.UNSPECIFIED;
  const reason = org.status
    ? labels.billingStatusReason[org.status.reason]
    : undefined;
  const statusLabel = t(labels.billingStatus(status));
  const text =
    reason === undefined
      ? statusLabel
      : t("organizations.statusWithReason", {
          status: statusLabel,
          reason: t(reason),
        });
  return (
    <Badge
      className={
        reason === undefined ? undefined : "linked-organization-status"
      }
      variant={
        status === BillingStatus.ALLOWED
          ? BadgeVariant.Success
          : status === BillingStatus.UNSPECIFIED
            ? BadgeVariant.Neutral
            : BadgeVariant.DangerSubtle
      }
    >
      {text}
    </Badge>
  );
}

/** The organizations section: linked organizations with direct console links. */
export function OrganizationsSection() {
  const { billingAccountId, role } = useBillingAccount();
  const orgs = useAllPages(
    BillingUsageService.method.listLinkedOrganizations,
    { billingAccountId },
    (page) => ({
      items: page.linkedOrganizations,
      nextPageToken: page.nextPageToken,
    }),
    (org) => `${org.service}/${org.organizationId}`,
  );
  const i18n = useI18n();
  const { lang, t } = i18n;
  const urls = suiteAppUrls();
  return (
    <div className="stack">
      {can(role, Permission.ManagePayments) && (
        <ProductBilling key={billingAccountId} account={billingAccountId} />
      )}
      <section className="section" aria-label={t("organizations.title")}>
        <RefetchNotice error={orgs.refreshError} onRetry={orgs.refetch} />
        {orgs.isPending ? (
          <Loading label={t("organizations.loading")} />
        ) : orgs.error ? (
          <ErrorNotice error={orgs.error} onRetry={orgs.refetch} />
        ) : orgs.items.length === 0 && orgs.isExhausted ? (
          <Empty title={t("organizations.empty")} />
        ) : (
          <>
            {orgs.items.length > 0 ? (
              <ul
                className="list"
                role="list"
                aria-label={t("organizations.title")}
              >
                {orgs.items.map((org) => (
                  <li
                    key={`${org.service}/${org.organizationId}`}
                    className="list-row"
                  >
                    <div className="list-main">
                      <div className="list-title-row">
                        <span className="list-title">
                          {org.organizationName !== ""
                            ? org.organizationName
                            : org.organizationId}
                        </span>
                        <Badge>{serviceName(org.service, i18n)}</Badge>
                      </div>
                      {org.organizationSlug && (
                        <span className="muted">
                          {t("products.slug")}{" "}
                          <code>{org.organizationSlug}</code>
                        </span>
                      )}
                      <span className="muted">
                        <code>{org.organizationId}</code>
                      </span>
                      <span className="muted">
                        {t("organizations.details", {
                          service: serviceName(org.service, i18n),
                          date: formatDate(org.linkTime, lang),
                        })}
                      </span>
                    </div>
                    <div className="list-actions">
                      <StatusBadge org={org} />
                      {org.service === ServiceId.OWNSAND ? (
                        <a
                          href={`${urls.console}/orgs/${encodeURIComponent(org.organizationId)}/ownsand/settings`}
                          aria-label={`${t("organizations.openInService", {
                            service: "OwnSand",
                          })} ${org.organizationId}`}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {t("organizations.openInService", {
                            service: "OwnSand",
                          })}{" "}
                          →
                        </a>
                      ) : null}
                    </div>
                  </li>
                ))}
              </ul>
            ) : null}
            <MorePages pages={orgs} />
          </>
        )}
      </section>
    </div>
  );
}

/**
 * Whether a request can leave the browser now. React Query pauses online-only
 * mutations on `onlineManager`. `navigator.onLine` covers a page that loaded
 * offline before an `offline` event reached the manager.
 */
function isOnline(): boolean {
  return onlineManager.isOnline() && navigator.onLine !== false;
}

function subscribeOnline(onChange: () => void): () => void {
  const unsubscribe = onlineManager.subscribe(onChange);
  window.addEventListener("online", onChange);
  window.addEventListener("offline", onChange);
  return () => {
    unsubscribe();
    window.removeEventListener("online", onChange);
    window.removeEventListener("offline", onChange);
  };
}

// Keep in sync with teamSlug in servers/accounts-api/internal/api/organization.go.
const DIRECTORY_SLUG_PATTERN = /^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/;

const productBillingMutationKey = ["accounts", "setProductBilling"] as const;

function productBillingSlug(variables: unknown): string | undefined {
  return (variables as { organizationSlug?: string } | undefined)
    ?.organizationSlug;
}

function ProductBilling({ account }: { account: string }) {
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { t } = i18n;
  const [slug, setSlug] = useState("");
  const online = useSyncExternalStore(subscribeOnline, isOnline);
  const [slugRejected, setSlugRejected] = useState(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const client = useQueryClient();
  const transport = useTransport();
  const failure = useActionFailure();
  const mutationKey = [...productBillingMutationKey, account];
  const update = useMutation(BillingUsageService.method.setProductBilling, {
    mutationKey,
    // Never pause this billing change for a later replay: React Query would
    // send it on reconnection after the user left this page. The form blocks
    // offline submission, and this mode makes a request that starts as
    // connectivity ends fail visibly instead of waiting in the cache.
    networkMode: "always",
    onSuccess: async () => {
      // Match both the full list and the preview if the user opened Overview
      // while the update was pending. Neither may reuse an older first read.
      const cancellation = cancelPendingFirstRead(client, {
        queryKey: createConnectQueryKey({
          schema: BillingUsageService.method.listLinkedOrganizations,
          transport,
          input: { billingAccountId: account },
          cardinality: "infinite",
          pageParamKey: "pageToken",
        }),
        exact: false,
      });
      if (cancellation) await cancellation;
      // Linking or unlinking the personal organization changes whether it
      // blocks account deletion. Mark the deletion checklist stale so
      // returning to Danger zone reads the new status instead of reusing a
      // cached one within the freshness window.
      await Promise.all([
        invalidateServices(client, BillingUsageService),
        client.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: AccountService.method.getAccountDeletionStatus,
            cardinality: undefined,
          }),
        }),
      ]);
    },
  });
  const pendingFilters = {
    mutationKey,
    exact: true,
    status: "pending",
  } as const;
  // The mutation outlives this section when the user changes tabs, so its
  // pending state is kept for its billing account and slug outside component
  // state.
  const pendingSlugs = useMutationState({
    filters: pendingFilters,
    select: (mutation) => productBillingSlug(mutation.state.variables),
  });
  const pendingForSlug = (organizationSlug: string) =>
    pendingSlugs.includes(organizationSlug) ||
    client.isMutating({
      ...pendingFilters,
      predicate: (mutation) =>
        productBillingSlug(mutation.state.variables) === organizationSlug,
    }) > 0;
  const trimmedSlug = slug.trim();
  const slugValid = DIRECTORY_SLUG_PATTERN.test(trimmedSlug);
  const pending = pendingForSlug(trimmedSlug);
  async function submit(action: ProductBillingAction) {
    if (!isOnline()) return;
    if (!slugValid) {
      if (trimmedSlug !== "") setSlugRejected(true);
      return;
    }
    if (update.isPending || pending) return;
    try {
      await update.mutateAsync({
        billingAccountId: account,
        organizationSlug: trimmedSlug,
        action,
      });
      if (mounted.current) {
        failure.clear();
        setSlug("");
        setSlugRejected(false);
      }
      toast.success(currentI18n.current.t("products.saved"));
    } catch (error) {
      if (mounted.current) {
        failure.report(error);
      } else {
        // The section is gone, so its inline sign-in notice cannot show the
        // failure after the user left it.
        toast.error(errorMessage(error, currentI18n.current));
      }
    }
  }
  const disabled = update.isPending || pending || trimmedSlug === "" || !online;
  const error =
    slugRejected && trimmedSlug !== "" && !slugValid
      ? t("products.slugInvalid")
      : undefined;
  return (
    <section className="section stack">
      <p>{t("products.help")}</p>
      <TextField
        label={t("products.slug")}
        description={t("products.slugDescription")}
        value={slug}
        disabled={update.isPending}
        error={error}
        onChange={(e) => setSlug(e.target.value)}
      />
      <div className="list-actions">
        <Button
          disabled={disabled}
          onClick={() => submit(ProductBillingAction.LINK)}
        >
          {t("products.link")}
        </Button>
        <Button
          variant={ButtonVariant.Secondary}
          disabled={disabled}
          onClick={() => submit(ProductBillingAction.UNLINK)}
        >
          {t("products.unlink")}
        </Button>
      </div>
      {online ? null : (
        <p className="muted" role="status">
          {t("products.offline")}
        </p>
      )}
      {failure.notice}
    </section>
  );
}
