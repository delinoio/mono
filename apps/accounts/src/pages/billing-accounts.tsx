// SPDX-License-Identifier: Apache-2.0
import { useMutation } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  BillingAccountRole,
  BillingAccountService,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button } from "delino-ui/button";
import { TextField } from "delino-ui/text-field";
import { useState } from "react";
import { billingAccountLabel, sharedNameAccountIds } from "../account-names.ts";
import { refreshBillingAccounts } from "../api.ts";
import { Page } from "../components/shell.tsx";
import {
  Empty,
  ErrorNotice,
  FormDialog,
  formInvalid,
  formSubmitted,
  Loading,
  MorePages,
  PageHeader,
  RefetchNotice,
} from "../components/ui.tsx";
import { checkAccountName } from "../forms.ts";
import { formatDate, labels } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, formatUsd } from "../money.ts";
import { useAllPages } from "../paging.ts";
import { Link, RouteId, routePath, useRouter } from "../router.tsx";

/**
 * A successful create response that carries no usable account ID to open.
 * Throwing it shows the unconfirmed notice as a dialog alert, separate from
 * the name field validation.
 */
class BillingAccountCreationUnconfirmed extends Error {}

/** The query parameter that holds the billing account search query. */
const SEARCH_PARAM = "q";

/**
 * The form of a name that two canonically equivalent spellings share.
 * Lowercasing writes a word-final sigma as `ς`, so fold both sigma forms
 * together to keep a typed prefix matching names that use the other form.
 * Include Unicode NEXT LINE (U+0085) when trimming edge white space.
 */
function searchKey(text: string): string {
  return text
    .normalize("NFC")
    .toLowerCase()
    .normalize("NFC")
    .replace(/ς/gu, "σ")
    .replace(/^[\s\u0085]+|[\s\u0085]+$/gu, "")
    .replace(/\s+/gu, " ");
}

/** Route `billing`: the caller's billing accounts and account creation. */
export function BillingAccountsPage() {
  const accounts = useAllPages(
    BillingAccountService.method.listBillingAccounts,
    {},
    (page) => ({
      items: page.billingAccounts,
      nextPageToken: page.nextPageToken,
    }),
    (account) => account.billingAccountId,
  );
  const [creating, setCreating] = useState(false);
  const { search, navigate } = useRouter();
  // The query lives in the address, so browser Back and Forward restore the
  // query and its filtered list with their history entry.
  const query = new URLSearchParams(search).get(SEARCH_PARAM) ?? "";
  const setQuery = (value: string) => {
    const url = new URL(window.location.href);
    if (value === "") url.searchParams.delete(SEARCH_PARAM);
    else url.searchParams.set(SEARCH_PARAM, value);
    // A change replaces the current entry and adds none.
    navigate(url.pathname + url.search + url.hash, {
      replace: true,
      preserveScroll: true,
    });
  };
  const { lang, t } = useI18n();
  // Judged over every loaded account, so a search does not change a row.
  const sharedNameIds = sharedNameAccountIds(accounts.items);
  const normalizedQuery = searchKey(query);
  const filtered =
    normalizedQuery === ""
      ? accounts.items
      : accounts.items.filter((account) =>
          searchKey(billingAccountLabel(account)).includes(normalizedQuery),
        );

  return (
    <Page showSidebar>
      <PageHeader
        title={t("billingAccounts.title")}
        description={t("billingAccounts.description")}
        action={
          <Button onClick={() => setCreating(true)}>
            {t("billingAccounts.create")}
          </Button>
        }
      />
      <RefetchNotice error={accounts.refreshError} onRetry={accounts.refetch} />
      {accounts.isPending ? (
        <Loading label={t("billingAccounts.loading")} />
      ) : accounts.error ? (
        <ErrorNotice error={accounts.error} onRetry={accounts.refetch} />
      ) : accounts.items.length === 0 && accounts.isExhausted ? (
        <Empty title={t("billingAccounts.empty.title")}>
          {t("billingAccounts.empty.description")}
        </Empty>
      ) : (
        <>
          {accounts.items.length > 1 || query !== "" ? (
            <div className="search-bar">
              <TextField
                label={t("billingAccounts.search")}
                placeholder={t("billingAccounts.searchPlaceholder")}
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                type="search"
                autoComplete="off"
              />
            </div>
          ) : null}
          {accounts.items.length === 0 ? null : (
            <>
              <div role="status" aria-live="polite">
                {filtered.length === 0 && accounts.isExhausted ? (
                  <Empty title={t("billingAccounts.noMatches")} />
                ) : null}
              </div>
              {filtered.length === 0 ? null : (
                <ul
                  className="list"
                  role="list"
                  aria-label={t("billingAccounts.title")}
                >
                  {filtered.map((account) => (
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
              )}
            </>
          )}
          <MorePages pages={accounts} />
          <p className="pricing-callout muted">
            {t("billingAccounts.pricingInfo", {
              price: formatUsd(DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, lang),
            })}
          </p>
        </>
      )}
      <CreateBillingAccountDialog open={creating} onOpenChange={setCreating} />
    </Page>
  );
}

export function CreateBillingAccountDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { navigate } = useRouter();
  const i18n = useI18n();
  const { t } = i18n;
  const queryClient = useQueryClient();
  const create = useMutation(BillingAccountService.method.createBillingAccount);
  const [name, setName] = useState("");
  const [nameRejected, setNameRejected] = useState(false);
  const reset = (next: boolean) => {
    if (!next) {
      setName("");
      setNameRejected(false);
    }
    onOpenChange(next);
  };
  let error: string | undefined;
  if (nameRejected) {
    // Checks the current name, so a corrected name clears the message.
    const checked = checkAccountName(name, i18n);
    if (!checked.ok) error = checked.error;
  }
  return (
    <FormDialog
      open={open}
      onOpenChange={reset}
      title={t("createAccount.title")}
      description={t("createAccount.description", {
        price: formatUsd(DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS, i18n.lang),
      })}
      submitLabel={t("createAccount.submit")}
      errorText={(error) =>
        error instanceof BillingAccountCreationUnconfirmed
          ? t("createAccount.unconfirmed")
          : undefined
      }
      onSubmit={async () => {
        const checked = checkAccountName(name);
        if (!checked.ok) {
          setNameRejected(true);
          return formInvalid();
        }
        setNameRejected(false);
        const res = await create.mutateAsync({ name: checked.value });
        // Refresh the cached lists in the background. The dialog must not wait
        // for a read of the list: a stalled refetch would keep it open with a
        // disabled button although the account exists. The refetch reports its
        // failure through the query state, so the catch only keeps an
        // unexpected rejection from becoming an unhandled one.
        void refreshBillingAccounts(queryClient, BillingAccountService).catch(
          () => undefined,
        );
        // A success response without a usable account ID cannot be opened.
        // Keep the dialog, point the user to the refreshed list and send no
        // second create request automatically.
        const createdId = res.billingAccount?.billingAccountId.trim();
        if (!createdId) {
          throw new BillingAccountCreationUnconfirmed(
            "create billing account response has no usable account ID",
          );
        }
        // Close and navigate only when this opening is still current.
        return formSubmitted(() => {
          reset(false);
          navigate(
            routePath({
              id: RouteId.BillingAccount,
              billingAccountId: res.billingAccount!.billingAccountId,
            }),
          );
        });
      }}
    >
      {(pending) => (
        <TextField
          label={t("createAccount.name")}
          value={name}
          onChange={(event) => setName(event.target.value)}
          readOnly={pending}
          error={error}
          autoFocus
          autoComplete="off"
          placeholder={t("createAccount.namePlaceholder")}
        />
      )}
    </FormDialog>
  );
}
