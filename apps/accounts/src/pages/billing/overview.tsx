// SPDX-License-Identifier: Apache-2.0
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonVariant } from "delino-ui/button";
import { toast } from "delino-ui/toast";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  cancelPendingFirstRead,
  invalidateServices,
  LIST_PAGE_SIZE,
} from "../../api.ts";
import { useActionFailure } from "../../components/action-failure.tsx";
import { useBillingAccount } from "../../components/shell.tsx";
import { useAllPages } from "../../paging.ts";
import {
  ConfirmDialog,
  Empty,
  ErrorNotice,
  MorePages,
  RefetchNotice,
  Loading,
} from "../../components/ui.tsx";
import { formatDate, labels, serviceName } from "../../format.ts";
import {
  CreditService,
  type CreditGrant,
  type Subscription,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingStatus,
  BillingUsageService,
  type LinkedOrganization,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS,
  formatCredits,
  formatUsd,
  usd,
} from "../../money.ts";
import {
  type CheckoutNavigation,
  forgetOpenedCheckout,
  hasOpenedCheckout,
  rememberOpenedCheckout,
  useCheckout,
} from "../../checkout.tsx";
import { can, Permission } from "../../roles.ts";
import { BillingSection, Link, RouteId, routePath } from "../../router.tsx";
import { suiteAppUrls } from "../../config.ts";
import { TopUpActions } from "./top-up.tsx";

/**
 * How often the overview reads the stored status of a `PENDING` subscription.
 * A verified subscription creation or checkout payment can activate it.
 */
const PENDING_SUBSCRIPTION_POLL_MS = 2000;

/**
 * The React Query `refetchInterval` of the subscription read: poll only while
 * the cached subscription is `PENDING`. React Query pauses the interval while
 * the tab is in the background (`refetchIntervalInBackground` is off), stops
 * it when the status changes and drops it when the component unmounts.
 */
function pendingSubscriptionInterval(query: {
  state: { data?: { subscription?: Subscription } };
}): number | false {
  return query.state.data?.subscription?.status === SubscriptionStatus.PENDING
    ? PENDING_SUBSCRIPTION_POLL_MS
    : false;
}

/**
 * How often the overview reads the balance after a subscription becomes
 * `ACTIVE`, and for how long. The server can set `ACTIVE` before the payment
 * webhook posts the credit, and a payment can add no credit at all, so no
 * response tells that the credit is complete. The wait therefore has a fixed
 * end.
 */
const ACTIVATION_CREDIT_POLL_MS = 2000;
const ACTIVATION_CREDIT_WAIT_MS = 2 * 60 * 1000;

/**
 * How often the overview reads the balance of the paying account after a
 * manual top-up was accepted. `CreateTopUp` returns an empty response and the
 * verified payment webhook posts the credit later, so the read at acceptance
 * can still return the old balance. No response identifies the credit of one
 * charge, so the interval has no fixed end: it lasts while the view stays
 * mounted for that account.
 */
export const TOP_UP_CREDIT_POLL_MS = 10_000;

const SUBSCRIPTION_CREDIT_CAP_USD_MICROS = usd(10n);
/** Browsers fire a longer `setTimeout` delay immediately. */
const MAX_TIMEOUT_MS = 2_147_483_647;
/**
 * Limits the wait for a credit grant expiry so a forward clock jump still
 * refreshes the balance promptly while Overview stays visible.
 */
const GRANT_EXPIRY_RECHECK_MS = 60_000;
/** Delay before the first recovery read after a grant expiry. */
const GRANT_EXPIRY_RECOVERY_MS = 1_000;
/** Maximum automatic recovery reads until a deadline refresh replaces the data. */
const GRANT_EXPIRY_MAX_RECOVERIES = 5;

/**
 * The expiry instants of the loaded grants that still carry usable credit.
 * They identify the next refresh deadline and restart the timer when the
 * server returns a different set of grants.
 */
function grantExpiryKey(grants: readonly CreditGrant[] | undefined): string {
  const expiries = new Set<number>();
  for (const grant of grants ?? []) {
    if (grant.expireTime === undefined || grant.remainingUsdMicros <= 0n) {
      continue;
    }
    expiries.add(timestampMs(grant.expireTime));
  }
  return [...expiries].sort((a, b) => a - b).join(",");
}

/**
 * Tracks whether a paid period end has passed while the component stays
 * mounted. The boundary timer updates the rendered state when the recorded end
 * time passes, and the returned recheck lets an action handler validate the
 * deadline again before it sends a request.
 */
function usePaidPeriodEnded(periodEndMs: number | undefined) {
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (periodEndMs === undefined) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const update = () => {
      clearTimeout(timer);
      const now = Date.now();
      setNowMs((previous) => (previous === now ? previous : now));
      const remaining = periodEndMs - now;
      if (remaining > 0) {
        timer = setTimeout(update, Math.min(remaining, MAX_TIMEOUT_MS));
      }
    };
    update();
    // A background tab can delay timers, so catch up when the tab returns.
    const refreshOnVisible = () => {
      if (document.visibilityState === "visible") update();
    };
    document.addEventListener("visibilitychange", refreshOnVisible);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", refreshOnVisible);
    };
  }, [periodEndMs]);

  return {
    ended:
      periodEndMs !== undefined && periodEndMs <= Math.max(nowMs, Date.now()),
    recheck: () => {
      const now = Date.now();
      setNowMs((previous) => (previous === now ? previous : now));
      return periodEndMs !== undefined && periodEndMs <= now;
    },
  };
}

/** The overview section: balance + subscription hero, credit grants and linked orgs. */
export function OverviewSection() {
  return (
    <div className="stack">
      <div className="overview-hero">
        <BalanceCard />
        <SubscriptionCard />
      </div>
      <CreditGrants />
      <LinkedOrganizationsPreview />
    </div>
  );
}

function BalanceCard() {
  const { billingAccountId, role } = useBillingAccount();
  // The account whose manual top-up was accepted. Another account never
  // inherits the interval, and it ends when this card unmounts. React Query
  // pauses it while the tab is in the background.
  const [topUpAccepted, setTopUpAccepted] = useState<{ accountId: string }>();
  // A change of account ends the interval for good: coming back to the first
  // account does not resume it.
  if (
    topUpAccepted !== undefined &&
    topUpAccepted.accountId !== billingAccountId
  ) {
    setTopUpAccepted(undefined);
  }
  // The result of a top-up that finished after a switch to another account
  // comes from an unmounted action and starts nothing.
  const shownAccountId = useRef(billingAccountId);
  shownAccountId.current = billingAccountId;
  const balance = useQuery(
    CreditService.method.getBalance,
    { billingAccountId },
    {
      refetchInterval:
        topUpAccepted?.accountId === billingAccountId
          ? TOP_UP_CREDIT_POLL_MS
          : false,
    },
  );
  const subscription = useQuery(CreditService.method.getSubscription, {
    billingAccountId,
  });
  const i18n = useI18n();
  const { t } = i18n;
  const sub = subscription.data?.subscription;
  const cancellationEndMs =
    sub?.status === SubscriptionStatus.ACTIVE &&
    sub.cancelAtPeriodEnd &&
    sub.currentPeriodEnd !== undefined
      ? timestampMs(sub.currentPeriodEnd)
      : undefined;
  // A scheduled cancellation stays stored as ACTIVE until the server records
  // the cancellation event, but billing stops counting it as active at the
  // period end, so new top-ups need the effective standing.
  const { ended: cancellationEnded, recheck: recheckCancellationEnd } =
    usePaidPeriodEnded(cancellationEndMs);
  const active =
    sub?.status === SubscriptionStatus.ACTIVE && !cancellationEnded;
  const canPay = can(role, Permission.ManagePayments);
  return (
    <section className="section" aria-labelledby="balance-title">
      <h2 id="balance-title">{t("balance.title")}</h2>
      {balance.isError && (
        <ErrorNotice
          error={balance.error}
          retryPending={balance.fetchStatus !== "idle"}
          onRetry={() => balance.refetch({ cancelRefetch: false })}
        />
      )}
      {balance.isPending ? (
        <Loading label={t("balance.loading")} />
      ) : balance.isLoadingError ? null : (
        <>
          <p
            className={
              balance.data.balanceUsdMicros < 0n
                ? "balance balance-debt"
                : "balance"
            }
          >
            {formatCredits(balance.data.balanceUsdMicros, i18n)}
          </p>
          {balance.data.balanceUsdMicros < 0n ? (
            <p className="muted">{t("balance.negative")}</p>
          ) : null}
        </>
      )}
      <TopUpActions
        key={billingAccountId}
        canPay={canPay}
        active={active}
        recheckActive={() =>
          sub?.status === SubscriptionStatus.ACTIVE && !recheckCancellationEnd()
        }
        subscriptionLoaded={subscription.data !== undefined}
        onAccepted={(accountId) => {
          if (accountId === shownAccountId.current) {
            setTopUpAccepted({ accountId });
          }
        }}
      />
    </section>
  );
}

function SubscriptionBadge({ subscription }: { subscription: Subscription }) {
  const { t } = useI18n();
  const variant =
    subscription.status === SubscriptionStatus.ACTIVE
      ? BadgeVariant.Success
      : subscription.status === SubscriptionStatus.PAST_DUE
        ? BadgeVariant.DangerSubtle
        : BadgeVariant.Neutral;
  return (
    <Badge variant={variant}>
      {t(labels.subscriptionStatus(subscription.status))}
    </Badge>
  );
}

function SubscriptionCard() {
  const { billingAccountId, role } = useBillingAccount();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const checkout = useCheckout();
  const actionFailure = useActionFailure();
  const i18n = useI18n();
  const { lang, t } = i18n;
  const currentI18n = useCurrentI18n(i18n);
  const subscription = useQuery(
    CreditService.method.getSubscription,
    { billingAccountId },
    { refetchInterval: pendingSubscriptionInterval },
  );
  const refresh = () => invalidateServices(queryClient, CreditService);

  // The account whose new activation still waits for its payment credit. A
  // new object starts a new wait, and another account never polls for it.
  const [creditWait, setCreditWait] = useState<{ accountId: string }>();
  // The polite announcements of the transition to ACTIVE and of a balance
  // change during the payment-credit wait. They stay empty on a first load
  // that already reports ACTIVE without a return from checkout.
  const [activated, setActivated] = useState<{ accountId: string }>();
  const [creditUpdate, setCreditUpdate] = useState<{
    accountId: string;
    balanceUsdMicros: bigint;
  }>();
  if (activated !== undefined && activated.accountId !== billingAccountId) {
    setActivated(undefined);
  }
  if (
    creditUpdate !== undefined &&
    creditUpdate.accountId !== billingAccountId
  ) {
    setCreditUpdate(undefined);
  }
  useEffect(() => {
    if (creditWait === undefined) return;
    const end = setTimeout(() => {
      setCreditWait(undefined);
      setCreditUpdate(undefined);
    }, ACTIVATION_CREDIT_WAIT_MS);
    return () => clearTimeout(end);
  }, [creditWait]);
  // A second observer of the balance that the balance card and the credit
  // list show. React Query pauses the interval while the tab is in the
  // background.
  const balance = useQuery(
    CreditService.method.getBalance,
    { billingAccountId },
    {
      refetchInterval:
        creditWait?.accountId === billingAccountId
          ? ACTIVATION_CREDIT_POLL_MS
          : false,
    },
  );
  const balanceUsdMicros = balance.data?.balanceUsdMicros;
  const observedBalance = useRef<{
    accountId: string;
    balanceUsdMicros?: bigint;
  }>({ accountId: billingAccountId, balanceUsdMicros });
  // Remember the balance seen before an activation as the baseline of its
  // wait, so the first late credit announces the new balance once.
  useEffect(() => {
    const last = observedBalance.current;
    if (last.accountId !== billingAccountId) {
      observedBalance.current = {
        accountId: billingAccountId,
        balanceUsdMicros,
      };
      return;
    }
    if (
      creditWait?.accountId !== billingAccountId ||
      balanceUsdMicros === undefined ||
      last.balanceUsdMicros === undefined
    ) {
      observedBalance.current = {
        accountId: billingAccountId,
        balanceUsdMicros,
      };
      return;
    }
    if (last.balanceUsdMicros === balanceUsdMicros) return;
    observedBalance.current = { accountId: billingAccountId, balanceUsdMicros };
    setCreditUpdate({ accountId: billingAccountId, balanceUsdMicros });
  }, [billingAccountId, balanceUsdMicros, creditWait?.accountId]);

  // When the stored status leaves PENDING, refresh the Top up action, the
  // balance and any posted grants. This runs once per transition within a
  // billing account when the read has a status. The server may set ACTIVE
  // before the payment webhook posts eligible credit, so a change to ACTIVE
  // also starts the credit wait. The hosted checkout unloads the app, so the
  // first status after a return from it counts as a change from PENDING.
  const polledStatus = subscription.data?.subscription?.status;
  const previous = useRef<
    { accountId: string; status?: SubscriptionStatus } | undefined
  >(undefined);
  useEffect(() => {
    const last = previous.current;
    previous.current = { accountId: billingAccountId, status: polledStatus };
    if (polledStatus === undefined) return;
    let lastStatus =
      last?.accountId === billingAccountId ? last.status : undefined;
    if (hasOpenedCheckout(billingAccountId)) {
      lastStatus ??= SubscriptionStatus.PENDING;
      if (polledStatus !== SubscriptionStatus.PENDING) forgetOpenedCheckout();
    }
    if (
      lastStatus !== undefined &&
      lastStatus !== SubscriptionStatus.ACTIVE &&
      polledStatus === SubscriptionStatus.ACTIVE
    ) {
      setActivated({ accountId: billingAccountId });
      setCreditUpdate(undefined);
      setCreditWait({ accountId: billingAccountId });
    }
    if (
      lastStatus === SubscriptionStatus.PENDING &&
      polledStatus !== SubscriptionStatus.PENDING
    ) {
      // Invalidation reuses an in-flight first balance read, and its response
      // can predate the payment. Cancel that read for this account first so
      // the invalidation starts a new request.
      const cancellation = cancelPendingFirstRead(queryClient, {
        queryKey: createConnectQueryKey({
          schema: CreditService.method.getBalance,
          transport,
          input: { billingAccountId },
          cardinality: "finite",
        }),
        exact: true,
      });
      void (cancellation
        ? cancellation.then(() =>
            invalidateServices(queryClient, CreditService),
          )
        : invalidateServices(queryClient, CreditService));
    }
  }, [billingAccountId, polledStatus, queryClient, transport]);
  const start = useMutation(CreditService.method.startSubscription);
  const cancel = useMutation(CreditService.method.cancelSubscription, {
    onSuccess: refresh,
  });
  const resume = useMutation(CreditService.method.resumeSubscription, {
    onSuccess: refresh,
  });
  const [canceling, setCanceling] = useState(false);
  const [startError, setStartError] = useState<unknown>();
  const [startingCheckout, setStartingCheckout] = useState(false);
  const canPay = can(role, Permission.ManagePayments);
  const sub = subscription.data?.subscription;
  const status = sub?.status ?? SubscriptionStatus.NONE;
  const startable =
    status === SubscriptionStatus.NONE ||
    status === SubscriptionStatus.CANCELED ||
    status === SubscriptionStatus.PENDING ||
    status === SubscriptionStatus.UNSPECIFIED;
  // Polling can remove and restore the action during one request. Check the
  // committed view at launch without resetting the in-flight attempt.
  const stillStartable = useRef(startable);
  useLayoutEffect(() => {
    stillStartable.current = startable;
  }, [startable]);
  const current =
    status === SubscriptionStatus.ACTIVE ||
    status === SubscriptionStatus.PAST_DUE;
  const canCancel = canPay && current && sub?.cancelAtPeriodEnd === false;
  const cancelOpen = canCancel && canceling;
  if (canceling && !cancelOpen) setCanceling(false);
  const paidPeriodEndMs =
    current &&
    sub?.currentPeriodEnd !== undefined &&
    (status === SubscriptionStatus.PAST_DUE || sub?.cancelAtPeriodEnd === true)
      ? timestampMs(sub.currentPeriodEnd)
      : undefined;
  // A scheduled cancellation stays stored as ACTIVE until the server records
  // the cancellation event, but billing stops counting it as active at the
  // period end. Show that effective end and disable resuming it.
  const { ended: paidPeriodEnded, recheck: recheckPaidPeriodEnd } =
    usePaidPeriodEnded(paidPeriodEndMs);

  // End the checkout lifetime as soon as a committed view loses payment
  // access, changes accounts, or unmounts. Keep the guard in the scope so
  // repeated presses are blocked before React updates the button.
  const checkoutScope = useRef<
    | {
        controller: AbortController;
        starting: boolean;
        navigation?: CheckoutNavigation;
      }
    | undefined
  >(undefined);
  useLayoutEffect(() => {
    setStartingCheckout(false);
    // A settled start error belongs to the checkout scope that this effect
    // ends, so it must not outlive a payment-access or account change.
    setStartError(undefined);
    if (!canPay) return;
    const controller = new AbortController();
    checkoutScope.current = { controller, starting: false };
    return () => {
      checkoutScope.current = undefined;
      controller.abort();
    };
  }, [billingAccountId, canPay]);

  const startCheckout = async () => {
    const scope = checkoutScope.current;
    if (scope === undefined || scope.starting) return;
    scope.starting = true;
    setStartingCheckout(true);
    const { signal } = scope.controller;
    setStartError(undefined);
    try {
      const res = await start.mutateAsync({ billingAccountId });
      // Read the stored status again: the browser can keep this page and show
      // it when the user comes back. A stale request also refreshes the reads
      // of its own account. A slow read must not delay the checkout, and a
      // failed read only leaves stale data.
      void refresh().catch(() => undefined);
      if (signal.aborted || !stillStartable.current) return;
      const navigation = checkout.open(
        res.checkoutUrl,
        currentI18n.current.lang,
        signal,
      );
      rememberOpenedCheckout(billingAccountId);
      if (navigation) {
        scope.navigation = navigation;
        await navigation.returned;
      }
    } catch (error) {
      // The server already has a subscription, so the cached status that
      // offered this action is stale. Read it again, even for an abandoned
      // view, so the action leaves once the stored status arrives.
      if (error instanceof ConnectError && error.code === Code.AlreadyExists) {
        void refresh().catch(() => undefined);
      }
      if (!signal.aborted) setStartError(error);
    } finally {
      if (checkoutScope.current === scope) {
        scope.navigation = undefined;
        scope.starting = false;
        setStartingCheckout(false);
      }
    }
  };

  if (subscription.isPending) {
    return (
      <section className="section" aria-label={t("subscription.title")}>
        <Loading label={t("subscription.loading")} />
      </section>
    );
  }
  if (subscription.isLoadingError) {
    return (
      <section className="section" aria-label={t("subscription.title")}>
        <ErrorNotice
          error={subscription.error}
          onRetry={() => void subscription.refetch()}
        />
      </section>
    );
  }
  const price =
    sub !== undefined && sub.priceUsdMicros > 0n
      ? sub.priceUsdMicros
      : DEFAULT_SUBSCRIPTION_PRICE_USD_MICROS;
  // A failed checkout attempt stays while the action can be retried. Once a
  // successful read removes that action, its retry instruction is stale. An
  // `AlreadyExists` failure instead explains the stored subscription, so it
  // stays with the refreshed card.
  if (
    !startable &&
    startError !== undefined &&
    !(
      startError instanceof ConnectError &&
      startError.code === Code.AlreadyExists
    )
  ) {
    setStartError(undefined);
  }

  return (
    <section className="section" aria-labelledby="subscription-title">
      <RefetchNotice
        error={subscription.isRefetchError ? subscription.error : undefined}
        onRetry={() => void subscription.refetch()}
      />
      {actionFailure.notice}
      <div className="section-header">
        <h2 id="subscription-title">{t("subscription.title")}</h2>
        {sub !== undefined ? <SubscriptionBadge subscription={sub} /> : null}
      </div>
      <p className="muted">
        {t("subscription.price", {
          price: formatUsd(price, lang),
          creditCap: formatCredits(SUBSCRIPTION_CREDIT_CAP_USD_MICROS, i18n),
        })}
      </p>
      {status === SubscriptionStatus.PENDING ? (
        <p role="status">
          {t(canPay ? "subscription.pending" : "subscription.pendingViewer")}
        </p>
      ) : null}
      {status === SubscriptionStatus.PAST_DUE ? (
        <p role="status">{t("subscription.pastDue")}</p>
      ) : null}
      <p role="status" className="visually-hidden">
        {status === SubscriptionStatus.ACTIVE &&
        activated?.accountId === billingAccountId
          ? t("subscription.activated")
          : null}
      </p>
      <p role="status" className="visually-hidden">
        {status === SubscriptionStatus.ACTIVE &&
        creditWait?.accountId === billingAccountId &&
        creditUpdate?.accountId === billingAccountId
          ? t("balance.updated", {
              balance: formatCredits(creditUpdate.balanceUsdMicros, i18n),
            })
          : null}
      </p>
      {current && sub?.currentPeriodEnd !== undefined ? (
        <>
          <p>
            {t(
              paidPeriodEnded
                ? "subscription.paidPeriodEndedOn"
                : sub.cancelAtPeriodEnd
                  ? "subscription.endsOn"
                  : "subscription.renewsOn",
              { date: formatDate(sub.currentPeriodEnd, lang) },
            )}
          </p>
          {paidPeriodEnded ? (
            <p>{t("subscription.paidFeaturesEnded")}</p>
          ) : null}
        </>
      ) : null}
      {startError !== undefined ? <ErrorNotice error={startError} /> : null}
      {canPay ? (
        <div className="actions">
          {startable ? (
            <Button
              pendingAnnouncement={t("common.loading")}
              disabled={startingCheckout}
              focusableWhenDisabled
              onClick={startCheckout}
              onKeyDown={(event) => {
                // A 204 response or a browser without the Navigation API can
                // leave the page in place without reporting a cancellation.
                if (event.key === "Escape" && !event.defaultPrevented) {
                  checkoutScope.current?.navigation?.stop();
                }
              }}
            >
              {t(
                status === SubscriptionStatus.PENDING
                  ? "subscription.continueCheckout"
                  : "subscription.start",
              )}
            </Button>
          ) : null}
          {canCancel ? (
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setCanceling(true)}
            >
              {t("subscription.cancel")}
            </Button>
          ) : null}
          {current && sub!.cancelAtPeriodEnd ? (
            <Button
              pendingAnnouncement={t("common.loading")}
              disabled={paidPeriodEnded}
              onClick={async () => {
                if (recheckPaidPeriodEnd()) return;
                try {
                  const resumed = await resume.mutateAsync({
                    billingAccountId,
                  });
                  actionFailure.clear();
                  // The toast must agree with the refreshed card. Only ACTIVE
                  // counts as active for billing, so a past-due subscription
                  // only had its scheduled cancellation removed.
                  const refreshed = queryClient.getQueryData<{
                    subscription?: Subscription;
                  }>(
                    createConnectQueryKey({
                      schema: CreditService.method.getSubscription,
                      transport,
                      input: { billingAccountId },
                      cardinality: "finite",
                    }),
                  )?.subscription;
                  const status =
                    refreshed?.status ?? resumed.subscription?.status;
                  toast.success(
                    currentI18n.current.t(
                      status === SubscriptionStatus.ACTIVE
                        ? "subscription.resumed"
                        : "subscription.cancellationRemovedPastDue",
                    ),
                  );
                } catch (error) {
                  actionFailure.report(error);
                }
              }}
            >
              {t("subscription.resume")}
            </Button>
          ) : null}
        </div>
      ) : null}
      <ConfirmDialog
        open={cancelOpen}
        onOpenChange={setCanceling}
        target={billingAccountId}
        title={t("subscription.cancelDialog.title")}
        description={
          // A past-due subscription lacks active standing, so its wording
          // must not promise that it stays active, with or without a date.
          status === SubscriptionStatus.PAST_DUE
            ? t("subscription.cancelDialog.descriptionPastDue")
            : sub?.currentPeriodEnd !== undefined
              ? t("subscription.cancelDialog.descriptionWithDate", {
                  date: formatDate(sub.currentPeriodEnd, lang),
                })
              : t("subscription.cancelDialog.description")
        }
        confirmLabel={t("subscription.cancel")}
        onConfirm={async () => {
          if (!cancelOpen) return;
          await cancel.mutateAsync({ billingAccountId });
        }}
      />
    </section>
  );
}

/**
 * Percent of the original credit that remains, with up to six decimal places.
 * A whole percent truncates a small remaining share, such as 0.99%, to zero
 * and draws an empty progress bar.
 */
function grantPercent(remaining: bigint, original: bigint): number {
  if (original <= 0n || remaining <= 0n) return 0;
  if (remaining >= original) return 100;
  return Number((remaining * 100_000_000n) / original) / 1_000_000;
}

function CreditGrants() {
  const { billingAccountId } = useBillingAccount();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const balance = useQuery(CreditService.method.getBalance, {
    billingAccountId,
  });
  const grants = balance.data?.creditGrants;
  const expiryKey = grantExpiryKey(grants);
  // A grant that expires while Overview stays mounted changes the spendable
  // balance and the remaining grants. Refresh GetBalance at the next future
  // expiry, catch up when visibility returns after a skipped deadline, and
  // keep retrying an overdue grant for a bounded time if the server still
  // returns it (for example when the browser clock is ahead of the server).
  useEffect(() => {
    if (expiryKey === "") return;
    const expiries = expiryKey.split(",").map(Number);
    let cancelled = false;
    let expiryTimer: ReturnType<typeof setTimeout> | undefined;
    let overdueTimer: ReturnType<typeof setTimeout> | undefined;
    let overdueRechecks = 0;
    let refreshInFlight: Promise<void> | undefined;

    const hasOverdueExpiry = () =>
      expiries.some((expiry) => expiry <= Date.now());

    const refetchBalance = (cancelRefetch: boolean) => {
      if (cancelled) return Promise.resolve();
      if (refreshInFlight !== undefined) return refreshInFlight;
      refreshInFlight = queryClient
        .refetchQueries(
          {
            queryKey: createConnectQueryKey({
              schema: CreditService.method.getBalance,
              transport,
              input: { billingAccountId },
              cardinality: "finite",
            }),
            exact: true,
          },
          { cancelRefetch },
        )
        // The query state reports the failure; only a successful replacement
        // changes the visible balance and grants.
        .then(
          () => undefined,
          () => undefined,
        )
        .finally(() => {
          refreshInFlight = undefined;
        });
      return refreshInFlight;
    };

    function armNextExpiry() {
      if (cancelled) return;
      clearTimeout(expiryTimer);
      expiryTimer = undefined;
      const now = Date.now();
      const next = expiries.find((expiry) => expiry > now);
      if (next === undefined) return;
      const delay = Math.min(Math.max(next - now, 0), GRANT_EXPIRY_RECHECK_MS);
      expiryTimer = setTimeout(() => {
        expiryTimer = undefined;
        if (cancelled) return;
        if (next <= Date.now()) {
          overdueRechecks = 0;
          void refreshAtExpiry();
        } else {
          armNextExpiry();
        }
      }, delay);
    }

    function scheduleOverdue() {
      if (cancelled || overdueTimer !== undefined) return;
      if (overdueRechecks >= GRANT_EXPIRY_MAX_RECOVERIES) return;
      if (!hasOverdueExpiry()) return;
      const delay = GRANT_EXPIRY_RECOVERY_MS * 2 ** overdueRechecks;
      overdueTimer = setTimeout(() => {
        overdueTimer = undefined;
        if (cancelled) return;
        overdueRechecks += 1;
        void refetchBalance(true).then(advanceAfterRefresh);
      }, delay);
    }

    function advanceAfterRefresh() {
      if (cancelled) return;
      if (hasOverdueExpiry()) {
        scheduleOverdue();
      } else {
        armNextExpiry();
      }
    }

    const refreshAtExpiry = () =>
      refetchBalance(true).then(advanceAfterRefresh);

    function refreshOnVisible() {
      if (cancelled || document.visibilityState !== "visible") return;
      clearTimeout(expiryTimer);
      expiryTimer = undefined;
      clearTimeout(overdueTimer);
      overdueTimer = undefined;
      if (hasOverdueExpiry()) {
        overdueRechecks = 0;
        void refreshAtExpiry();
      } else {
        armNextExpiry();
      }
    }

    if (hasOverdueExpiry()) {
      overdueRechecks = 0;
      void refreshAtExpiry();
    } else {
      armNextExpiry();
    }
    // Listen on both so a synthetic event on either target catches a deadline
    // the browser timer missed; a real event reaches both listeners.
    document.addEventListener("visibilitychange", refreshOnVisible);
    window.addEventListener("visibilitychange", refreshOnVisible);
    return () => {
      cancelled = true;
      clearTimeout(expiryTimer);
      clearTimeout(overdueTimer);
      document.removeEventListener("visibilitychange", refreshOnVisible);
      window.removeEventListener("visibilitychange", refreshOnVisible);
    };
  }, [billingAccountId, expiryKey, queryClient, transport]);
  const i18n = useI18n();
  const { lang, t, rich } = i18n;
  return (
    <section className="section" aria-labelledby="grants-title">
      <h2 id="grants-title">{t("credit.title")}</h2>
      <p className="muted">{t("credit.description")}</p>
      {balance.isError && (
        <ErrorNotice
          error={balance.error}
          announce={false}
          retryPending={balance.fetchStatus !== "idle"}
          onRetry={() => balance.refetch({ cancelRefetch: false })}
        />
      )}
      {balance.isPending ? (
        <Loading label={t("credit.loading")} />
      ) : grants === undefined ? null : grants.length === 0 ? (
        <Empty title={t("credit.empty")} />
      ) : (
        <ul className="list" role="list" aria-label={t("credit.list")}>
          {grants.map((grant) => {
            const pct = grantPercent(
              grant.remainingUsdMicros,
              grant.originalUsdMicros,
            );
            return (
              <li key={grant.creditGrantId} className="list-row">
                <div className="list-main">
                  <span className="list-title">
                    {t(labels.ledgerKind(grant.source))}
                  </span>
                  <span className="muted">
                    {t("credit.dates", {
                      bought: formatDate(grant.createTime, lang),
                      expires: formatDate(grant.expireTime, lang),
                    })}
                  </span>
                </div>
                <div className="grant-progress">
                  <div className="list-actions">
                    <span className="amount amount-message">
                      {rich("credit.remainingOf", {
                        remaining: formatCredits(
                          grant.remainingUsdMicros,
                          i18n,
                        ),
                        original: (
                          <span className="muted">
                            {formatCredits(grant.originalUsdMicros, i18n)}
                          </span>
                        ),
                      })}
                    </span>
                    {grant.remainingUsdMicros === 0n ? (
                      <Badge>{t("credit.used")}</Badge>
                    ) : null}
                  </div>
                  {grant.remainingUsdMicros > 0n ? (
                    <div className="grant-bar-track" aria-hidden="true">
                      <div
                        className="grant-bar-fill"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

function LinkedOrganizationsPreview() {
  const { billingAccountId } = useBillingAccount();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const schema = BillingUsageService.method.listLinkedOrganizations;
  const fullListKey = createConnectQueryKey({
    schema,
    transport,
    input: { billingAccountId, pageSize: LIST_PAGE_SIZE },
    cardinality: "infinite",
    pageParamKey: "pageToken",
  });
  const orgs = useAllPages(
    BillingUsageService.method.listLinkedOrganizations,
    { billingAccountId },
    (page) => ({
      items: page.linkedOrganizations,
      nextPageToken: page.nextPageToken,
    }),
    (org) => `${org.service}/${org.organizationId}`,
    {
      pageSize: 3,
      stopAfterFirstNonEmptyPage: true,
      staleTime: 30_000,
      refetchOnMount: ({ state }) => {
        // The Organizations page caches its paginated reads separately. A
        // newer successful read there makes even a fresh preview worth rereading.
        const fullListUpdatedAt =
          queryClient.getQueryState(fullListKey)?.dataUpdatedAt ?? 0;
        return fullListUpdatedAt > state.dataUpdatedAt ? "always" : true;
      },
      refetchOnWindowFocus: false,
    },
  );
  const i18n = useI18n();
  const { t } = i18n;
  // Keep the last loaded preview while a refresh reads an empty first page
  // and its continuation. A list that ended with an empty token clears the
  // retained preview, so a successful empty list hides the section.
  const retainedPreview = useRef<{
    billingAccountId: string;
    organizations: LinkedOrganization[];
  }>({ billingAccountId, organizations: [] });
  if (retainedPreview.current.billingAccountId !== billingAccountId) {
    retainedPreview.current = { billingAccountId, organizations: [] };
  }
  if (orgs.isExhausted || orgs.items.length > 0) {
    retainedPreview.current = { billingAccountId, organizations: orgs.items };
  }
  const preview =
    orgs.isExhausted || orgs.items.length > 0
      ? orgs.items
      : retainedPreview.current.organizations;
  // The first read and a list that ended without organizations show no
  // section, also when a later refetch of the empty list fails. A retry of a
  // failed first read is pending again, but it keeps the section and its
  // heading.
  if (orgs.isPending && orgs.errorUpdateCount === 0) return null;
  if (orgs.isExhausted && preview.length === 0) return null;
  const urls = suiteAppUrls();
  return (
    <section className="section" aria-labelledby="overview-orgs-title">
      <div className="section-header">
        <h2 id="overview-orgs-title">{t("organizations.title")}</h2>
        <Link
          to={routePath({
            id: RouteId.BillingAccount,
            billingAccountId,
            section: BillingSection.Organizations,
          })}
        >
          {t("organizations.manage")} →
        </Link>
      </div>
      <RefetchNotice
        error={orgs.refreshError}
        onRetry={() => void orgs.refetch()}
      />
      {orgs.isPending ? (
        <Loading label={t("organizations.loading")} />
      ) : orgs.error ? (
        <ErrorNotice error={orgs.error} onRetry={() => void orgs.refetch()} />
      ) : (
        <>
          {preview.length > 0 ? (
            <ul
              className="list"
              role="list"
              aria-label={t("organizations.title")}
            >
              {preview.map((org) => {
                const status = org.status?.status ?? BillingStatus.UNSPECIFIED;
                return (
                  <li
                    key={`${org.service}/${org.organizationId}`}
                    className="list-row"
                  >
                    <div className="list-title-row">
                      <span className="list-title">
                        {org.organizationName !== ""
                          ? org.organizationName
                          : org.organizationId}
                      </span>
                      <Badge>{serviceName(org.service, i18n)}</Badge>
                      <Badge
                        variant={
                          status === BillingStatus.ALLOWED
                            ? BadgeVariant.Success
                            : status === BillingStatus.UNSPECIFIED
                              ? BadgeVariant.Neutral
                              : BadgeVariant.DangerSubtle
                        }
                      >
                        {t(labels.billingStatus(status))}
                      </Badge>
                    </div>
                    {org.service === ServiceId.OWNSAND ? (
                      <a
                        href={`${urls.console}/orgs/${encodeURIComponent(org.organizationId)}/ownsand/settings`}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {t("organizations.openInService", {
                          service: "OwnSand",
                        })}{" "}
                        →
                      </a>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          ) : null}
          <MorePages pages={orgs} />
        </>
      )}
    </section>
  );
}
