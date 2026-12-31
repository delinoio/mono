// SPDX-License-Identifier: Apache-2.0
import { useInfiniteQuery, useTransport } from "@connectrpc/connect-query";
import { createClient } from "@connectrpc/connect";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useLayoutEffect, useMemo, useRef } from "react";
import { LIST_PAGE_SIZE } from "../../api.ts";
import { useActionFailure } from "../../components/action-failure.tsx";
import { useBillingAccount } from "../../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  InfiniteListNotice,
  Loading,
} from "../../components/ui.tsx";
import { formatDate, labels } from "../../format.ts";
import {
  CreditService,
  type Invoice,
  LedgerEntryKind,
} from "@delino/accounts-protos/v1/credit_pb";
import { useI18n } from "../../i18n.ts";
import { formatUsd } from "../../money.ts";
import {
  getNextUnusedPageParam,
  isListExhausted,
  isReadOnBlocked,
} from "../../paging.ts";

/**
 * Opens an empty tab synchronously, inside the click, so that pop-up
 * blockers allow it, and returns functions that navigate it to the invoice
 * once the link arrives or close it on failure. A blocked pop-up can use the
 * current tab while the initiating view is still active.
 */
const invoiceWindow = {
  prepare(): {
    navigate(url: string, canNavigateCurrentTab: boolean): void;
    close(): void;
  } {
    const opened = window.open("", "_blank");
    if (opened !== null) {
      // The invoice page must not reach back into the app.
      opened.opener = null;
    }
    return {
      navigate(url, canNavigateCurrentTab) {
        if (opened === null && canNavigateCurrentTab) {
          window.location.assign(url);
        } else if (opened !== null && !opened.closed) {
          opened.location.replace(url);
        }
      },
      close() {
        opened?.close();
      },
    };
  },
};

/**
 * The invoices tab (owner and admin only): completed Paddle transactions and
 * a short-lived link to each invoice PDF. The link is fetched only when the
 * user opens it and is never stored or logged.
 */
export function InvoicesSection() {
  const { billingAccountId } = useBillingAccount();
  const transport = useTransport();
  // A direct client instead of a cached query: the link expires soon, so it
  // must not live in the React Query cache.
  const client = useMemo(
    () => createClient(CreditService, transport),
    [transport],
  );
  const invoices = useInfiniteQuery(
    CreditService.method.listInvoices,
    { billingAccountId, pageSize: LIST_PAGE_SIZE, pageToken: "" },
    {
      pageParamKey: "pageToken",
      getNextPageParam: getNextUnusedPageParam,
    },
  );
  const list = invoices.data?.pages.flatMap((page) => page.invoices) ?? [];
  const actionFailure = useActionFailure();
  const { lang, t, rich } = useI18n();
  const viewSignal = useRef<AbortSignal | undefined>(undefined);
  useLayoutEffect(() => {
    const controller = new AbortController();
    viewSignal.current = controller.signal;
    // Revoke same-tab navigation as soon as this view leaves the screen.
    return () => controller.abort();
  }, [billingAccountId]);

  // Orders the opens: only the latest click may fall back to the current tab
  // when its pop-up is blocked, and only the latest click reports or clears
  // the sign-in notice. Requests settle in any order, so a slow success or
  // failure of an older click must not replace or hide the result of a newer
  // click. An open pop-up still receives its link regardless of click order.
  const latestOpen = useRef(0);

  const open = async (invoice: Invoice) => {
    const initiatingView = viewSignal.current;
    const request = ++latestOpen.current;
    const target = invoiceWindow.prepare();
    try {
      const res = await client.getInvoiceUrl({
        billingAccountId,
        paddleTransactionId: invoice.paddleTransactionId,
      });
      target.navigate(
        res.invoiceUrl,
        initiatingView?.aborted === false && request === latestOpen.current,
      );
      if (request === latestOpen.current) actionFailure.clear();
    } catch (error) {
      // The reserved tab of any failed click closes, but only the latest
      // click reports: a stale failure says nothing about the invoice that
      // the user asked for last.
      target.close();
      if (request === latestOpen.current) actionFailure.report(error);
    }
  };
  return (
    <section className="section" aria-label={t("invoices.title")}>
      <InfiniteListNotice list={invoices} />
      {actionFailure.notice}
      {invoices.isPending ? (
        <Loading label={t("invoices.loading")} />
      ) : invoices.isLoadingError ? (
        <ErrorNotice
          error={invoices.error}
          onRetry={() => void invoices.refetch()}
        />
      ) : list.length === 0 && isListExhausted(invoices.data) ? (
        <Empty title={t("invoices.empty")} />
      ) : (
        <>
          {list.length > 0 ? (
            <ul className="list" role="list" aria-label={t("invoices.title")}>
              {list.map((invoice) => (
                <li key={invoice.paddleTransactionId} className="list-row">
                  <div className="list-main">
                    <div className="list-title-row">
                      <span className="list-title">
                        {t("invoices.summary", {
                          kind: t(labels.ledgerKind(invoice.kind)),
                          amount: formatUsd(invoice.amountUsdMicros, lang),
                        })}
                      </span>
                      <Badge
                        variant={
                          invoice.kind === LedgerEntryKind.MANUAL_TOP_UP ||
                          invoice.kind === LedgerEntryKind.AUTO_TOP_UP
                            ? BadgeVariant.AccentSubtle
                            : BadgeVariant.Neutral
                        }
                      >
                        {t(labels.ledgerKind(invoice.kind))}
                      </Badge>
                    </div>
                    <span className="muted">
                      {rich("invoices.dateAndTransaction", {
                        date: formatDate(invoice.createTime, lang),
                        transaction: <code>{invoice.paddleTransactionId}</code>,
                      })}
                    </span>
                  </div>
                  <div className="list-actions">
                    <span className="amount">
                      {formatUsd(invoice.amountUsdMicros, lang)}
                    </span>
                    <Button
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      aria-label={t("invoices.openLabel", {
                        date: formatDate(invoice.createTime, lang),
                        amount: formatUsd(invoice.amountUsdMicros, lang),
                        transaction: invoice.paddleTransactionId,
                      })}
                      pendingAnnouncement={t("common.loading")}
                      onClick={() => open(invoice)}
                    >
                      {t("invoices.open")}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          ) : null}
          {invoices.hasNextPage ? (
            <div className="list-footer">
              <Button
                variant={ButtonVariant.Secondary}
                disabled={isReadOnBlocked(invoices)}
                onClick={() =>
                  void invoices.fetchNextPage({ cancelRefetch: false })
                }
              >
                {t("invoices.showOlder")}
              </Button>
            </div>
          ) : null}
        </>
      )}
    </section>
  );
}
