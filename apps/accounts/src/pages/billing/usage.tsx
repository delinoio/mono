// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useInfiniteQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  skipToken,
  useInfiniteQuery as useTanStackInfiniteQuery,
  useQuery,
} from "@tanstack/react-query";
import { Badge } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { DataTable, DataTableRegion } from "delino-ui/data-table";
import { useEffect, useRef, useState } from "react";
import { LIST_PAGE_SIZE } from "../../api.ts";
import { useBillingAccount } from "../../components/shell.tsx";
import { useCurrentUtcMonth } from "../../current-utc-month.ts";
import {
  Empty,
  ErrorNotice,
  InfiniteListNotice,
  Loading,
} from "../../components/ui.tsx";
import {
  addMonths,
  formatMonth,
  formatQuantity,
  formatTime,
  formatUtcTime,
  labels,
  meterFromId,
  meterLabel,
  serviceLabel,
  serviceName,
  type UtcMonth,
} from "../../format.ts";
import { useI18n } from "../../i18n.ts";
import type { Text } from "../../text.ts";
import {
  CreditService,
  type LedgerEntry,
  LedgerEntryKind,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingUsageService,
  type ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { formatCredits } from "../../money.ts";
import {
  getNextUnusedPageParam,
  isListExhausted,
  isReadOnBlocked,
  useAllPages,
} from "../../paging.ts";

/** The usage tab: the monthly usage summary and the ledger. */
export function UsageSection() {
  return (
    <div className="stack">
      <UsageSummary />
      <Ledger />
    </div>
  );
}

function monthIndex(value: UtcMonth): number {
  return value.year * 12 + value.month;
}

function UsageSummary() {
  const { billingAccountId } = useBillingAccount();
  // The upper limit of the picker follows the clock; the selected month does not.
  const now = useCurrentUtcMonth();
  const [month, setMonth] = useState<UtcMonth>(now);
  const previousMonthRef = useRef<HTMLButtonElement>(null);
  const linkedOrgs = useAllPages(
    BillingUsageService.method.listLinkedOrganizations,
    { billingAccountId },
    (page) => ({
      items: page.linkedOrganizations,
      nextPageToken: page.nextPageToken,
    }),
    (org) => `${org.service}/${org.organizationId}`,
  );
  // A linked organization is identified by its service and its exact
  // organization ID: services can reuse the same ID, and IDs can differ only
  // by letter case.
  const orgNames = new Map<ServiceId, Map<string, string>>();
  for (const org of linkedOrgs.items) {
    if (org.organizationName === "") {
      continue;
    }
    const names = orgNames.get(org.service);
    if (names === undefined) {
      orgNames.set(
        org.service,
        new Map([[org.organizationId, org.organizationName]]),
      );
    } else {
      names.set(org.organizationId, org.organizationName);
    }
  }
  const orgNamesError =
    linkedOrgs.error ?? linkedOrgs.refreshError ?? linkedOrgs.continuationError;
  const retryOrgNames = linkedOrgs.continuationError
    ? linkedOrgs.retryContinuation
    : linkedOrgs.refetch;
  const options = createInfiniteQueryOptions(
    BillingUsageService.method.listUsageSummary,
    {
      billingAccountId,
      year: month.year,
      month: month.month,
      pageSize: LIST_PAGE_SIZE,
      pageToken: "",
    },
    {
      transport: useTransport(),
      pageParamKey: "pageToken",
      getNextPageParam: getNextUnusedPageParam,
    },
  );
  // A refresh replaces the cached rows only after all loaded pages succeed.
  // Each page already carries the full total for this account and month.
  const totalKey = [...options.queryKey, "monthly-total"];
  const { data: latestTotal } = useQuery<bigint>({
    queryKey: totalKey,
    queryFn: skipToken,
  });
  const summary = useTanStackInfiniteQuery({
    ...options,
    queryFn: async (context) => {
      const page = await options.queryFn(context);
      if (!context.signal.aborted) {
        context.client.setQueryData(totalKey, page.totalAmountUsdMicros);
      }
      return page;
    },
  });
  // A service change can cancel a continuation and refresh only the pages
  // already in the cache. Keep the requested depth, never the old cursor.
  const pendingPage = useRef<{ month: UtcMonth; depth: number } | null>(null);
  const depth = summary.data?.pages.length ?? 0;
  const { fetchNextPage, hasNextPage, isFetchNextPageError } = summary;
  const blocked = isReadOnBlocked(summary);
  useEffect(() => {
    const pending = pendingPage.current;
    if (!pending) return;
    if (
      pending.month !== month ||
      depth >= pending.depth ||
      !hasNextPage ||
      isFetchNextPageError
    ) {
      pendingPage.current = null;
      return;
    }
    if (!blocked) void fetchNextPage({ cancelRefetch: false });
  }, [
    month,
    depth,
    hasNextPage,
    isFetchNextPageError,
    blocked,
    fetchNextPage,
    // A fast refresh can finish with identical pages between renders.
    summary.dataUpdatedAt,
  ]);
  const rows = summary.data?.pages.flatMap((page) => page.rows) ?? [];
  const total = latestTotal ?? summary.data?.pages.at(-1)?.totalAmountUsdMicros;
  const i18n = useI18n();
  const { lang, t, rich } = i18n;
  return (
    <section className="section" aria-labelledby="usage-title">
      <div className="section-header">
        <h2 id="usage-title">{t("usage.title")}</h2>
        <div className="month-picker">
          {monthIndex(month) < monthIndex(now) ? (
            <Button
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() => {
                setMonth(now);
                // The button unmounts when the month becomes current, so keep
                // the keyboard focus on the next control in the picker.
                previousMonthRef.current?.focus();
              }}
            >
              {t("usage.currentMonth")}
            </Button>
          ) : null}
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            aria-label={t("usage.previousMonth")}
            ref={previousMonthRef}
            disabled={month.year <= 2000 && month.month <= 1}
            onClick={() => setMonth(addMonths(month, -1))}
          >
            ‹
          </Button>
          <span aria-live="polite" className="month-label">
            {t("usage.month", { month: formatMonth(month, lang) })}
          </span>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            aria-label={t("usage.nextMonth")}
            disabled={monthIndex(month) >= monthIndex(now)}
            onClick={() => setMonth(addMonths(month, 1))}
          >
            ›
          </Button>
        </div>
      </div>
      {orgNamesError ? (
        <ErrorNotice
          error={orgNamesError}
          message={t("usage.organizationNamesUnavailable")}
          onRetry={retryOrgNames}
        />
      ) : null}
      <InfiniteListNotice list={summary} />
      {summary.isPending ? (
        <Loading label={t("usage.loading")} />
      ) : summary.isLoadingError ? (
        <ErrorNotice
          error={summary.error}
          onRetry={() => void summary.refetch()}
        />
      ) : (
        <>
          <p className="usage-total">
            {rich("usage.total", {
              amount: (
                <strong aria-label={t("usage.totalLabel")}>
                  {formatCredits(total ?? 0n, i18n)}
                </strong>
              ),
            })}
          </p>
          {rows.length === 0 ? (
            isListExhausted(summary.data) ? (
              <Empty title={t("usage.empty")} />
            ) : null
          ) : (
            <DataTableRegion
              className="table-wrap"
              aria-labelledby="usage-table-caption"
            >
              <DataTable className="table">
                <caption id="usage-table-caption" className="visually-hidden">
                  {t("usage.caption")}
                </caption>
                <thead>
                  <tr>
                    <th scope="col">{t("usage.column.service")}</th>
                    <th scope="col">{t("usage.column.organization")}</th>
                    <th scope="col">{t("usage.column.meter")}</th>
                    <th scope="col" className="numeric">
                      {t("usage.column.quantity")}
                    </th>
                    <th scope="col" className="numeric">
                      {t("usage.column.cost")}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => {
                    const resolvedName = orgNames
                      .get(row.service)
                      ?.get(row.organizationId);
                    return (
                      <tr
                        key={`${row.service}/${row.organizationId}/${row.meter}`}
                      >
                        <td>
                          <Badge>{serviceName(row.service, i18n)}</Badge>
                        </td>
                        <td>
                          {resolvedName ? (
                            <div className="org-cell">
                              <span className="org-cell-name">
                                {resolvedName}
                              </span>
                              <code className="muted org-id">
                                {row.organizationId}
                              </code>
                            </div>
                          ) : (
                            <code className="org-id">{row.organizationId}</code>
                          )}
                        </td>
                        <td>{t(labels.meter(row.meter))}</td>
                        <td className="numeric">
                          {formatQuantity(row.quantity, row.meter, i18n)}
                        </td>
                        <td className="numeric">
                          {formatCredits(row.amountUsdMicros, i18n)}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </DataTable>
            </DataTableRegion>
          )}
          {summary.hasNextPage ? (
            <Button
              variant={ButtonVariant.Secondary}
              disabled={blocked}
              onClick={() => {
                pendingPage.current = { month, depth: depth + 1 };
                void fetchNextPage({ cancelRefetch: false });
              }}
            >
              {t("usage.showMore")}
            </Button>
          ) : null}
        </>
      )}
    </section>
  );
}

function ledgerDetails(entry: LedgerEntry, text: Text): string {
  if (entry.kind !== LedgerEntryKind.USAGE) {
    // A product name and an identifier: nothing to translate.
    return entry.paddleTransactionId !== ""
      ? `Paddle ${entry.paddleTransactionId}`
      : "";
  }
  return [
    serviceLabel(entry.service, text),
    entry.organizationId,
    meterLabel(entry.meter, text),
    formatQuantity(entry.quantity, meterFromId(entry.meter), text),
    // The posting time is in the browser time zone, so a late report can show
    // a later month than the window it bills. Name that UTC window here.
    text.t("ledger.usageWindow", {
      window: formatUtcTime(entry.windowStart, text.lang),
    }),
  ]
    .filter((part) => part !== "")
    .join(" · ");
}

function ledgerAmount(entry: LedgerEntry, i18n: Text): string {
  const text = formatCredits(entry.amountUsdMicros, i18n);
  return entry.amountUsdMicros > 0n ? `+${text}` : text;
}

function Ledger() {
  const { billingAccountId } = useBillingAccount();
  const ledger = useInfiniteQuery(
    CreditService.method.listLedgerEntries,
    { billingAccountId, pageSize: 50, pageToken: "" },
    {
      pageParamKey: "pageToken",
      getNextPageParam: getNextUnusedPageParam,
    },
  );
  const entries =
    ledger.data?.pages.flatMap((page) => page.ledgerEntries) ?? [];
  const i18n = useI18n();
  const { lang, t } = i18n;
  return (
    <section className="section" aria-labelledby="ledger-title">
      <h2 id="ledger-title">{t("ledger.title")}</h2>
      <p className="muted">{t("ledger.description")}</p>
      <InfiniteListNotice list={ledger} />
      {ledger.isPending ? (
        <Loading label={t("ledger.loading")} />
      ) : ledger.isLoadingError ? (
        <ErrorNotice
          error={ledger.error}
          onRetry={() => void ledger.refetch()}
        />
      ) : entries.length === 0 && isListExhausted(ledger.data) ? (
        <Empty title={t("ledger.empty")} />
      ) : (
        <>
          {entries.length > 0 ? (
            <ul className="list" role="list" aria-label={t("ledger.list")}>
              {entries.map((entry) => {
                const details = ledgerDetails(entry, i18n);
                return (
                  <li key={entry.ledgerEntryId} className="list-row ledger-row">
                    <div className="list-main">
                      <span className="list-title">
                        {t(labels.ledgerKind(entry.kind))}
                      </span>
                      <span className="muted ledger-details">
                        {formatTime(entry.createTime, lang)}
                        {details !== "" ? ` · ${details}` : ""}
                      </span>
                    </div>
                    <div className="list-amount">
                      <span
                        className={
                          entry.amountUsdMicros > 0n
                            ? "amount amount-positive"
                            : "amount"
                        }
                      >
                        {ledgerAmount(entry, i18n)}
                      </span>
                      <span className="muted">
                        {t("ledger.balance", {
                          amount: formatCredits(
                            entry.balanceAfterUsdMicros,
                            i18n,
                          ),
                        })}
                      </span>
                    </div>
                  </li>
                );
              })}
            </ul>
          ) : null}
          {ledger.hasNextPage ? (
            <Button
              variant={ButtonVariant.Secondary}
              // A refresh of the loaded pages (a window-focus refetch, for
              // example) holds the continuation token of its first page
              // until it finishes. Reading on with the cached token would
              // cancel the refresh or skip rows, so wait for the refresh,
              // and after a failed one wait for its retry. `cancelRefetch:
              // false` keeps a click that races with a refresh from
              // cancelling it.
              disabled={isReadOnBlocked(ledger)}
              onClick={() =>
                void ledger.fetchNextPage({ cancelRefetch: false })
              }
            >
              {t("ledger.showOlder")}
            </Button>
          ) : null}
        </>
      )}
    </section>
  );
}
