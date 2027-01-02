// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type ConnectQueryKey,
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type QueryKey,
  useMutationState,
  useQuery as useTanStackQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonVariant } from "delino-ui/button";
import { Switch } from "delino-ui/switch";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  type FormEvent,
  type ReactNode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { billingAccountLabel } from "../../account-names.ts";
import { invalidateServices, refreshBillingAccounts } from "../../api.ts";
import { useBillingAccount } from "../../components/shell.tsx";
import {
  ConfirmDialog,
  Detail,
  ErrorNotice,
  RefetchNotice,
  Loading,
} from "../../components/ui.tsx";
import { useCurrentUtcMonth } from "../../current-utc-month.ts";
import {
  type AutoTopUpErrors,
  type AutoTopUpField,
  type AutoTopUpInput,
  type AutoTopUpValues,
  AMOUNT_INPUT_EXAMPLE_USD_MICROS,
  AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS,
  AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS,
  checkAccountName,
  checkAlertThreshold,
  checkAutoTopUp,
  DEFAULT_ALERT_THRESHOLD_USD_MICROS,
  MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS,
  TOP_UP_MAX_USD_MICROS,
} from "../../forms.ts";
import {
  errorMessage,
  type UtcMonth,
  formatCount,
  utcMonthOf,
} from "../../format.ts";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  type AlertSettings,
  type AutoTopUpSettings,
  CreditService,
} from "@delino/accounts-protos/v1/credit_pb";
import { BillingUsageService } from "@delino/accounts-protos/v1/usage_pb";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  DELETION_DEBT_LIMIT_MICROS,
  formatCredits,
  paymentHint,
  toAmountInput,
  withAmountInputGuidance,
} from "../../money.ts";
import { can, Permission } from "../../roles.ts";
import { parseRoute, RouteId, routePath, useRouter } from "../../router.tsx";
import { sameBillingAccountId } from "../../uuid.ts";

const autoTopUpMutationKey = ["accounts", "updateAutoTopUpSettings"] as const;
const updateNameMutationKey = ["accounts", "updateBillingAccountName"] as const;

/**
 * Keeps a focused Settings field fully visible when a background refresh adds
 * notices above it and pushes it below a compact viewport.
 */
function useKeepFocusedFieldVisible() {
  const sectionRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const section = sectionRef.current;
    if (section === null || typeof ResizeObserver === "undefined") return;
    // Observe the page column as well, because the billing account refresh
    // notice is above this section instead of inside it.
    const pageColumn = section.closest("main") ?? section;
    let observedHeight = pageColumn.getBoundingClientRect().height;
    let visible = false;
    const focusedField = () => {
      const active = document.activeElement;
      if (
        active instanceof HTMLElement &&
        (active instanceof HTMLInputElement ||
          active instanceof HTMLTextAreaElement ||
          active instanceof HTMLSelectElement) &&
        section.contains(active)
      ) {
        return active;
      }
      return null;
    };
    const isFullyVisible = (field: HTMLElement) => {
      const rect = field.getBoundingClientRect();
      return rect.top >= 0 && rect.bottom <= window.innerHeight;
    };
    const remember = () => {
      const field = focusedField();
      visible = field !== null && isFullyVisible(field);
    };
    const observer = new ResizeObserver(() => {
      observedHeight = pageColumn.getBoundingClientRect().height;
      const field = focusedField();
      if (field === null) return;
      if (visible && !isFullyVisible(field)) {
        field.scrollIntoView?.({ block: "nearest" });
        // A fractional layout position can leave the border past the viewport.
        const rect = field.getBoundingClientRect();
        if (rect.bottom > window.innerHeight) {
          window.scrollBy?.(0, Math.ceil(rect.bottom - window.innerHeight));
        } else if (rect.top < 0) {
          window.scrollBy?.(0, -Math.ceil(-rect.top));
        }
      }
      visible = isFullyVisible(field);
    });
    // A layout shift can fire a scroll event before ResizeObserver reports the
    // size change. Ignore that scroll so it cannot hide the field's previous
    // position before the observer reveals the field again.
    const onScroll = () => {
      if (pageColumn.getBoundingClientRect().height !== observedHeight) return;
      remember();
    };
    observer.observe(pageColumn);
    section.addEventListener("focusin", remember);
    section.addEventListener("input", remember);
    window.addEventListener("scroll", onScroll, { passive: true });
    window.addEventListener("resize", remember);
    remember();
    return () => {
      observer.disconnect();
      section.removeEventListener("focusin", remember);
      section.removeEventListener("input", remember);
      window.removeEventListener("scroll", onScroll);
      window.removeEventListener("resize", remember);
    };
  }, []);
  return sectionRef;
}

/** The settings tab: name, automatic top-up, alerts and deletion. */
export function SettingsSection() {
  const { role } = useBillingAccount();
  const sectionRef = useKeepFocusedFieldVisible();
  return (
    <div ref={sectionRef} className="stack">
      <NameSettings />
      <AutoTopUpSection />
      <AlertSection />
      {can(role, Permission.DeleteAccount) ? <DeleteSection /> : null}
    </div>
  );
}

/** The last control before Save that can take keyboard focus. */
function lastFormControlBeforeSave(
  form: HTMLFormElement,
  save: HTMLButtonElement | null,
): HTMLElement | null {
  let target: HTMLElement | null = null;
  const controls = form.querySelectorAll<HTMLElement>(
    "button, a[href], input, select, textarea, [tabindex]",
  );
  for (const control of controls) {
    if (control === save) continue;
    if (control.matches('[type="hidden"]')) continue;
    if (control.tabIndex < 0) continue;
    if (control.matches(":disabled")) continue;
    if (control.getAttribute("aria-hidden") === "true") continue;
    if (control.closest("[inert], [hidden]") !== null) continue;
    target = control;
  }
  return target;
}

/** A settings form; read-only for roles that may not change it. */
function SettingsForm({
  title,
  id,
  description,
  notice,
  editable,
  pending: pendingOutside = false,
  onSubmit,
  children,
}: {
  title: string;
  id: string;
  description?: ReactNode;
  /** A retryable notice above the form, such as a failed refresh. */
  notice?: ReactNode;
  editable: boolean;
  pending?: boolean;
  onSubmit: () => Promise<unknown>;
  children: ReactNode;
}) {
  const [error, setError] = useState<unknown>();
  const [pending, setPending] = useState(false);
  const busy = pending || pendingOutside;
  const formRef = useRef<HTMLFormElement>(null);
  // Disabling Save during a submission drops focus to the page body in a
  // browser. After a failed save, return it to the form unless the user moved
  // focus to another control meanwhile.
  const restoreFocus = useRef(false);
  const { t } = useI18n();
  useLayoutEffect(() => {
    if (busy || error === undefined || !restoreFocus.current) return;
    restoreFocus.current = false;
    const form = formRef.current;
    if (form === null) return;
    const save = form.querySelector<HTMLButtonElement>('button[type="submit"]');
    const active = document.activeElement;
    const focusLost =
      active === null ||
      active === document.body ||
      active === document.documentElement ||
      !active.isConnected ||
      active === save ||
      (active instanceof HTMLElement && active.matches(":disabled"));
    if (!focusLost) return;
    lastFormControlBeforeSave(form, save)?.focus({ preventScroll: true });
  }, [busy, error]);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    const form = formRef.current;
    const active = document.activeElement;
    restoreFocus.current =
      form !== null &&
      active !== null &&
      form.contains(active) &&
      !(active instanceof HTMLElement && active.matches(":disabled"));
    setPending(true);
    setError(undefined);
    try {
      await onSubmit();
      restoreFocus.current = false;
      const invalidField = formRef.current?.querySelector<HTMLElement>(
        '[aria-invalid="true"]',
      );
      if (invalidField) {
        invalidField.scrollIntoView?.({ block: "center" });
        invalidField.focus({ preventScroll: true });
      }
    } catch (e) {
      setError(e);
    } finally {
      setPending(false);
    }
  };
  return (
    <section className="section" aria-labelledby={id}>
      <h2 id={id}>{title}</h2>
      {description ? <p className="muted">{description}</p> : null}
      {notice}
      <form
        ref={formRef}
        className="form"
        onSubmit={submit}
        noValidate
        aria-labelledby={id}
      >
        {children}
        {editable && error !== undefined ? <ErrorNotice error={error} /> : null}
        {editable ? (
          <div className="actions">
            <Button
              id={`${id}-save`}
              type="submit"
              disabled={busy}
              aria-labelledby={`${id}-save ${id}`}
            >
              {t("common.save")}
            </Button>
          </div>
        ) : (
          <p className="muted">{t("settings.readOnly")}</p>
        )}
      </form>
    </section>
  );
}

function NameSettings() {
  const { billingAccountId, name, role, queryKey, readVersion } =
    useBillingAccount();
  const queryClient = useQueryClient();
  const mutationKey = [...updateNameMutationKey, billingAccountId];
  const update = useMutation(
    BillingAccountService.method.updateBillingAccount,
    {
      mutationKey,
    },
  );
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { t } = i18n;
  const [draft, setDraft] = useState<{ value: string }>();
  const [savedName, setSavedName] = useState<{
    value: string;
    readVersion: number;
  }>();
  const [saving, setSaving] = useState(false);
  const [invalidSubmission, setInvalidSubmission] = useState<string>();
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  // The update outlives this section when the user leaves Settings or changes
  // accounts, so its pending state is held for its billing account outside
  // component state.
  const pendingSaves = useMutationState({
    filters: { mutationKey, exact: true, status: "pending" },
    select: (mutation) => mutation.state.status,
  });
  const savePending =
    pendingSaves.length > 0 ||
    queryClient.isMutating({ mutationKey, exact: true }) > 0;
  const editable = can(role, Permission.ManageMembers);
  const awaitingRead =
    savedName !== undefined && readVersion <= savedName.readVersion;
  if (savedName !== undefined && !awaitingRead) {
    setSavedName(undefined);
  }
  const savedValue = awaitingRead ? savedName.value : name;
  // A caller who lost the editor role sees the saved name, not the unsaved
  // draft. The draft stays in state, so an editor who regains the role finds
  // the unsaved input again.
  const value = editable ? (draft?.value ?? savedValue) : savedValue;
  const validation =
    !editable || invalidSubmission === undefined
      ? undefined
      : checkAccountName(invalidSubmission, i18n);
  return (
    <SettingsForm
      title={t("settings.name.title")}
      id="name-title"
      editable={editable}
      pending={savePending}
      onSubmit={async () => {
        const checked = checkAccountName(value);
        if (!checked.ok) {
          setInvalidSubmission(value);
          return;
        }
        setInvalidSubmission(undefined);
        setSaving(true);
        const accountAtSubmit = billingAccountLabel({ billingAccountId, name });
        try {
          const saved = await update.mutateAsync({
            billingAccountId,
            name: checked.value,
          });
          // Snapshot the cache after the mutation, before invalidation replaces
          // any in-flight read. A failed read does not advance the count.
          setSavedName({
            value: checked.value,
            readVersion:
              queryClient.getQueryState(queryKey)?.dataUpdateCount ??
              readVersion,
          });
          // Each edit creates a new draft, even if the user types the same text.
          setDraft((latest) => (latest === draft ? undefined : latest));
          // Replace a pending first billing account list read so a response
          // from before the save cannot show the old name in the switcher or
          // the billing account list.
          await refreshBillingAccounts(queryClient, BillingAccountService);
          toast.success(
            currentI18n.current.t("settings.name.saved", {
              account: billingAccountLabel({
                billingAccountId,
                name: saved.billingAccount?.name ?? checked.value,
              }),
            }),
          );
        } catch (error) {
          if (!mounted.current) {
            toast.error(
              currentI18n.current.t("settings.name.saveFailed", {
                account: accountAtSubmit,
              }),
              { description: errorMessage(error, currentI18n.current) },
            );
          }
          throw error;
        } finally {
          setSaving(false);
        }
      }}
    >
      <TextField
        label={t("settings.name.label")}
        value={value}
        onChange={(event) => {
          const value = event.target.value;
          // During a save or its refresh, matching the fetched name can
          // still be a new edit because the fetched name may be stale.
          setDraft(
            !saving && !awaitingRead && value === name ? undefined : { value },
          );
        }}
        error={validation?.ok === false ? validation.error : undefined}
        disabled={!editable}
        autoComplete="off"
      />
    </SettingsForm>
  );
}

interface AutoTopUpSettingsData {
  requestedMonth: UtcMonth;
  settings: AutoTopUpSettings;
}

function AutoTopUpSection() {
  const { billingAccountId } = useBillingAccount();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const { queryKey, queryFn } = createQueryOptions(
    CreditService.method.getAutoTopUpSettings,
    { billingAccountId },
    { transport },
  );
  const currentMonth = useCurrentUtcMonth();
  const previousMonth = useRef(currentMonth);
  const settings = useTanStackQuery({
    queryKey,
    queryFn: async (context): Promise<AutoTopUpSettingsData> => {
      // A read that finishes after midnight can still contain last month's usage.
      const requestedMonth = utcMonthOf(new Date());
      const response = await queryFn(context);
      const responseSettings = response.settings;
      if (responseSettings === undefined) {
        throw new ConnectError(
          "GetAutoTopUpSettings response is missing the settings",
          Code.Internal,
        );
      }
      return { requestedMonth, settings: responseSettings };
    },
    refetchOnMount: ({ state }) => {
      const requestedMonth = state.data?.requestedMonth;
      if (
        requestedMonth &&
        (requestedMonth.year !== currentMonth.year ||
          requestedMonth.month !== currentMonth.month)
      ) {
        return "always";
      }
      return true;
    },
  });
  const { refetch } = settings;
  const { t } = useI18n();

  useEffect(() => {
    if (previousMonth.current === currentMonth) return;
    previousMonth.current = currentMonth;
    // Refetch replaces a pending refresh but would reuse a pending first read.
    if (queryClient.getQueryData(queryKey) === undefined) {
      void queryClient.cancelQueries({ queryKey, exact: true });
    }
    void refetch();
  }, [currentMonth, queryClient, queryKey, refetch]);

  return settings.isPending ? (
    <section className="section" aria-label={t("autoTopUp.title")}>
      <Loading label={t("autoTopUp.loading")} />
    </section>
  ) : settings.isLoadingError ? (
    <section className="section" aria-label={t("autoTopUp.title")}>
      <ErrorNotice
        error={settings.error}
        title={t("autoTopUp.loadFailed")}
        retryLabel={t("autoTopUp.retry")}
        onRetry={() => refetch()}
      />
    </section>
  ) : (
    // The notice stays inside the named section, above the form, so a failed
    // refetch does not remount the form and discard its draft.
    <AutoTopUpForm
      queryKey={queryKey}
      settings={settings.data.settings}
      notice={
        <RefetchNotice
          error={settings.isRefetchError ? settings.error : undefined}
          title={t("autoTopUp.refreshFailed")}
          retryLabel={t("autoTopUp.retry")}
          onRetry={() => refetch()}
        />
      }
    />
  );
}

/** Compares saved settings without the read-only counters. */
function autoTopUpSettingsKey(settings: AutoTopUpValues): string {
  return [
    settings.enabled,
    settings.thresholdUsdMicros,
    settings.amountUsdMicros,
    settings.monthlyCapUsdMicros,
  ].join("|");
}

/** The input text of a saved amount; zero shows as an empty field. */
function amountText(micros: bigint | undefined): string {
  return micros === undefined || micros === 0n ? "" : toAmountInput(micros);
}

function autoTopUpDraft(settings: AutoTopUpValues): AutoTopUpInput {
  return {
    enabled: settings.enabled,
    threshold: amountText(settings.thresholdUsdMicros),
    amount: amountText(settings.amountUsdMicros),
    monthlyCap: amountText(settings.monthlyCapUsdMicros),
  };
}

interface AutoTopUpFormState {
  settingsKey: string;
  saveConfirmation?: { key: string; awaitingResponse: boolean };
  draft: AutoTopUpInput;
  draftHasEdits: boolean;
}

function AutoTopUpForm({
  queryKey,
  settings,
  notice,
}: {
  queryKey: QueryKey;
  settings: AutoTopUpSettings;
  notice?: ReactNode;
}) {
  const { billingAccountId, role } = useBillingAccount();
  const queryClient = useQueryClient();
  const mutationKey = [...autoTopUpMutationKey, billingAccountId];
  const update = useMutation(CreditService.method.updateAutoTopUpSettings, {
    mutationKey,
    onSuccess: (response) => {
      const savedSettings = response.settings;
      if (savedSettings === undefined) return;
      // The response holds the confirmed settings and read-only counters.
      // Store them before a failed follow-up read can keep the values from
      // before the save in a read-only view.
      queryClient.setQueryData<AutoTopUpSettingsData>(queryKey, (previous) =>
        previous === undefined
          ? previous
          : { ...previous, settings: savedSettings },
      );
    },
  });
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { lang, t } = i18n;
  const editable = can(role, Permission.ManagePayments);
  // The save outlives this section when the user changes sections, so its
  // pending state is held for the billing account outside component state.
  const pendingSaves = useMutationState({
    filters: { mutationKey, exact: true, status: "pending" },
    select: (mutation) => mutation.state.status,
  });
  const savePending =
    pendingSaves.length > 0 ||
    queryClient.isMutating({ mutationKey, exact: true }) > 0;
  const settingsKey = autoTopUpSettingsKey(settings);
  const [form, setForm] = useState<AutoTopUpFormState>(() => ({
    settingsKey,
    draft: autoTopUpDraft(settings),
    draftHasEdits: false,
  }));
  const [invalidSubmission, setInvalidSubmission] = useState<AutoTopUpInput>();
  if (form.settingsKey !== settingsKey) {
    const confirmsSave = settingsKey === form.saveConfirmation?.key;
    const preserveEdits = confirmsSave && form.draftHasEdits;
    setForm({
      settingsKey,
      // Keep identifying reads of the submission until its response arrives.
      saveConfirmation: form.saveConfirmation?.awaitingResponse
        ? form.saveConfirmation
        : undefined,
      draft: preserveEdits ? form.draft : autoTopUpDraft(settings),
      draftHasEdits: preserveEdits,
    });
    if (!confirmsSave) setInvalidSubmission(undefined);
  }
  // A caller who lost the editor role sees the saved settings, not the unsaved
  // draft. The draft stays in state, so an editor who regains the role finds
  // the unsaved input again.
  const draft = editable ? form.draft : autoTopUpDraft(settings);
  const editDraft = (edit: Partial<AutoTopUpInput>) => {
    setForm((current) => ({
      ...current,
      draft: { ...current.draft, ...edit },
      draftHasEdits: true,
    }));
  };

  const errors: AutoTopUpErrors = {};
  if (editable && invalidSubmission !== undefined) {
    // Only a field that the last Save rejected can show an error. Its message
    // follows the current draft, so a corrected value clears it.
    const submitted = checkAutoTopUp(invalidSubmission);
    const current = checkAutoTopUp(draft, i18n);
    if (!submitted.ok && !current.ok) {
      for (const key of Object.keys(submitted.errors) as AutoTopUpField[]) {
        errors[key] = current.errors[key];
      }
    }
  }
  return (
    <SettingsForm
      title={t("autoTopUp.title")}
      id="auto-top-up-title"
      description={t("autoTopUp.description")}
      notice={notice}
      editable={editable}
      pending={savePending}
      onSubmit={async () => {
        const checked = checkAutoTopUp(draft);
        if (!checked.ok) {
          setInvalidSubmission(draft);
          return;
        }
        setInvalidSubmission(undefined);
        const pendingConfirmation = {
          key: autoTopUpSettingsKey(checked.value),
          awaitingResponse: true,
        };
        setForm((current) => ({
          ...current,
          saveConfirmation: pendingConfirmation,
        }));
        try {
          const saved = await update.mutateAsync({
            billingAccountId,
            settings: checked.value,
          });
          const savedSettings = saved.settings ?? checked.value;
          const savedKey = autoTopUpSettingsKey(savedSettings);
          setForm((current) => {
            // Canonicalize the submitted draft. If an independent read reset
            // it, wait for a confirming read before replacing those values.
            const draftIsSubmission = current.draft === draft;
            return {
              ...current,
              saveConfirmation:
                savedKey === current.settingsKey
                  ? undefined
                  : { key: savedKey, awaitingResponse: false },
              draft: draftIsSubmission
                ? autoTopUpDraft(savedSettings)
                : current.draft,
              draftHasEdits: !draftIsSubmission && current.draftHasEdits,
            };
          });
        } catch (error) {
          setForm((current) =>
            current.saveConfirmation === pendingConfirmation
              ? { ...current, saveConfirmation: undefined }
              : current,
          );
          throw error;
        }
        await invalidateServices(queryClient, CreditService);
        toast.success(currentI18n.current.t("autoTopUp.saved"));
      }}
    >
      <Switch
        label={t("autoTopUp.title")}
        description={
          draft.enabled
            ? undefined
            : t("autoTopUp.disabledHint", { zero: formatCredits(0n, i18n) })
        }
        checked={draft.enabled}
        onCheckedChange={(enabled) => editDraft({ enabled })}
        disabled={!editable}
      />
      <div className="settings-grid-3">
        <TextField
          label={t("autoTopUp.threshold")}
          description={withAmountInputGuidance(
            draft.enabled
              ? t("autoTopUp.thresholdHint", {
                  amount: formatCredits(
                    AUTO_TOP_UP_MIN_THRESHOLD_USD_MICROS,
                    i18n,
                  ),
                })
              : undefined,
            AMOUNT_INPUT_EXAMPLE_USD_MICROS,
            i18n,
          )}
          value={draft.threshold}
          onChange={(event) => editDraft({ threshold: event.target.value })}
          error={errors.threshold}
          disabled={!editable}
          inputMode="numeric"
          autoComplete="off"
        />
        <TextField
          label={t("autoTopUp.amount")}
          description={withAmountInputGuidance(
            draft.enabled
              ? t("autoTopUp.amountHint", {
                  min: formatCredits(AUTO_TOP_UP_MIN_AMOUNT_USD_MICROS, i18n),
                  max: formatCredits(TOP_UP_MAX_USD_MICROS, i18n),
                })
              : t("autoTopUp.taxHint"),
            AMOUNT_INPUT_EXAMPLE_USD_MICROS,
            i18n,
            paymentHint(draft.amount, i18n),
          )}
          value={draft.amount}
          onChange={(event) => editDraft({ amount: event.target.value })}
          error={errors.amount}
          disabled={!editable}
          inputMode="numeric"
          autoComplete="off"
        />
        <TextField
          label={t("autoTopUp.monthlyCap")}
          description={withAmountInputGuidance(
            draft.enabled ? t("autoTopUp.monthlyCapHint") : undefined,
            MONTHLY_CAP_INPUT_EXAMPLE_USD_MICROS,
            i18n,
          )}
          value={draft.monthlyCap}
          onChange={(event) => editDraft({ monthlyCap: event.target.value })}
          error={errors.monthlyCap}
          disabled={!editable}
          inputMode="numeric"
          autoComplete="off"
        />
      </div>
      <dl className="details">
        <Detail term={t("autoTopUp.monthlyCapUsage")}>
          {formatCredits(settings?.monthToDateUsdMicros ?? 0n, i18n)}
        </Detail>
        <Detail term={t("autoTopUp.failures")}>
          {formatCount(BigInt(settings?.consecutiveFailures ?? 0), lang)}
        </Detail>
      </dl>
    </SettingsForm>
  );
}

interface AlertSettingsData {
  settings: AlertSettings;
}

function AlertSection() {
  const { billingAccountId } = useBillingAccount();
  const transport = useTransport();
  const queryClient = useQueryClient();
  const alertQuery = createQueryOptions(
    CreditService.method.getAlertSettings,
    { billingAccountId },
    { transport },
  );
  const settings = useTanStackQuery({
    ...alertQuery,
    queryFn: async (context): Promise<AlertSettingsData> => {
      const response = await alertQuery.queryFn(context);
      const responseSettings = response.settings;
      if (responseSettings === undefined) {
        throw new ConnectError(
          "GetAlertSettings response is missing the settings",
          Code.Internal,
        );
      }
      return { settings: responseSettings };
    },
    // Observe fetch completion when the threshold and timestamp stay the same.
    notifyOnChangeProps: "all",
  });
  const { t } = useI18n();
  return settings.isPending ? (
    <section className="section" aria-label={t("alert.title")}>
      <Loading label={t("alert.loading")} />
    </section>
  ) : settings.isLoadingError ? (
    <section className="section" aria-label={t("alert.title")}>
      <ErrorNotice
        error={settings.error}
        title={t("alert.loadFailed")}
        retryLabel={t("alert.retry")}
        onRetry={() => settings.refetch()}
      />
    </section>
  ) : (
    // The notice stays inside the named section, above the form; see
    // AutoTopUpSection.
    <AlertForm
      fetchedThreshold={settings.data.settings.lowBalanceThresholdUsdMicros}
      queryKey={alertQuery.queryKey}
      readVersion={
        queryClient.getQueryState(alertQuery.queryKey)?.dataUpdateCount ?? 0
      }
      notice={
        <RefetchNotice
          error={settings.isRefetchError ? settings.error : undefined}
          title={t("alert.refreshFailed")}
          retryLabel={t("alert.retry")}
          onRetry={() => settings.refetch()}
        />
      }
    />
  );
}

function AlertForm({
  fetchedThreshold,
  queryKey,
  readVersion,
  notice,
}: {
  fetchedThreshold: bigint;
  queryKey: QueryKey;
  readVersion: number;
  notice?: ReactNode;
}) {
  const { billingAccountId, role } = useBillingAccount();
  const queryClient = useQueryClient();
  const update = useMutation(CreditService.method.updateAlertSettings, {
    onSuccess: (response) => {
      const savedSettings = response.settings;
      if (savedSettings === undefined) return;
      // The response holds the confirmed threshold. Store it before a failed
      // follow-up read or a later revisit can keep the threshold from before
      // the save.
      queryClient.setQueryData<AlertSettingsData>(queryKey, (previous) =>
        previous === undefined
          ? previous
          : { ...previous, settings: savedSettings },
      );
    },
  });
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { t } = i18n;
  const editable = can(role, Permission.ManagePayments);
  const [draft, setDraft] = useState<{ value: string }>();
  const [savedThreshold, setSavedThreshold] = useState<{
    value: bigint;
    readVersion: number;
  }>();
  const [saving, setSaving] = useState(false);
  const [invalidSubmission, setInvalidSubmission] = useState<string>();
  const awaitingRead =
    savedThreshold !== undefined && readVersion <= savedThreshold.readVersion;
  if (savedThreshold !== undefined && !awaitingRead) {
    setSavedThreshold(undefined);
  }
  const savedText = toAmountInput(
    awaitingRead ? savedThreshold.value : fetchedThreshold,
  );
  // A caller who lost the editor role sees the saved threshold, not the
  // unsaved draft. The draft stays in state, so an editor who regains the role
  // finds the unsaved input again.
  const threshold = editable ? (draft?.value ?? savedText) : savedText;
  const validation =
    !editable || invalidSubmission === undefined
      ? undefined
      : checkAlertThreshold(invalidSubmission, i18n);
  return (
    <SettingsForm
      title={t("alert.title")}
      id="alert-title"
      description={t("alert.description")}
      notice={notice}
      editable={editable}
      onSubmit={async () => {
        const checked = checkAlertThreshold(threshold);
        if (!checked.ok) {
          setInvalidSubmission(threshold);
          return;
        }
        setInvalidSubmission(undefined);
        setSaving(true);
        try {
          const saved = await update.mutateAsync({
            billingAccountId,
            settings: { lowBalanceThresholdUsdMicros: checked.value },
          });
          // Snapshot the cache version after the confirmed save before starting
          // confirmation.
          setSavedThreshold({
            value:
              saved.settings?.lowBalanceThresholdUsdMicros ?? checked.value,
            readVersion:
              queryClient.getQueryState(queryKey)?.dataUpdateCount ??
              readVersion,
          });
          // Each edit creates a separate draft, even if its text is the same.
          setDraft((latest) => (latest === draft ? undefined : latest));
          await invalidateServices(queryClient, CreditService);
          toast.success(currentI18n.current.t("alert.saved"));
        } finally {
          setSaving(false);
        }
      }}
    >
      <TextField
        label={t("alert.threshold")}
        description={withAmountInputGuidance(
          t("alert.thresholdHint", {
            min: formatCredits(0n, i18n),
            default: formatCredits(DEFAULT_ALERT_THRESHOLD_USD_MICROS, i18n),
          }),
          AMOUNT_INPUT_EXAMPLE_USD_MICROS,
          i18n,
        )}
        value={threshold}
        onChange={(event) => {
          const value = event.target.value;
          // During a save or its refresh, matching the fetched threshold can
          // still be a new edit because the fetched threshold may be stale.
          setDraft(
            !saving && !awaitingRead && value === savedText
              ? undefined
              : { value },
          );
        }}
        error={validation?.ok === false ? validation.error : undefined}
        disabled={!editable}
        inputMode="numeric"
        autoComplete="off"
      />
    </SettingsForm>
  );
}

function DeleteSection() {
  const { billingAccountId, name } = useBillingAccount();
  const { navigate } = useRouter();
  const queryClient = useQueryClient();
  const remove = useMutation(BillingAccountService.method.deleteBillingAccount);
  const [confirming, setConfirming] = useState(false);
  const i18n = useI18n();
  const { t } = i18n;
  return (
    <section className="section danger-zone" aria-labelledby="delete-title">
      <div className="danger-zone-row">
        <div className="danger-zone-copy">
          <h2 id="delete-title">{t("deleteAccount.title")}</h2>
          <p className="muted">
            {t("deleteAccount.description", {
              limit: formatCredits(DELETION_DEBT_LIMIT_MICROS, i18n),
            })}
          </p>
        </div>
        <Button
          variant={ButtonVariant.Danger}
          onClick={() => setConfirming(true)}
        >
          {t("deleteAccount.title")}
        </Button>
      </div>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        target={billingAccountId}
        title={t("deleteAccount.dialog.title", { name })}
        description={t("deleteAccount.dialog.description")}
        confirmLabel={t("deleteAccount.title")}
        onConfirm={async () => {
          await remove.mutateAsync({ billingAccountId });
          // Read the live route after the RPC. Move off this account before
          // refreshing because the caller can no longer read it.
          const route = parseRoute(window.location.pathname);
          if (
            route.id === RouteId.BillingAccount &&
            sameBillingAccountId(route.billingAccountId, billingAccountId)
          ) {
            navigate(routePath({ id: RouteId.Billing }));
          }
          // Back can revisit a cached detail under any casing of the UUID.
          // Clear those entries so a failed read cannot restore the editor.
          queryClient.removeQueries({
            queryKey: createConnectQueryKey({
              schema: BillingAccountService.method.getBillingAccount,
              cardinality: undefined,
            }),
            predicate: ({ queryKey }) => {
              const { input } = (queryKey as ConnectQueryKey)[1];
              const cachedId =
                input === "skipped" ? undefined : input?.billingAccountId;
              return (
                typeof cachedId === "string" &&
                sameBillingAccountId(cachedId, billingAccountId)
              );
            },
          });
          await Promise.all([
            refreshBillingAccounts(queryClient, BillingAccountService),
            invalidateServices(queryClient, CreditService, BillingUsageService),
          ]);
        }}
      />
    </section>
  );
}
