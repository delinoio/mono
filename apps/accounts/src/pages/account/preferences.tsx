// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  AccountAppearance,
  AccountService,
  type GetPreferencesResponse,
} from "@delino/accounts-protos/v1/account_pb";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { Switch } from "delino-ui/switch";
import { toast } from "delino-ui/toast";
import {
  type FormEvent,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { invalidateServices } from "../../api.ts";
import { useLanguageSelection } from "../../components/language-select.tsx";
import {
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { useCurrentI18n, useI18n } from "../../i18n.ts";
import {
  appearanceFromValue,
  appearanceToValue,
  applyAppearance,
  hasActiveAppearancePreview,
  previewAppearance,
  restoreSavedAppearance,
  storeSavedAppearance,
} from "../../theme.ts";

const COMMON_TIME_ZONES: readonly { value: string; label: string }[] = [
  { value: "UTC", label: "UTC (UTC+00:00)" },
  { value: "Asia/Seoul", label: "Asia/Seoul (UTC+09:00)" },
  { value: "Asia/Tokyo", label: "Asia/Tokyo (UTC+09:00)" },
  { value: "Asia/Shanghai", label: "Asia/Shanghai (UTC+08:00)" },
  { value: "America/Los_Angeles", label: "America/Los_Angeles (PT)" },
  { value: "America/New_York", label: "America/New_York (ET)" },
  { value: "Europe/London", label: "Europe/London (GMT/BST)" },
  { value: "Europe/Berlin", label: "Europe/Berlin (CET/CEST)" },
  { value: "America/Sao_Paulo", label: "America/Sao_Paulo (BRT)" },
];

export function PreferencesSection() {
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { applySavedLanguage } = useLanguageSelection();
  const { lang, locales, setLanguage, t } = i18n;

  const query = useQuery(AccountService.method.getPreferences, {});
  const transport = useTransport();
  const update = useMutation(AccountService.method.updatePreferences, {
    // The response holds the confirmed preferences. Store them before the page
    // drops the draft, so a failed confirmation read cannot bring back the
    // values from before the save.
    onSuccess: (response) => {
      queryClient.setQueryData(
        createConnectQueryKey({
          schema: AccountService.method.getPreferences,
          transport,
          input: {},
          cardinality: "finite",
        }),
        (previous: GetPreferencesResponse | undefined) =>
          previous === undefined || response.preferences === undefined
            ? previous
            : { ...previous, preferences: response.preferences },
      );
    },
  });
  const saved = query.data?.preferences;

  const [draft, setDraft] = useState<{
    language?: string;
    timeZone?: string;
    appearance?: AccountAppearance;
    billingNotices?: boolean;
    productUpdates?: boolean;
  }>({});
  // The draft as of the latest render, for the save that finishes after the
  // user kept editing.
  const latestDraft = useRef(draft);
  latestDraft.current = draft;
  const [saving, setSaving] = useState(false);
  const [submitError, setSubmitError] = useState<unknown>();

  // Synchronize persisted server preferences (e.g. from a fresh browser or
  // another device) with the active document theme and language provider
  // whenever a new server snapshot loads, without clobbering unsaved edits.
  const lastSyncedRef = useRef<string | undefined>(undefined);
  const initialSnapshotHandledRef = useRef(false);
  const selectedWhileInitialReadRef = useRef(false);
  useLayoutEffect(() => {
    if (i18n.pendingLanguage !== null) {
      selectedWhileInitialReadRef.current = true;
    }
  }, [i18n.pendingLanguage]);
  useEffect(() => {
    if (!saved) return;
    const syncKey = `${saved.language ?? ""}|${saved.appearance}|${saved.updateTime?.seconds ?? ""}:${saved.updateTime?.nanos ?? ""}`;
    if (lastSyncedRef.current === syncKey) return;
    lastSyncedRef.current = syncKey;
    const initialSnapshot = !initialSnapshotHandledRef.current;
    initialSnapshotHandledRef.current = true;

    if (
      saved.appearance !== undefined &&
      saved.appearance !== AccountAppearance.UNSPECIFIED
    ) {
      // An unsaved preview stays on screen, but leaving the page must restore
      // the newest saved value.
      if (draft.appearance === undefined) {
        applyAppearance(saved.appearance);
      } else {
        storeSavedAppearance(saved.appearance);
      }
    }
    if (
      draft.language === undefined &&
      !(initialSnapshot && selectedWhileInitialReadRef.current) &&
      saved.language &&
      saved.language !== currentI18n.current.lang &&
      currentI18n.current.locales.some((item) => item.lang === saved.language)
    ) {
      applySavedLanguage(saved.language);
    }
  }, [
    saved,
    draft.appearance,
    draft.language,
    currentI18n,
    applySavedLanguage,
  ]);

  // Leaving the page discards an unsaved appearance preview.
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      restoreSavedAppearance();
    };
  }, []);

  const savedLanguage = saved?.language ?? "";
  const savedTimeZone = saved?.timeZone ?? "";
  const selectedLanguage = draft.language ?? (savedLanguage || lang);
  const selectedTimeZone = draft.timeZone ?? (savedTimeZone || "UTC");
  // The controls show the effective display language and UTC when the account
  // has no saved value, but a save keeps those stored preferences empty until
  // the user chooses an explicit value.
  const submittedLanguage = draft.language ?? savedLanguage;
  const submittedTimeZone = draft.timeZone ?? savedTimeZone;
  const selectedAppearance =
    draft.appearance ??
    (saved?.appearance !== undefined &&
    saved.appearance !== AccountAppearance.UNSPECIFIED
      ? saved.appearance
      : AccountAppearance.SYSTEM);
  const billingNotices =
    draft.billingNotices ?? saved?.billingAndAccountNoticesEnabled ?? true;
  const productUpdates =
    draft.productUpdates ?? saved?.productUpdatesEnabled ?? false;

  // Keep the saved zone selectable next to the previewed one, so a selection
  // outside the common list can be undone without leaving the form.
  const extraTimeZones = [savedTimeZone, selectedTimeZone]
    .filter((value) => value !== "")
    .filter((value, index, values) => values.indexOf(value) === index)
    .filter((value) => !COMMON_TIME_ZONES.some((tz) => tz.value === value))
    .map((value) => ({ value, label: value }));
  const timeZones = [...extraTimeZones, ...COMMON_TIME_ZONES];

  const onSubmit = async (event: FormEvent) => {
    event.preventDefault();
    if (saving) return;
    setSaving(true);
    setSubmitError(undefined);
    try {
      await update.mutateAsync({
        language: submittedLanguage,
        timeZone: submittedTimeZone,
        appearance: selectedAppearance,
        billingAndAccountNoticesEnabled: billingNotices,
        productUpdatesEnabled: productUpdates,
      });
      // Fields that the user changed after the request started keep their
      // draft for the next save, and the saved value does not replace them on
      // screen. A newer Preferences visit keeps its active appearance preview
      // until it is left; otherwise the saved appearance applies now.
      const latest = mountedRef.current ? latestDraft.current : {};
      const keepAppearancePreview = mountedRef.current
        ? latest.appearance !== undefined &&
          latest.appearance !== selectedAppearance
        : hasActiveAppearancePreview();
      if (keepAppearancePreview) {
        storeSavedAppearance(selectedAppearance);
      } else {
        applyAppearance(selectedAppearance);
      }
      if (
        submittedLanguage &&
        submittedLanguage !== lang &&
        (latest.language === undefined || latest.language === submittedLanguage)
      ) {
        try {
          await setLanguage(submittedLanguage);
        } catch {
          const languageLabel =
            locales.find((locale) => locale.lang === submittedLanguage)
              ?.label ?? submittedLanguage;
          toast.error(
            currentI18n.current.t("common.languageLoadFailed", {
              language: languageLabel,
            }),
          );
        }
      }
      setDraft((current) => ({
        language:
          current.language === submittedLanguage ? undefined : current.language,
        timeZone:
          current.timeZone === submittedTimeZone ? undefined : current.timeZone,
        appearance:
          current.appearance === selectedAppearance
            ? undefined
            : current.appearance,
        billingNotices:
          current.billingNotices === billingNotices
            ? undefined
            : current.billingNotices,
        productUpdates:
          current.productUpdates === productUpdates
            ? undefined
            : current.productUpdates,
      }));
      await invalidateServices(queryClient, AccountService);
      toast.success(currentI18n.current.t("account.preferences.saved"));
    } catch (error) {
      setSubmitError(error);
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHeader
        title={t("account.preferences.title")}
        description={t("account.preferences.description")}
      />
      <RefetchNotice
        error={query.isRefetchError ? query.error : undefined}
        onRetry={() => query.refetch()}
      />
      {query.isPending ? (
        <Loading label={t("account.preferences.loading")} />
      ) : query.error && saved === undefined ? (
        <ErrorNotice error={query.error} onRetry={() => query.refetch()} />
      ) : (
        <form className="stack" onSubmit={onSubmit} noValidate>
          <section
            className="section"
            aria-labelledby="preferences-region-title"
          >
            <h2 id="preferences-region-title">
              {t("account.preferences.languageRegionTitle")}
            </h2>
            <div className="preferences-grid-2">
              <Select
                label={t("account.preferences.languageLabel")}
                description={t("account.preferences.languageHint")}
                value={selectedLanguage}
                onValueChange={(value) => {
                  if (!value) return;
                  setDraft((prev) => ({ ...prev, language: value }));
                }}
              >
                {locales.map((item) => (
                  <SelectOption
                    key={item.lang}
                    value={item.lang}
                    lang={item.lang}
                  >
                    {item.label}
                  </SelectOption>
                ))}
              </Select>

              <Select
                label={t("account.preferences.timeZoneLabel")}
                description={t("account.preferences.timeZoneHint")}
                value={selectedTimeZone}
                onValueChange={(value) => {
                  if (!value) return;
                  setDraft((prev) => ({ ...prev, timeZone: value }));
                }}
              >
                {timeZones.map((tz) => (
                  <SelectOption key={tz.value} value={tz.value}>
                    {tz.label}
                  </SelectOption>
                ))}
              </Select>
            </div>
          </section>

          <section
            className="section"
            aria-labelledby="preferences-appearance-title"
          >
            <h2 id="preferences-appearance-title">
              {t("account.preferences.appearanceTitle")}
            </h2>
            <p className="muted">
              {t("account.preferences.appearanceDescription")}
            </p>
            <SegmentedControl
              aria-label={t("account.preferences.appearanceLabel")}
              value={appearanceToValue(selectedAppearance)}
              onValueChange={(value) => {
                if (!value) return;
                const next = appearanceFromValue(value);
                setDraft((prev) => ({ ...prev, appearance: next }));
                previewAppearance(next);
              }}
            >
              <SegmentedControlItem value="system">
                {t("account.preferences.appearanceSystem")}
              </SegmentedControlItem>
              <SegmentedControlItem value="light">
                {t("account.preferences.appearanceLight")}
              </SegmentedControlItem>
              <SegmentedControlItem value="dark">
                {t("account.preferences.appearanceDark")}
              </SegmentedControlItem>
            </SegmentedControl>
          </section>

          <section
            className="section"
            aria-labelledby="preferences-notifications-title"
          >
            <h2 id="preferences-notifications-title">
              {t("account.preferences.notificationsTitle")}
            </h2>
            <p className="muted">
              {t("account.preferences.notificationsDescription")}
            </p>
            <div className="preferences-switches">
              <div className="preferences-switch-row">
                <Switch
                  label={t("account.preferences.billingNoticesLabel")}
                  description={t(
                    "account.preferences.billingNoticesDescription",
                  )}
                  checked={billingNotices}
                  onCheckedChange={(checked) =>
                    setDraft((prev) => ({ ...prev, billingNotices: checked }))
                  }
                />
              </div>

              <div className="preferences-switch-row">
                <Switch
                  label={t("account.preferences.productUpdatesLabel")}
                  description={t(
                    "account.preferences.productUpdatesDescription",
                  )}
                  checked={productUpdates}
                  onCheckedChange={(checked) =>
                    setDraft((prev) => ({ ...prev, productUpdates: checked }))
                  }
                />
              </div>
            </div>

            {submitError !== undefined ? (
              <ErrorNotice error={submitError} />
            ) : null}

            <div className="actions">
              <Button type="submit" disabled={saving}>
                {t("account.preferences.save")}
              </Button>
            </div>
          </section>
        </form>
      )}
    </>
  );
}
