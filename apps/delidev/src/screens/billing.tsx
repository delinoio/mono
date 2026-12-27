// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  AccountAppearance,
  AccountService,
} from "@delino/accounts-protos/v1/account_pb";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  LedgerEntryKind,
  type Subscription,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  BillingStatus,
  BillingUsageService,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { EmptyState } from "delino-ui/empty-state";
import { NumberInput } from "delino-ui/number-input";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Switch } from "delino-ui/switch";
import { Tabs, TabsList, TabsPanel, TabsTab } from "delino-ui/tabs";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { useEffect, useMemo, useState } from "react";
import {
  formatCredits,
  formatTimestamp,
  formatUsd,
  MICRO_USD_PER_CREDIT,
  openExternalUrl,
  pages,
  useRequestIds,
} from "../api.ts";
import { useI18n } from "../i18n.ts";
import { Failure } from "../ui/failure.tsx";
import { LoadingList, SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";

enum BillingTab {
  Billing = "billing",
  Account = "account",
}

const CREDIT_INPUT_STEP = 10;

interface PendingTopUpAttempt {
  billingAccountId: string;
  amountUsdMicros: bigint;
  idempotencyKey: string;
  inputKey: string;
  paymentUrl: string;
}

function usdToMicros(usd: number): bigint {
  return BigInt(Math.round(usd * 100)) * 10_000n;
}

function creditsToMicros(credits: number): bigint {
  return BigInt(Math.trunc(credits)) * MICRO_USD_PER_CREDIT;
}

function microsToCreditsNumber(micros: bigint | undefined): number {
  if (!micros) return 0;
  return Number(micros / MICRO_USD_PER_CREDIT);
}

function isValidCreditIncrement(
  value: number | null,
  min: number,
  max?: number,
): boolean {
  if (value === null || !Number.isInteger(value)) return false;
  if (value < min) return false;
  if (max !== undefined && value > max) return false;
  return value % CREDIT_INPUT_STEP === 0;
}

export function BillingWorkspace() {
  const { t, lang } = useI18n();
  const transport = useTransport();
  const workspace = useWorkspace();
  const topUpIds = useRequestIds();

  const [tab, setTab] = useState<BillingTab>(BillingTab.Billing);
  const [selectedAccountId, setSelectedAccountId] = useState("");
  const [createAccountOpen, setCreateAccountOpen] = useState(false);
  const [topUpOpen, setTopUpOpen] = useState(false);
  const [awaitingCheckoutAccountId, setAwaitingCheckoutAccountId] = useState<
    string | null
  >(null);
  const [pendingTopUps, setPendingTopUps] = useState<
    Record<string, PendingTopUpAttempt>
  >({});
  const [deleteAccountOpen, setDeleteAccountOpen] = useState(false);

  const billingAccountsApi = useMemo(
    () => createClient(BillingAccountService, transport),
    [transport],
  );
  const creditApi = useMemo(
    () => createClient(CreditService, transport),
    [transport],
  );
  const usageApi = useMemo(
    () => createClient(BillingUsageService, transport),
    [transport],
  );
  const accountApi = useMemo(
    () => createClient(AccountService, transport),
    [transport],
  );

  const accounts = useQuery({
    queryKey: ["billing-accounts"],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await billingAccountsApi.listBillingAccounts(
          { pageSize: 200, pageToken },
          { signal },
        );
        return {
          items: res.billingAccounts,
          nextPageToken: res.nextPageToken,
        };
      }),
  });

  const activeAccount =
    accounts.data?.find((a) => a.billingAccountId === selectedAccountId) ??
    accounts.data?.[0];
  const accountId = activeAccount?.billingAccountId ?? "";

  const balance = useQuery({
    queryKey: ["billing-balance", accountId],
    enabled: Boolean(accountId),
    queryFn: ({ signal }) =>
      creditApi.getBalance({ billingAccountId: accountId }, { signal }),
  });

  const subscription = useQuery<Subscription | null>({
    queryKey: ["billing-subscription", accountId],
    enabled: Boolean(accountId),
    refetchInterval: (query) =>
      query.state.data?.status === SubscriptionStatus.PENDING ||
      awaitingCheckoutAccountId === accountId
        ? 2500
        : false,
    queryFn: async ({ signal }) => {
      const res = await creditApi.getSubscription(
        { billingAccountId: accountId },
        { signal },
      );
      return res.subscription ?? null;
    },
  });

  const autoTopUp = useQuery({
    queryKey: ["billing-auto-top-up", accountId],
    enabled: Boolean(accountId),
    queryFn: async ({ signal }) => {
      const res = await creditApi.getAutoTopUpSettings(
        { billingAccountId: accountId },
        { signal },
      );
      return { billingAccountId: accountId, settings: res.settings ?? null };
    },
  });

  const alerts = useQuery({
    queryKey: ["billing-alerts", accountId],
    enabled: Boolean(accountId),
    queryFn: async ({ signal }) => {
      const res = await creditApi.getAlertSettings(
        { billingAccountId: accountId },
        { signal },
      );
      return { billingAccountId: accountId, settings: res.settings ?? null };
    },
  });

  const ledger = useQuery({
    queryKey: ["billing-ledger", accountId],
    enabled: Boolean(accountId),
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await creditApi.listLedgerEntries(
          { billingAccountId: accountId, pageSize: 50, pageToken },
          { signal },
        );
        return {
          items: res.ledgerEntries,
          nextPageToken: res.nextPageToken,
        };
      }),
  });

  const invoices = useQuery({
    queryKey: ["billing-invoices", accountId],
    enabled: Boolean(accountId),
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await creditApi.listInvoices(
          { billingAccountId: accountId, pageSize: 50, pageToken },
          { signal },
        );
        return { items: res.invoices, nextPageToken: res.nextPageToken };
      }),
  });

  const linkedOrgs = useQuery({
    queryKey: ["billing-linked-orgs", accountId],
    enabled: Boolean(accountId),
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const res = await usageApi.listLinkedOrganizations(
          { billingAccountId: accountId, pageSize: 100, pageToken },
          { signal },
        );
        return {
          items: res.linkedOrganizations,
          nextPageToken: res.nextPageToken,
        };
      }),
  });

  // Account & Security queries
  const profile = useQuery({
    queryKey: ["account-profile"],
    enabled: tab === BillingTab.Account,
    queryFn: async ({ signal }) => {
      const res = await accountApi.getProfile({}, { signal });
      return res.profile ?? null;
    },
  });

  const preferences = useQuery({
    queryKey: ["account-preferences"],
    enabled: tab === BillingTab.Account,
    queryFn: async ({ signal }) => {
      const res = await accountApi.getPreferences({}, { signal });
      return res.preferences ?? null;
    },
  });

  const deletionStatus = useQuery({
    queryKey: ["account-deletion-status"],
    enabled: tab === BillingTab.Account,
    queryFn: ({ signal }) =>
      accountApi.getAccountDeletionStatus({}, { signal }),
  });

  // Billing mutations
  const startSub = useMutation({
    mutationFn: () =>
      creditApi.startSubscription({ billingAccountId: accountId }),
    onSuccess: async (res) => {
      setAwaitingCheckoutAccountId(accountId);
      if (res.checkoutUrl) {
        await openExternalUrl(res.checkoutUrl);
      }
      void subscription.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const cancelSub = useMutation({
    mutationFn: () =>
      creditApi.cancelSubscription({ billingAccountId: accountId }),
    onSuccess: () => {
      toast.success(t("billing.subCanceled"));
      void subscription.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const resumeSub = useMutation({
    mutationFn: () =>
      creditApi.resumeSubscription({ billingAccountId: accountId }),
    onSuccess: () => {
      toast.success(t("billing.subResumed"));
      void subscription.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const openInvoice = useMutation({
    mutationFn: (paddleTransactionId: string) =>
      creditApi.getInvoiceUrl({
        billingAccountId: accountId,
        paddleTransactionId,
      }),
    onSuccess: async (res) => {
      if (res.invoiceUrl) {
        await openExternalUrl(res.invoiceUrl);
      }
    },
    onError: () => toast.error(t("error.internal")),
  });

  // Auto top-up & alert local form state (in Delino prepaid credits; 1 USD = 1,000 credits)
  const [autoTopUpLoadedAccountId, setAutoTopUpLoadedAccountId] = useState<
    string | null
  >(null);
  const [alertsLoadedAccountId, setAlertsLoadedAccountId] = useState<
    string | null
  >(null);
  const [autoEnabled, setAutoEnabled] = useState(false);
  const [thresholdCredits, setThresholdCredits] = useState<number | null>(
    10_000,
  );
  const [topUpAmountCredits, setTopUpAmountCredits] = useState<number | null>(
    25_000,
  );
  const [monthlyCapCredits, setMonthlyCapCredits] = useState<number | null>(
    250_000,
  );
  const [alertThresholdCredits, setAlertThresholdCredits] = useState<
    number | null
  >(10_000);

  useEffect(() => {
    const entry = autoTopUp.data;
    if (!entry || entry.billingAccountId !== accountId || !entry.settings) {
      setAutoTopUpLoadedAccountId(null);
      return;
    }
    const s = entry.settings;
    setAutoEnabled(s.enabled);
    setThresholdCredits(microsToCreditsNumber(s.thresholdUsdMicros));
    setTopUpAmountCredits(microsToCreditsNumber(s.amountUsdMicros));
    setMonthlyCapCredits(microsToCreditsNumber(s.monthlyCapUsdMicros));
    setAutoTopUpLoadedAccountId(accountId);
  }, [accountId, autoTopUp.data]);

  useEffect(() => {
    const entry = alerts.data;
    if (!entry || entry.billingAccountId !== accountId || !entry.settings) {
      setAlertsLoadedAccountId(null);
      return;
    }
    setAlertThresholdCredits(
      microsToCreditsNumber(entry.settings.lowBalanceThresholdUsdMicros),
    );
    setAlertsLoadedAccountId(accountId);
  }, [accountId, alerts.data]);

  const billingSettingsReady =
    Boolean(accountId) &&
    autoTopUpLoadedAccountId === accountId &&
    alertsLoadedAccountId === accountId &&
    autoTopUp.isSuccess &&
    alerts.isSuccess &&
    !autoTopUp.isFetching &&
    !alerts.isFetching &&
    Boolean(autoTopUp.data?.settings) &&
    Boolean(alerts.data?.settings);

  const thresholdMin = autoEnabled ? 10_000 : 0;
  const amountMin = autoEnabled ? 25_000 : 0;
  const amountMax = autoEnabled ? 10_000_000 : undefined;
  const capMin = autoEnabled ? Math.max(25_000, topUpAmountCredits ?? 0) : 0;

  const thresholdValid = isValidCreditIncrement(thresholdCredits, thresholdMin);
  const amountValid = isValidCreditIncrement(
    topUpAmountCredits,
    amountMin,
    amountMax,
  );
  const capValid = isValidCreditIncrement(monthlyCapCredits, capMin);
  const alertValid = isValidCreditIncrement(alertThresholdCredits, 0);
  const creditInputsValid =
    thresholdValid && amountValid && capValid && alertValid;

  const saveAutoTopUp = useMutation({
    mutationFn: async () => {
      if (!creditInputsValid) {
        throw new Error("Invalid credit increment");
      }
      await creditApi.updateAutoTopUpSettings({
        billingAccountId: accountId,
        settings: {
          enabled: autoEnabled,
          thresholdUsdMicros: creditsToMicros(thresholdCredits!),
          amountUsdMicros: creditsToMicros(topUpAmountCredits!),
          monthlyCapUsdMicros: creditsToMicros(monthlyCapCredits!),
        },
      });
      await creditApi.updateAlertSettings({
        billingAccountId: accountId,
        settings: {
          lowBalanceThresholdUsdMicros: creditsToMicros(alertThresholdCredits!),
        },
      });
    },
    onSuccess: () => {
      toast.success(t("billing.settingsSaved"));
      void autoTopUp.refetch();
      void alerts.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  // Profile & preferences state
  const [profileInitialized, setProfileInitialized] = useState(false);
  const [displayName, setDisplayName] = useState("");
  const [username, setUsername] = useState("");
  const [preferencesInitialized, setPreferencesInitialized] = useState(false);
  const [billingNotices, setBillingNotices] = useState(true);
  const [productUpdates, setProductUpdates] = useState(false);

  useEffect(() => {
    if (!profile.data) {
      setProfileInitialized(false);
      return;
    }
    setDisplayName(profile.data.displayName);
    setUsername(profile.data.username);
    setProfileInitialized(true);
  }, [profile.data]);

  const profileReady =
    profileInitialized &&
    profile.isSuccess &&
    !profile.isFetching &&
    Boolean(profile.data);

  useEffect(() => {
    if (!preferences.data) {
      setPreferencesInitialized(false);
      return;
    }
    setBillingNotices(preferences.data.billingAndAccountNoticesEnabled);
    setProductUpdates(preferences.data.productUpdatesEnabled);
    setPreferencesInitialized(true);
  }, [preferences.data]);

  const preferencesReady =
    preferencesInitialized &&
    preferences.isSuccess &&
    !preferences.isFetching &&
    Boolean(preferences.data);

  const saveProfile = useMutation({
    mutationFn: () => {
      const current = profile.data;
      if (!current) {
        throw new Error("Account profile has not loaded");
      }
      return accountApi.updateProfile({
        displayName: displayName.trim(),
        username: username.trim(),
        avatarUrl: current.avatarUrl,
      });
    },
    onSuccess: () => {
      toast.success(t("billing.profileSaved"));
      void profile.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const savePreferences = useMutation({
    mutationFn: () => {
      const current = preferences.data;
      if (!current) {
        throw new Error("Account preferences have not loaded");
      }
      return accountApi.updatePreferences({
        language: current.language,
        timeZone: current.timeZone,
        appearance: current.appearance || AccountAppearance.SYSTEM,
        billingAndAccountNoticesEnabled: billingNotices,
        productUpdatesEnabled: productUpdates,
      });
    },
    onSuccess: () => {
      toast.success(t("billing.preferencesSaved"));
      void preferences.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const requestExport = useMutation({
    mutationFn: () => accountApi.requestDataExport({}),
    onSuccess: () => {
      toast.success(t("billing.exportRequested"));
      void deletionStatus.refetch();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const deleteAccount = useMutation({
    mutationFn: () => accountApi.deleteAccount({}),
    onSuccess: async () => {
      setDeleteAccountOpen(false);
      await workspace.signOut();
    },
    onError: () => toast.error(t("error.internal")),
  });

  const sub = subscription.data;
  const subActive = sub?.status === SubscriptionStatus.ACTIVE;
  const subPending =
    sub?.status === SubscriptionStatus.PENDING ||
    awaitingCheckoutAccountId === accountId;
  const activePendingTopUp = accountId ? pendingTopUps[accountId] : undefined;

  useEffect(() => {
    if (subActive && awaitingCheckoutAccountId === accountId) {
      setAwaitingCheckoutAccountId(null);
      void balance.refetch();
      void ledger.refetch();
    }
  }, [subActive, awaitingCheckoutAccountId, accountId, balance, ledger]);

  useEffect(() => {
    if (!accountId || !subPending) return;
    const refresh = () => {
      void subscription.refetch();
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") refresh();
    };
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [accountId, subPending, subscription]);

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>Accounts</span>
            <span aria-hidden="true">/</span>
            <span>{t("nav.billing")}</span>
          </div>
        }
        title={t("nav.billing")}
        description={t("billing.intro")}
        meta={<Badge variant={BadgeVariant.Neutral}>Accounts</Badge>}
        action={
          <div className="header-action-row">
            {(accounts.data ?? []).length > 1 ? (
              <Select
                label={t("billing.account")}
                value={accountId}
                onValueChange={(value) => {
                  if (value) setSelectedAccountId(value);
                }}
              >
                {accounts.data!.map((acct) => (
                  <SelectOption
                    key={acct.billingAccountId}
                    value={acct.billingAccountId}
                  >
                    {acct.name}
                  </SelectOption>
                ))}
              </Select>
            ) : null}
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => setCreateAccountOpen(true)}
            >
              + {t("billing.newAccount")}
            </Button>
            {accountId ? (
              <Button onClick={() => setTopUpOpen(true)} disabled={!subActive}>
                + {t("billing.topUp")}
              </Button>
            ) : null}
          </div>
        }
      />

      <Tabs
        value={tab}
        onValueChange={(value) => {
          if (value) setTab(value as BillingTab);
        }}
      >
        <TabsList aria-label={t("nav.billing")}>
          <TabsTab value={BillingTab.Billing}>
            {t("billing.tab.billing")}
          </TabsTab>
          <TabsTab value={BillingTab.Account}>
            {t("billing.tab.account")}
          </TabsTab>
        </TabsList>

        <TabsPanel value={BillingTab.Billing}>
          {accounts.isError ? (
            <Failure error={accounts.error} retry={accounts.refetch} />
          ) : !accounts.data ? (
            <LoadingList rows={3} />
          ) : !activeAccount ? (
            <EmptyState
              title={t("billing.empty")}
              action={
                <Button onClick={() => setCreateAccountOpen(true)}>
                  + {t("billing.newAccount")}
                </Button>
              }
            />
          ) : (
            <div className="section-stack">
              {activePendingTopUp ? (
                <Banner
                  variant={BannerVariant.Info}
                  actions={
                    <Button
                      size={ButtonSize.Small}
                      variant={ButtonVariant.Secondary}
                      onClick={() => setTopUpOpen(true)}
                    >
                      {t("billing.topUpRetryLink")}
                    </Button>
                  }
                >
                  {t("billing.topUpPending")} (
                  {formatUsd(activePendingTopUp.amountUsdMicros, lang)})
                </Banner>
              ) : null}
              <StatGrid className="kpi-grid">
                <StatCard
                  label={t("billing.balance")}
                  value={
                    balance.data
                      ? `${formatCredits(balance.data.balanceUsdMicros, lang)} ${t("billing.creditsUnit")}`
                      : "—"
                  }
                  tone={
                    balance.data && balance.data.balanceUsdMicros > 0n
                      ? StatTone.Success
                      : StatTone.Warning
                  }
                />
                <StatCard
                  label={t("billing.subscription")}
                  value={
                    sub
                      ? SubscriptionStatus[sub.status]
                      : SubscriptionStatus[SubscriptionStatus.NONE]
                  }
                  tone={subActive ? StatTone.Success : StatTone.Default}
                />
                <StatCard
                  label={t("billing.monthlyPrice")}
                  value={
                    sub?.priceUsdMicros
                      ? `${formatUsd(sub.priceUsdMicros, lang)}/mo`
                      : "$10.00/mo"
                  }
                />
                <StatCard
                  label={t("billing.linkedOrgs")}
                  value={String((linkedOrgs.data ?? []).length)}
                />
              </StatGrid>

              <div className="two-col-grid">
                <SectionCard
                  title={t("billing.subscription")}
                  action={
                    <div className="header-action-row">
                      {subPending ? (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Secondary}
                          disabled={subscription.isFetching}
                          onClick={() => void subscription.refetch()}
                        >
                          {t("common.refresh")}
                        </Button>
                      ) : null}
                      {!sub ||
                      sub.status === SubscriptionStatus.NONE ||
                      sub.status === SubscriptionStatus.CANCELED ||
                      sub.status === SubscriptionStatus.PENDING ? (
                        <Button
                          size={ButtonSize.Small}
                          disabled={startSub.isPending}
                          onClick={() => startSub.mutate()}
                        >
                          {t("billing.startSub")}
                        </Button>
                      ) : sub.cancelAtPeriodEnd ? (
                        <Button
                          size={ButtonSize.Small}
                          disabled={resumeSub.isPending}
                          onClick={() => resumeSub.mutate()}
                        >
                          {t("billing.resumeSub")}
                        </Button>
                      ) : (
                        <Button
                          size={ButtonSize.Small}
                          variant={ButtonVariant.Danger}
                          disabled={cancelSub.isPending}
                          onClick={() => cancelSub.mutate()}
                        >
                          {t("billing.cancelSub")}
                        </Button>
                      )}
                    </div>
                  }
                >
                  <p className="muted section-lead">
                    {t("billing.subscriptionHelp")}
                  </p>
                  {sub?.currentPeriodEnd ? (
                    <div className="inspector-kv">
                      <span>{t("billing.periodEnd")}</span>
                      <span>{formatTimestamp(sub.currentPeriodEnd, lang)}</span>
                    </div>
                  ) : null}
                </SectionCard>

                <SectionCard title={t("billing.autoTopUp")}>
                  {autoTopUp.isError || alerts.isError ? (
                    <Failure
                      error={autoTopUp.error ?? alerts.error}
                      retry={() => {
                        void autoTopUp.refetch();
                        void alerts.refetch();
                      }}
                    />
                  ) : (
                    <div className="form">
                      <Switch
                        checked={autoEnabled}
                        onCheckedChange={setAutoEnabled}
                        label={t("billing.enableAutoTopUp")}
                      />
                      <div className="field-row">
                        <NumberInput
                          label={t("billing.thresholdCredits")}
                          locale={lang}
                          value={thresholdCredits}
                          onValueChange={setThresholdCredits}
                          min={thresholdMin}
                          step={CREDIT_INPUT_STEP}
                          error={
                            thresholdCredits !== null &&
                            thresholdCredits % CREDIT_INPUT_STEP !== 0
                              ? t("billing.creditIncrementError")
                              : undefined
                          }
                        />
                        <NumberInput
                          label={t("billing.topUpAmountCredits")}
                          locale={lang}
                          value={topUpAmountCredits}
                          onValueChange={setTopUpAmountCredits}
                          min={amountMin}
                          max={amountMax}
                          step={CREDIT_INPUT_STEP}
                          description={
                            topUpAmountCredits !== null &&
                            topUpAmountCredits > 0 &&
                            topUpAmountCredits % CREDIT_INPUT_STEP === 0
                              ? formatUsd(
                                  creditsToMicros(topUpAmountCredits),
                                  lang,
                                )
                              : undefined
                          }
                          error={
                            topUpAmountCredits !== null &&
                            topUpAmountCredits % CREDIT_INPUT_STEP !== 0
                              ? t("billing.creditIncrementError")
                              : undefined
                          }
                        />
                      </div>
                      <div className="field-row">
                        <NumberInput
                          label={t("billing.monthlyCapCredits")}
                          locale={lang}
                          value={monthlyCapCredits}
                          onValueChange={setMonthlyCapCredits}
                          min={capMin}
                          step={CREDIT_INPUT_STEP}
                          error={
                            monthlyCapCredits !== null &&
                            monthlyCapCredits % CREDIT_INPUT_STEP !== 0
                              ? t("billing.creditIncrementError")
                              : undefined
                          }
                        />
                        <NumberInput
                          label={t("billing.alertThresholdCredits")}
                          locale={lang}
                          value={alertThresholdCredits}
                          onValueChange={setAlertThresholdCredits}
                          min={0}
                          step={CREDIT_INPUT_STEP}
                          error={
                            alertThresholdCredits !== null &&
                            alertThresholdCredits % CREDIT_INPUT_STEP !== 0
                              ? t("billing.creditIncrementError")
                              : undefined
                          }
                        />
                      </div>
                      <div className="form-actions">
                        <Button
                          size={ButtonSize.Small}
                          disabled={
                            !billingSettingsReady ||
                            !creditInputsValid ||
                            saveAutoTopUp.isPending
                          }
                          onClick={() => {
                            if (!billingSettingsReady) return;
                            saveAutoTopUp.mutate();
                          }}
                        >
                          {t("common.save")}
                        </Button>
                      </div>
                    </div>
                  )}
                </SectionCard>
              </div>

              <div className="two-col-grid">
                <SectionCard
                  title={t("billing.ledger")}
                  count={ledger.data?.length}
                >
                  {!ledger.data ? (
                    <LoadingList rows={3} />
                  ) : ledger.data.length === 0 ? (
                    <EmptyState title={t("billing.noLedger")} />
                  ) : (
                    <ul className="list">
                      {ledger.data.slice(0, 20).map((entry) => (
                        <li key={entry.ledgerEntryId} className="list-row">
                          <div className="list-main">
                            <span className="list-title">
                              {LedgerEntryKind[entry.kind]}
                              {entry.meter ? ` · ${entry.meter}` : ""}
                            </span>
                            <span className="list-sub">
                              {formatTimestamp(entry.createTime, lang)}
                            </span>
                          </div>
                          <Badge
                            variant={
                              entry.amountUsdMicros >= 0n
                                ? BadgeVariant.Success
                                : BadgeVariant.Neutral
                            }
                          >
                            {entry.amountUsdMicros >= 0n ? "+" : ""}
                            {formatCredits(entry.amountUsdMicros, lang)}{" "}
                            {t("billing.creditsUnit")}
                          </Badge>
                        </li>
                      ))}
                    </ul>
                  )}
                </SectionCard>

                <SectionCard
                  title={t("billing.invoices")}
                  count={invoices.data?.length}
                >
                  {!invoices.data ? (
                    <LoadingList rows={2} />
                  ) : invoices.data.length === 0 ? (
                    <EmptyState title={t("billing.noInvoices")} />
                  ) : (
                    <ul className="list">
                      {invoices.data.map((inv) => (
                        <li key={inv.paddleTransactionId} className="list-row">
                          <div className="list-main">
                            <span className="list-title">
                              {formatUsd(inv.amountUsdMicros, lang)} ·{" "}
                              {LedgerEntryKind[inv.kind]}
                            </span>
                            <span className="list-sub">
                              {formatTimestamp(inv.createTime, lang)}
                            </span>
                          </div>
                          <Button
                            size={ButtonSize.Small}
                            variant={ButtonVariant.Secondary}
                            onClick={() =>
                              openInvoice.mutate(inv.paddleTransactionId)
                            }
                          >
                            PDF
                          </Button>
                        </li>
                      ))}
                    </ul>
                  )}
                </SectionCard>
              </div>

              {(linkedOrgs.data ?? []).length > 0 ? (
                <SectionCard
                  title={t("billing.linkedOrgs")}
                  count={linkedOrgs.data?.length}
                >
                  <ul className="list">
                    {linkedOrgs.data!.map((org) => (
                      <li
                        key={`${org.service}-${org.organizationId}`}
                        className="list-row"
                      >
                        <div className="list-main">
                          <span className="list-title">
                            {org.organizationName || org.organizationId}
                          </span>
                          <span className="list-sub">
                            {ServiceId[org.service]}
                          </span>
                        </div>
                        <Badge
                          variant={
                            org.status?.status === BillingStatus.ALLOWED
                              ? BadgeVariant.Success
                              : BadgeVariant.Warning
                          }
                        >
                          {
                            BillingStatus[
                              org.status?.status ?? BillingStatus.UNSPECIFIED
                            ]
                          }
                        </Badge>
                      </li>
                    ))}
                  </ul>
                </SectionCard>
              ) : null}
            </div>
          )}
        </TabsPanel>

        <TabsPanel value={BillingTab.Account}>
          <div className="two-col-grid">
            <SectionCard title={t("billing.profile")}>
              {profile.isError ? (
                <Failure error={profile.error} retry={profile.refetch} />
              ) : (
                <div className="form">
                  <TextField
                    label={t("billing.displayName")}
                    value={displayName}
                    onValueChange={setDisplayName}
                  />
                  <TextField
                    label={t("billing.username")}
                    value={username}
                    onValueChange={setUsername}
                  />
                  {profile.data?.primaryEmail ? (
                    <div className="inspector-kv">
                      <span>{t("admin.email")}</span>
                      <span>{profile.data.primaryEmail}</span>
                    </div>
                  ) : null}
                  <div className="form-actions">
                    <Button
                      disabled={
                        !profileReady ||
                        !displayName.trim() ||
                        saveProfile.isPending
                      }
                      onClick={() => {
                        if (!profileReady) return;
                        saveProfile.mutate();
                      }}
                    >
                      {t("common.save")}
                    </Button>
                  </div>
                </div>
              )}
            </SectionCard>

            <div className="section-stack">
              <SectionCard title={t("billing.notifications")}>
                {preferences.isError ? (
                  <Failure
                    error={preferences.error}
                    retry={preferences.refetch}
                  />
                ) : (
                  <div className="form">
                    <Switch
                      checked={billingNotices}
                      onCheckedChange={setBillingNotices}
                      label={t("billing.billingNotices")}
                    />
                    <Switch
                      checked={productUpdates}
                      onCheckedChange={setProductUpdates}
                      label={t("billing.productUpdates")}
                    />
                    <div className="form-actions">
                      <Button
                        size={ButtonSize.Small}
                        disabled={
                          !preferencesReady || savePreferences.isPending
                        }
                        onClick={() => {
                          if (!preferencesReady) return;
                          savePreferences.mutate();
                        }}
                      >
                        {t("common.save")}
                      </Button>
                    </div>
                  </div>
                )}
              </SectionCard>

              <SectionCard title={t("billing.dataAndDeletion")}>
                <div className="form">
                  <div className="header-action-row">
                    <Button
                      variant={ButtonVariant.Secondary}
                      disabled={requestExport.isPending}
                      onClick={() => requestExport.mutate()}
                    >
                      {t("billing.requestExport")}
                    </Button>
                    <Button
                      variant={ButtonVariant.Danger}
                      disabled={!deletionStatus.data?.canDelete}
                      onClick={() => setDeleteAccountOpen(true)}
                    >
                      {t("billing.deleteAccount")}
                    </Button>
                  </div>
                  {deletionStatus.data &&
                  deletionStatus.data.blockingBillingAccounts.length > 0 ? (
                    <Banner variant={BannerVariant.Warning}>
                      {t("billing.deletionBlocked")}
                    </Banner>
                  ) : null}
                </div>
              </SectionCard>
            </div>
          </div>
        </TabsPanel>
      </Tabs>

      <CreateBillingAccountDialog
        open={createAccountOpen}
        onOpenChange={setCreateAccountOpen}
        api={billingAccountsApi}
        onCreated={(id) => {
          setSelectedAccountId(id);
          void accounts.refetch();
        }}
      />

      {accountId ? (
        <TopUpDialog
          open={topUpOpen}
          onOpenChange={setTopUpOpen}
          creditApi={creditApi}
          billingAccountId={accountId}
          topUpIds={topUpIds}
          pendingAttempt={activePendingTopUp}
          onPending={(attempt) =>
            setPendingTopUps((prev) => ({
              ...prev,
              [attempt.billingAccountId]: attempt,
            }))
          }
          onClearPending={() =>
            setPendingTopUps((prev) => {
              if (!prev[accountId]) return prev;
              const next = { ...prev };
              delete next[accountId];
              return next;
            })
          }
          onCompleted={() => {
            void balance.refetch();
            void ledger.refetch();
          }}
        />
      ) : null}

      <AlertDialog open={deleteAccountOpen} onOpenChange={setDeleteAccountOpen}>
        <AlertDialogContent>
          <AlertDialogTitle>{t("billing.deleteAccountTitle")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("billing.deleteAccountDescription")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("common.cancel")}
            </AlertDialogClose>
            <Button
              variant={ButtonVariant.Danger}
              disabled={deleteAccount.isPending}
              onClick={() => deleteAccount.mutate()}
            >
              {t("billing.deleteAccount")}
            </Button>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function CreateBillingAccountDialog({
  open,
  onOpenChange,
  api,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  api: ReturnType<typeof createClient<typeof BillingAccountService>>;
  onCreated: (id: string) => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");

  const create = useMutation({
    mutationFn: () => api.createBillingAccount({ name: name.trim() }),
    onSuccess: (res) => {
      setName("");
      onOpenChange(false);
      toast.success(t("billing.accountCreated"));
      if (res.billingAccount?.billingAccountId) {
        onCreated(res.billingAccount.billingAccountId);
      }
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("billing.newAccount")}</DialogTitle>
        <DialogDescription>{t("billing.newAccountHelp")}</DialogDescription>
        <TextField
          label={t("billing.accountName")}
          value={name}
          onValueChange={setName}
          placeholder="Core Engineering"
        />
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          <Button
            disabled={!name.trim() || create.isPending}
            onClick={() => create.mutate()}
          >
            {t("common.create")}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}

function TopUpDialog({
  open,
  onOpenChange,
  creditApi,
  billingAccountId,
  topUpIds,
  pendingAttempt,
  onPending,
  onClearPending,
  onCompleted,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  creditApi: ReturnType<typeof createClient<typeof CreditService>>;
  billingAccountId: string;
  topUpIds: ReturnType<typeof useRequestIds>;
  pendingAttempt: PendingTopUpAttempt | undefined;
  onPending: (attempt: PendingTopUpAttempt) => void;
  onClearPending: () => void;
  onCompleted: () => void;
}) {
  const { t, lang } = useI18n();
  const [amountUsd, setAmountUsd] = useState<number | null>(50);
  const micros = pendingAttempt
    ? pendingAttempt.amountUsdMicros
    : usdToMicros(amountUsd ?? 25);

  const charge = useMutation({
    mutationFn: async () => {
      const inputKey =
        pendingAttempt?.inputKey ?? `${billingAccountId}:${micros.toString()}`;
      const idempotencyKey =
        pendingAttempt?.idempotencyKey ?? topUpIds.forInput(inputKey);
      const amountUsdMicros = pendingAttempt?.amountUsdMicros ?? micros;
      const res = await creditApi.createTopUp({
        billingAccountId,
        idempotencyKey,
        amountUsdMicros,
      });
      if (!res.paymentUrl) {
        topUpIds.done(inputKey);
      }
      return { res, inputKey, idempotencyKey, amountUsdMicros };
    },
    onSuccess: async ({ res, inputKey, idempotencyKey, amountUsdMicros }) => {
      if (res.paymentUrl) {
        onPending({
          billingAccountId,
          amountUsdMicros,
          idempotencyKey,
          inputKey,
          paymentUrl: res.paymentUrl,
        });
        await openExternalUrl(res.paymentUrl);
      } else {
        onClearPending();
        onOpenChange(false);
        toast.success(t("billing.topUpStarted"));
      }
      onCompleted();
    },
    onError: () => toast.error(t("error.internal")),
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogTitle>{t("billing.topUp")}</DialogTitle>
        <DialogDescription>{t("billing.topUpHelp")}</DialogDescription>
        <div className="form">
          {pendingAttempt ? (
            <Banner variant={BannerVariant.Info}>
              {t("billing.topUpPending")}
            </Banner>
          ) : null}
          <NumberInput
            label={t("billing.topUpAmountUsd")}
            value={
              pendingAttempt
                ? Number(pendingAttempt.amountUsdMicros / 1_000_000n)
                : amountUsd
            }
            onValueChange={setAmountUsd}
            disabled={Boolean(pendingAttempt)}
            min={25}
            max={10000}
          />
          <div className="callout">
            <span className="callout-label">
              {t("billing.creditsReceived")}
            </span>
            <span>
              {formatCredits(micros, lang)} {t("billing.creditsUnit")}
            </span>
          </div>
        </div>
        <DialogActions>
          <DialogClose variant={ButtonVariant.Secondary}>
            {t("common.cancel")}
          </DialogClose>
          {pendingAttempt ? (
            <Button
              variant={ButtonVariant.Secondary}
              disabled={charge.isPending}
              onClick={() => {
                topUpIds.done(pendingAttempt.inputKey);
                onClearPending();
              }}
            >
              {t("billing.topUpClearPending")}
            </Button>
          ) : null}
          <Button
            disabled={
              (!pendingAttempt && (!amountUsd || amountUsd < 25)) ||
              charge.isPending
            }
            onClick={() => charge.mutate()}
          >
            {pendingAttempt
              ? t("billing.topUpRetryLink")
              : `${t("billing.topUp")} (${formatUsd(micros, lang)})`}
          </Button>
        </DialogActions>
      </DialogContent>
    </Dialog>
  );
}
