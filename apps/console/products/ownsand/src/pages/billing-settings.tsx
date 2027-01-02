// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type QueryClient,
  skipToken,
  useQuery as useReactQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { RadioGroup, RadioGroupItem } from "delino-ui/radio-group";
import { toast } from "delino-ui/toast";
import {
  BillingAccountRole,
  BillingMeter,
  type BillingMeterUsage,
  BillingPhase,
  type GetBillingStatusResponse,
  GetBillingStatusResponseSchema,
  type ListLinkableBillingAccountsResponse,
  BillingService,
} from "@delino/ownsand-protos/v1/billing_pb";
import { SandboxService } from "@delino/ownsand-protos/v1/sandbox_pb";
import { useEffect, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  ErrorNotice,
  FormDialog,
  isTerminalError,
  Loading,
  RefreshFailedNotice,
  showsFullError,
  TableRegion,
} from "../components/ui.tsx";
import {
  ACCOUNTS_HOST,
  BILLING_SECTION_TITLE_ID,
} from "../components/billing.tsx";
import { ACCOUNTS_URL } from "../config.ts";
import {
  formatByteCount,
  formatCount,
  formatGibMonths,
  formatCredits,
  labels,
} from "../format.ts";
import { useI18n, useLatestTranslate } from "../i18n.ts";
import { distinctLabels } from "../revocation.ts";
import { useRouter } from "../router.tsx";
import { can, Permission } from "../roles.ts";
import { enumText, type Text } from "../text.ts";
import { useUtcMonthRollover, utcMonthStartMs } from "../usage-rollover.ts";

/** The usage quantity of a meter in its display unit. */
function meterQuantity(usage: BillingMeterUsage, text: Text): string {
  switch (usage.meter) {
    case BillingMeter.RELAY_EGRESS:
      return formatByteCount(usage.quantity, text.lang);
    case BillingMeter.R2_STORAGE:
      return formatGibMonths(usage.quantity, text);
    case BillingMeter.CLASS_A_RPC:
    case BillingMeter.CLASS_B_RPC:
      // The plural form follows the count; the shown digits stay exact for
      // an int64 count above 2^53.
      return text.plural("billing.calls", Number(usage.quantity), {
        count: formatCount(usage.quantity, text.lang),
      });
    default:
      return formatCount(usage.quantity, text.lang);
  }
}

/**
 * The UTC calendar month of a timestamp, in the language of the console, or
 * undefined when the timestamp is absent or outside the range of a date.
 */
function utcMonthName(
  ts: Timestamp | undefined,
  text: Text,
): string | undefined {
  if (ts === undefined) return undefined;
  const date = timestampDate(ts);
  if (Number.isNaN(date.getTime())) return undefined;
  return date.toLocaleDateString(text.lang, {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  });
}

/**
 * The start of the UTC calendar month of a timestamp, or undefined when the
 * timestamp is absent or outside the range of a date.
 */
function utcMonthStartOf(ts: Timestamp | undefined): number | undefined {
  if (ts === undefined) return undefined;
  const date = timestampDate(ts);
  if (Number.isNaN(date.getTime())) return undefined;
  return utcMonthStartMs(date.getTime());
}

/** The label of the cost of the UTC calendar month of a timestamp. */
function monthCostLabel(ts: Timestamp | undefined, text: Text): string {
  const month = utcMonthName(ts, text);
  if (month === undefined) return text.t("billing.costThisMonth");
  return text.t("billing.costInMonth", { month });
}

/**
 * The accessible name of the usage table. It names the same UTC month as the
 * cost label, because both come from the month of the shown response; a
 * response without a usable month gets a name that claims no month.
 */
function usageTableName(ts: Timestamp | undefined, text: Text): string {
  const month = utcMonthName(ts, text);
  if (month === undefined) return text.t("billing.usageTable");
  return text.t("billing.usageTableInMonth", { month });
}

function AccountsLink() {
  return (
    // The link sits in running text, where color alone does not mark it as a
    // link. The class underlines it without a new global `a` rule.
    <a
      className="inline-link"
      href={ACCOUNTS_URL}
      target="_blank"
      rel="noreferrer"
    >
      {ACCOUNTS_HOST}
    </a>
  );
}

/**
 * Whether the status tells the billing association. A response without
 * `billing` (for example an empty success envelope) says nothing about the
 * link, so it is as unusable as a terminal error: the page must not claim that
 * no billing account is linked or offer to link one.
 */
function hasUsableBillingStatus(
  status:
    { data: GetBillingStatusResponse | undefined; error: unknown } | undefined,
): boolean {
  return status?.data?.billing !== undefined && !isTerminalError(status.error);
}

/**
 * Writes the billing status that a confirmed link or unlink response returned
 * into the cached status before the background read starts. A response without
 * a billing association confirms neither state, so the cached status is
 * dropped until a readback succeeds. Without this, a failed status refresh
 * keeps the state from before the change and shows the contradictory action
 * and badge.
 */
function applyConfirmedBillingStatus(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  status: GetBillingStatusResponse | undefined,
) {
  const queryKey = createConnectQueryKey({
    schema: BillingService.method.getBillingStatus,
    input: { organizationId },
    transport,
    cardinality: "finite",
  });
  if (status !== undefined) {
    queryClient.setQueryData<GetBillingStatusResponse>(queryKey, status);
    return;
  }
  // `setQueryData` ignores undefined data, so clear the existing query state
  // directly. The following invalidation still refetches the active query.
  queryClient
    .getQueryCache()
    .find<GetBillingStatusResponse>({ queryKey, exact: true })
    ?.setState({ data: undefined });
}

/**
 * The billing section of the `settings` route, for the owner and admins:
 * the linked billing account, its balance and this UTC month's usage and
 * cost of each meter. Without a link it shows the link flow (owner) or a
 * notice (admin) and does not call `GetBillingUsage`.
 */
export function BillingSection() {
  const { organizationId, role, mockBilling } = useOrg();
  const { mount } = useRouter();
  // The Console prefixes UUID-shaped slugs with ~ only in URLs.
  const slug = mount?.organizationPath.replace(/^\/orgs\/~?/, "");
  const i18n = useI18n();
  const { t, rich } = i18n;
  // The unlink error toast follows an await, so it uses the language active then.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const statusOptions = createQueryOptions(
    BillingService.method.getBillingStatus,
    { organizationId },
    { transport },
  );
  const status = useReactQuery(statusOptions);
  const linked = status.data?.billing?.linked;
  const billingAccountId = status.data?.billingAccountId;
  const usageOptions = createQueryOptions(
    BillingService.method.getBillingUsage,
    linked === true ? { organizationId } : skipToken,
    { transport },
  );
  const { queryKey, queryFn, structuralSharing } = usageOptions;
  // Scope the cache by the reported account while keeping the RPC input and
  // the Connect service and method invalidation keys intact.
  const usageKey = [...queryKey, billingAccountId] as const;
  const usage = useReactQuery({
    queryKey: usageKey,
    queryFn:
      queryFn === skipToken
        ? skipToken
        : (context) => queryFn({ ...context, queryKey }),
    structuralSharing,
  });
  // An observed unlink ends the billing association. Drop its cached usage, so
  // a later link requests usage again and does not show the previous account
  // while that data is fresh. Status omits the account ID for admins, so the
  // cache key alone cannot separate the two associations.
  useEffect(() => {
    if (linked !== false) return;
    queryClient.removeQueries({
      queryKey: createConnectQueryKey({
        schema: BillingService.method.getBillingUsage,
        input: { organizationId },
        cardinality: "finite",
      }),
    });
  }, [queryClient, organizationId, linked]);
  const previousAccount = useRef({ organizationId, billingAccountId });
  const { isStale, isFetching, refetch } = usage;
  const rolloverRefetchPending = useRef(false);
  useEffect(() => {
    const previous = previousAccount.current;
    previousAccount.current = { organizationId, billingAccountId };
    // A switch normally starts a request with the new key. If the target
    // account is still fresh in the cache, request its current usage too.
    if (
      linked === true &&
      billingAccountId &&
      previous.organizationId === organizationId &&
      previous.billingAccountId !== billingAccountId &&
      !isStale &&
      !isFetching
    ) {
      void refetch();
    }
  }, [organizationId, linked, billingAccountId, isStale, isFetching, refetch]);
  // The usage query has no other time trigger, so a view that stays open
  // across the UTC month boundary would keep the previous month. The refresh
  // is unconditional because a response without a usable month cannot compare
  // its month with the current one. A failed read keeps the previous
  // response, which still names its own month.
  const handledMonth = useRef<number | null>(null);
  useUtcMonthRollover(linked === true, () => {
    // The boundary refresh covers this month, so the reopen check does not
    // request the same month a second time.
    handledMonth.current = utcMonthStartMs(Date.now());
    if (isFetching) {
      // A refetch during the first request joins it, so wait for its response
      // before requesting the month that started at this boundary.
      rolloverRefetchPending.current = true;
      return;
    }
    void refetch();
  });
  useEffect(() => {
    if (!rolloverRefetchPending.current) return;
    if (linked !== true) {
      rolloverRefetchPending.current = false;
      return;
    }
    if (isFetching) return;
    rolloverRefetchPending.current = false;
    void refetch();
  }, [linked, isFetching, refetch]);
  // The settings page unmounts this section when another tab is shown, which
  // also ends the rollover timer. The usage cache is keyed by account, not by
  // month, and stays fresh for a while, so a section reopened in a later UTC
  // month than its cached response would keep the previous month. Request the
  // current month once when the shown response names an earlier month.
  useEffect(() => {
    if (linked !== true) {
      handledMonth.current = null;
      return;
    }
    const currentMonth = utcMonthStartMs(Date.now());
    if (handledMonth.current === currentMonth) return;
    const data = usage.data;
    // Without a response, the query shows its own pending or error state and
    // a retry is the user's action.
    if (data === undefined) return;
    const shownMonth = utcMonthStartOf(data.monthStart);
    if (shownMonth === undefined || shownMonth >= currentMonth) {
      handledMonth.current = currentMonth;
      return;
    }
    // A read that is still in flight can have started before the boundary and
    // answer for the previous month, so wait for it to settle and decide
    // again: a refetch during the first request joins it.
    if (isFetching) return;
    handledMonth.current = currentMonth;
    void refetch();
  }, [linked, usage.data, isFetching, refetch]);
  const usageAccountMismatch =
    Boolean(billingAccountId) &&
    usage.data !== undefined &&
    usage.data.billingAccountId !== billingAccountId;
  const retryMismatchedUsage = async () => {
    const current = await status.refetch({ cancelRefetch: false });
    // A new account key already triggers a usage read. Only refresh the
    // original query if status confirms its link and it is still active.
    if (
      current.isSuccess &&
      current.data.billing?.linked &&
      current.data.billingAccountId === billingAccountId
    ) {
      await queryClient.refetchQueries(
        { queryKey: usageKey, exact: true, type: "active" },
        { cancelRefetch: false },
      );
    }
  };
  const unlink = useMutation(BillingService.method.unlinkBillingAccount, {
    onSuccess: (response) => {
      applyConfirmedBillingStatus(
        queryClient,
        transport,
        organizationId,
        response.billing === undefined
          ? undefined
          : create(GetBillingStatusResponseSchema, {
              billing: response.billing,
              billingAccountId: undefined,
            }),
      );
      return invalidateServices(queryClient, BillingService);
    },
    onError: (error) => {
      if (error.code === Code.FailedPrecondition) {
        return invalidateServices(queryClient, BillingService);
      }
    },
  });
  const [linking, setLinking] = useState(false);
  const [unlinkTarget, setUnlinkTarget] = useState<{
    id: string;
    /** The account name, when the loaded usage names the linked account. */
    name: string | undefined;
  }>();
  const owner = can(role, Permission.ManageBillingLink);
  const localControls = owner && mockBilling;
  const statusUsable = hasUsableBillingStatus(status);
  const linkOpen = localControls && statusUsable && linking && linked !== true;
  const unlinkOpen =
    localControls &&
    statusUsable &&
    linked === true &&
    unlinkTarget !== undefined;
  // The cache can report a changed association or a terminal error before
  // either dialog has rerendered.
  const readCachedStatus = () =>
    queryClient.getQueryState<GetBillingStatusResponse>(statusOptions.queryKey);
  const canSubmitLink = () => {
    const current = readCachedStatus();
    return (
      hasUsableBillingStatus(current) && current?.data?.billing?.linked !== true
    );
  };

  if (linking && !linkOpen) setLinking(false);
  if (unlinkTarget !== undefined && !unlinkOpen) setUnlinkTarget(undefined);

  let body;
  if (status.isPending) {
    body = <Loading label={t("billing.loadingStatus")} />;
  } else if (!statusUsable) {
    body = (
      <ErrorNotice error={status.error} onRetry={() => void status.refetch()} />
    );
  } else if (!linked) {
    body = owner ? (
      <div className="form">
        <p className="callout">{t("billing.unlinkedOwner")}</p>
        <div className="actions">
          {!mockBilling ? (
            <a
              className="inline-link"
              href={`${ACCOUNTS_URL}/billing`}
              target="_blank"
              rel="noreferrer"
            >
              {t("billingBanner.linkAccount")}
            </a>
          ) : (
            <Button onClick={() => setLinking(true)}>
              {t("billingBanner.linkAccount")}
            </Button>
          )}
        </div>
      </div>
    ) : (
      <p className="callout">{t("billing.unlinkedAdmin")}</p>
    );
  } else {
    // Linked: the usage portion depends on `GetBillingUsage`, but the owner's
    // unlink action must not, so a loading or failed usage request keeps it.
    let usageBody;
    if (
      usage.isPending ||
      (usageAccountMismatch && (status.isFetching || usage.isFetching))
    ) {
      usageBody = <Loading label={t("billing.loadingUsage")} />;
    } else if (
      usageAccountMismatch ||
      usage.data === undefined ||
      showsFullError(usage)
    ) {
      usageBody = (
        <ErrorNotice
          error={usage.error}
          onRetry={() =>
            void (usageAccountMismatch
              ? retryMismatchedUsage()
              : usage.refetch())
          }
        />
      );
    } else {
      const data = usage.data;
      const total = data.meterUsages.reduce(
        (sum, u) => sum + u.amountUsdMicros,
        0n,
      );
      usageBody = (
        <>
          <dl className="billing-summary-strip">
            <Detail term={t("billing.account")}>
              {data.billingAccountName}
            </Detail>
            <Detail term={t("billing.balance")}>
              {data.balanceUsdMicros < 0n
                ? t("billing.balanceDebt", {
                    amount: formatCredits(data.balanceUsdMicros, i18n),
                  })
                : formatCredits(data.balanceUsdMicros, i18n)}
            </Detail>
            <Detail term={monthCostLabel(data.monthStart, i18n)}>
              {formatCredits(total, i18n)}
            </Detail>
          </dl>
          <TableRegion label={usageTableName(data.monthStart, i18n)}>
            <table
              className="table"
              aria-label={usageTableName(data.monthStart, i18n)}
            >
              <thead>
                <tr>
                  <th scope="col">{t("billing.meter")}</th>
                  <th scope="col" className="numeric">
                    {t("billing.usage")}
                  </th>
                  <th scope="col" className="numeric">
                    {t("billing.cost")}
                  </th>
                </tr>
              </thead>
              <tbody>
                {data.meterUsages.map((u) => (
                  <tr key={u.meter}>
                    <td>{enumText(i18n, labels.billingMeter, u.meter)}</td>
                    <td className="numeric">{meterQuantity(u, i18n)}</td>
                    <td className="numeric">
                      {formatCredits(u.amountUsdMicros, i18n)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableRegion>
          <p className="muted">{t("billing.usageNote")}</p>
        </>
      );
    }
    body = (
      <div className="form">
        {usageBody}
        {localControls ? (
          <div className="actions">
            <Button
              variant={ButtonVariant.Secondary}
              disabled={!billingAccountId || unlink.isPending}
              onClick={() => {
                if (!billingAccountId) return;
                // A transient usage refresh failure keeps the loaded usage on
                // the page, so the confirmation names the same account. A
                // terminal failure hides the usage and leaves the name out.
                const name =
                  usage.data?.billingAccountId === billingAccountId &&
                  !showsFullError(usage)
                    ? usage.data.billingAccountName
                    : undefined;
                setUnlinkTarget({ id: billingAccountId, name });
              }}
            >
              {t("billing.unlink")}
            </Button>
          </div>
        ) : null}
      </div>
    );
  }

  // After a terminal status error, React Query keeps the earlier response in
  // `status.data`. The body already treats it as unusable, so the badge must not
  // keep asserting the health of an account that the console can no longer read.
  const billingPhase = statusUsable ? status.data?.billing?.phase : undefined;
  return (
    <section className="section" aria-labelledby={BILLING_SECTION_TITLE_ID}>
      <div className="section-header">
        <div className="list-title-row">
          {/* tabindex="-1" lets a billing link focus it; it is not a Tab
              stop. */}
          <h2 id={BILLING_SECTION_TITLE_ID} tabIndex={-1}>
            {t("billing.title")}
          </h2>
          {linked && billingPhase === BillingPhase.ALLOWED ? (
            <Badge variant={BadgeVariant.Success}>
              {t("labels.apiKeyState.active")}
            </Badge>
          ) : billingPhase === BillingPhase.BLOCKED ||
            billingPhase === BillingPhase.SUSPENDED ? (
            <Badge variant={BadgeVariant.DangerSubtle}>
              {billingPhase === BillingPhase.SUSPENDED
                ? t("billingBanner.suspendedTitle")
                : t("billingBanner.blockedTitle")}
            </Badge>
          ) : null}
        </div>
        <a
          href={mockBilling ? ACCOUNTS_URL : `${ACCOUNTS_URL}/billing`}
          target="_blank"
          rel="noreferrer"
        >
          {t("billingBanner.manageBilling", { site: ACCOUNTS_HOST })} →
        </a>
      </div>
      <p className="muted">
        {rich("billing.description", { site: <AccountsLink /> })}
      </p>
      {slug && owner ? (
        <p>
          {t("billing.organizationSlug")} <code>{slug}</code>
        </p>
      ) : null}
      {status.error && statusUsable ? (
        <RefreshFailedNotice query={status} />
      ) : null}
      {statusUsable &&
      linked &&
      usage.error &&
      !usageAccountMismatch &&
      !showsFullError(usage) ? (
        <RefreshFailedNotice query={usage} />
      ) : null}
      {body}
      {localControls ? (
        <>
          <LinkBillingDialog
            open={linkOpen}
            canSubmit={canSubmitLink}
            onOpenChange={setLinking}
          />
          <ConfirmDialog
            open={unlinkOpen}
            onOpenChange={(open) => {
              if (!open) setUnlinkTarget(undefined);
            }}
            title={
              unlinkTarget?.name === undefined
                ? t("billing.unlinkDialog.titleUnnamed")
                : t("billing.unlinkDialog.title", { name: unlinkTarget.name })
            }
            description={t("billing.unlinkDialog.description")}
            confirmLabel={t("billing.unlink")}
            onConfirm={async (opening) => {
              const current = readCachedStatus();
              if (
                !unlinkOpen ||
                !hasUsableBillingStatus(current) ||
                current?.data?.billing?.linked !== true
              ) {
                return false;
              }
              try {
                await unlink.mutateAsync({
                  organizationId,
                  expectedBillingAccountId: unlinkTarget.id,
                });
              } catch (error) {
                if (ConnectError.from(error).code !== Code.FailedPrecondition) {
                  throw error;
                }
                if (opening.isCurrent()) {
                  toast.error(latestT("billing.unlinkDialog.accountChanged"));
                }
              }
            }}
          />
        </>
      ) : null}
    </section>
  );
}

/**
 * Lists the first page of billing accounts in which the user is owner or
 * admin and links the chosen account.
 */
function LinkBillingDialog({
  open,
  canSubmit,
  onOpenChange,
}: {
  open: boolean;
  canSubmit: () => boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { organizationId, name } = useOrg();
  const i18n = useI18n();
  const { t, rich } = i18n;
  // The success toast follows an await, so it uses the language active then.
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const accountsInput = { organizationId, pageSize: 200 };
  const accounts = useQuery(
    BillingService.method.listLinkableBillingAccounts,
    open ? accountsInput : skipToken,
  );
  const link = useMutation(BillingService.method.linkBillingAccount, {
    onSuccess: (response, { billingAccountId }) => {
      applyConfirmedBillingStatus(
        queryClient,
        transport,
        organizationId,
        response.billing === undefined
          ? undefined
          : create(GetBillingStatusResponseSchema, {
              billing: response.billing,
              billingAccountId: response.billing.linked
                ? billingAccountId
                : undefined,
            }),
      );
      void queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: SandboxService.method.getSandbox,
          cardinality: "finite",
          input: { organizationId },
        }),
      });
      void queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({
          schema: SandboxService.method.listSandboxes,
          cardinality: "infinite",
          input: { organizationId },
        }),
      });
      return invalidateServices(queryClient, BillingService);
    },
  });
  const [selected, setSelected] = useState<string | null>(null);
  // A flag, not the translated text, so a visible error follows the language.
  const [selectionMissing, setSelectionMissing] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const didFocusFirst = useRef(false);
  const focusedRadio = useRef<HTMLElement | null>(null);
  const focusedDialogFallback = useRef<HTMLElement | null>(null);
  const fullError = showsFullError(accounts);
  const list =
    accounts.isPending || fullError
      ? undefined
      : accounts.data?.billingAccounts;
  const selectedId = list?.find(
    (account) => account.billingAccountId === selected,
  )?.billingAccountId;
  // Clear the choice on dismissal or when the current list omits it.
  if (
    selected !== null &&
    (!open || (list !== undefined && selectedId === undefined))
  ) {
    setSelected(null);
  }
  if (!open && selectionMissing) setSelectionMissing(false);
  // A refresh can reach the cache before the dialog renders its list, so the
  // submit handler reads the latest result instead of the rendered one.
  const latestAccounts = () =>
    queryClient.getQueryState<ListLinkableBillingAccountsResponse>(
      createQueryOptions(
        BillingService.method.listLinkableBillingAccounts,
        accountsInput,
        { transport },
      ).queryKey,
    );

  useEffect(() => {
    if (!open) {
      didFocusFirst.current = false;
      focusedRadio.current = null;
      focusedDialogFallback.current = null;
      return;
    }
    const form = formRef.current;
    if (form === null) return;
    const { activeElement, body } = form.ownerDocument;
    const previous = focusedRadio.current;
    const radioRemoved = previous !== null && !previous.isConnected;
    if (!list?.length) {
      if (!didFocusFirst.current) return;
      const disabledSubmit = form.querySelector(
        'button[type="submit"]:disabled',
      );
      // Disabling the focused submit button can leave focus on the body.
      if (
        activeElement === body ||
        (disabledSubmit !== null && activeElement === disabledSubmit)
      ) {
        const fallback = form.querySelector<HTMLButtonElement>(
          "button:not(:disabled)",
        );
        if (fallback) {
          focusedDialogFallback.current = fallback;
          fallback.focus();
        }
      } else if (
        radioRemoved &&
        activeElement instanceof HTMLElement &&
        form.contains(activeElement)
      ) {
        focusedDialogFallback.current = activeElement;
      }
      return;
    }

    // The first response can arrive after the dialog has set its initial focus.
    if (!didFocusFirst.current) {
      const first = form.querySelector<HTMLElement>('[role="radio"]');
      if (first) {
        didFocusFirst.current = true;
        first.focus();
      }
      return;
    }

    const previousFallback = focusedDialogFallback.current;
    focusedDialogFallback.current = null;
    if (!radioRemoved && previousFallback === null) return;
    if (radioRemoved) focusedRadio.current = null;
    if (activeElement === body || activeElement === previousFallback) {
      const fallback =
        form.querySelector<HTMLElement>(
          '[role="radio"][aria-checked="true"]',
        ) ?? form.querySelector<HTMLElement>('[role="radio"]');
      fallback?.focus();
    }
  }, [open, list]);

  let content;
  if (accounts.isPending) {
    content = <Loading label={t("billing.linkDialog.loading")} />;
  } else if (accounts.data === undefined || fullError) {
    content = (
      <ErrorNotice
        error={accounts.error}
        onRetry={() => void accounts.refetch()}
      />
    );
  } else if (list === undefined || list.length === 0) {
    content = (
      <p className="callout">
        {rich("billing.linkDialog.none", { site: <AccountsLink /> })}
      </p>
    );
  } else {
    // Compare the text that the browser shows: it collapses runs of ASCII
    // whitespace, so names such as "Build Corp" and "Build  Corp" look the
    // same. Accounts accepts both names.
    const shownLabel = (name: string, role: BillingAccountRole) =>
      t("billing.linkDialog.accountOption", {
        name,
        role: enumText(i18n, labels.billingAccountRole, role),
      })
        .replace(/[ \t\n\r\f]+/g, " ")
        .trim();
    const accountLabels = distinctLabels(
      list.map(({ billingAccountId, name, role }) => ({
        id: billingAccountId,
        label: shownLabel(name, role),
      })),
    );
    const options = list.map(({ billingAccountId }) => ({
      billingAccountId,
      label: accountLabels.get(billingAccountId)!,
    }));
    content = (
      <div
        onFocus={(event) => {
          focusedRadio.current =
            event.target.closest<HTMLElement>('[role="radio"]');
        }}
        onBlur={(event) => {
          if (event.relatedTarget !== null) {
            focusedRadio.current = null;
            return;
          }
          const radio = focusedRadio.current;
          if (radio === null) return;
          // A blur without a new target can occur while React removes the option.
          queueMicrotask(() => {
            if (
              focusedRadio.current === radio &&
              radio.isConnected &&
              radio.ownerDocument.activeElement !== radio
            ) {
              focusedRadio.current = null;
            }
          });
        }}
      >
        <RadioGroup
          label={t("billing.account")}
          value={selectedId ?? null}
          onValueChange={(v: unknown) => {
            if (typeof v === "string") {
              setSelected(v);
              setSelectionMissing(false);
            }
          }}
          error={
            selectionMissing ? t("billing.linkDialog.chooseAccount") : undefined
          }
        >
          {options.map(({ billingAccountId, label }, index) => (
            <RadioGroupItem
              key={billingAccountId}
              value={billingAccountId}
              data-autofocus={index === 0 ? "" : undefined}
            >
              {label}
            </RadioGroupItem>
          ))}
        </RadioGroup>
      </div>
    );
  }

  return (
    <FormDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t("billingBanner.linkAccount")}
      description={t("billing.linkDialog.description", { name })}
      submitLabel={t("billing.linkDialog.submit")}
      formRef={formRef}
      submitDisabled={!open || list === undefined || list.length === 0}
      onSubmit={async (opening) => {
        if (!open || !canSubmit()) return;
        const latest = latestAccounts();
        // The next render replaces the options with the full error notice.
        if (isTerminalError(latest?.error)) return;
        if (
          selectedId === undefined ||
          !latest?.data?.billingAccounts.some(
            (account) => account.billingAccountId === selectedId,
          )
        ) {
          setSelectionMissing(true);
          return;
        }
        const res = await link.mutateAsync({
          organizationId,
          billingAccountId: selectedId,
        });
        // The success is real for a dismissed opening too, so its toast
        // stays; only the close of a later opening is guarded.
        if (opening.isCurrent()) onOpenChange(false);
        toast.success(
          latestT("billing.linkDialog.linked", {
            name: res.billingAccountName,
          }),
        );
      }}
    >
      {accounts.error && !fullError ? (
        <RefreshFailedNotice query={accounts} />
      ) : null}
      {list && accounts.data?.nextPageToken ? (
        <p className="callout" role="status">
          {t("billing.linkDialog.firstPage", { count: list.length })}
        </p>
      ) : null}
      {content}
    </FormDialog>
  );
}
