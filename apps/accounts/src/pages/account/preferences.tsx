// SPDX-License-Identifier: Apache-2.0
import { useMutation, useTransport } from "@connectrpc/connect-query";
import {
  AccountAppearance,
  type AccountPreferences,
  AccountService,
  type GetPreferencesResponse,
} from "@delino/accounts-protos/v1/account_pb";
import {
  type QueryClient,
  useIsMutating,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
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
import {
  accountPreferencesQueryOptions,
  invalidateServices,
} from "../../api.ts";
import { useLanguageSelection } from "../../components/language-select.tsx";
import {
  ErrorNotice,
  Loading,
  PageHeader,
  RefetchNotice,
} from "../../components/ui.tsx";
import { errorMessage } from "../../format.ts";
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

const updatePreferencesFilter = {
  mutationKey: ["accounts", "updatePreferences"],
  exact: true,
} as const;

type PreferencesDraft = {
  language?: string;
  timeZone?: string;
  appearance?: AccountAppearance;
  billingNotices?: boolean;
  productUpdates?: boolean;
};

type SavedPreferences = Required<PreferencesDraft>;

/**
 * A failed save that finished after Preferences unmounted. The query client
 * keeps it for the app session, so the next Preferences visit shows the error
 * inline even after the toast is gone.
 */
const retainedSubmitErrors = new WeakMap<QueryClient, unknown>();

/** Compares two server update times, treating an unset time as unknown. */
function compareUpdateTime(
  a: AccountPreferences["updateTime"],
  b: AccountPreferences["updateTime"],
): number {
  if (a === undefined && b === undefined) return 0;
  if (a === undefined) return -1;
  if (b === undefined) return 1;
  if (a.seconds !== b.seconds) return a.seconds < b.seconds ? -1 : 1;
  return a.nanos - b.nanos;
}

/** Reports whether `candidate` is newer than `baseline`. */
function isNewerUpdateTime(
  candidate: AccountPreferences["updateTime"],
  baseline: AccountPreferences["updateTime"],
): boolean {
  return candidate !== undefined && compareUpdateTime(candidate, baseline) > 0;
}

/** Reports whether `candidate` is older than `current`. */
function isOlderUpdateTime(
  candidate: AccountPreferences["updateTime"],
  current: AccountPreferences["updateTime"],
): boolean {
  return (
    candidate !== undefined &&
    current !== undefined &&
    compareUpdateTime(candidate, current) < 0
  );
}

/** The saved values that an untouched Preferences control falls back to. */
function savedPreferences(
  saved: AccountPreferences | undefined,
): SavedPreferences {
  return {
    language: saved?.language ?? "",
    timeZone: saved?.timeZone ?? "",
    appearance:
      saved?.appearance !== undefined &&
      saved.appearance !== AccountAppearance.UNSPECIFIED
        ? saved.appearance
        : AccountAppearance.SYSTEM,
    billingNotices: saved?.billingAndAccountNoticesEnabled ?? true,
    productUpdates: saved?.productUpdatesEnabled ?? false,
  };
}

/**
 * Drops draft fields whose value matches the server snapshot. A field that
 * matches the saved value is not an edit, so a later refresh can replace it.
 */
function pruneMatchingSavedFields(
  draft: PreferencesDraft,
  saved: SavedPreferences,
): PreferencesDraft {
  let next: PreferencesDraft | undefined;
  for (const key of Object.keys(draft) as (keyof PreferencesDraft)[]) {
    if (draft[key] === saved[key]) {
      next ??= { ...draft };
      delete next[key];
    }
  }
  return next ?? draft;
}

export function PreferencesSection() {
  const queryClient = useQueryClient();
  const i18n = useI18n();
  const currentI18n = useCurrentI18n(i18n);
  const { applySavedLanguage } = useLanguageSelection();
  const { lang, locales, setLanguage, t } = i18n;

  const transport = useTransport();
  const preferencesQuery = accountPreferencesQueryOptions(transport);
  const query = useQuery(preferencesQuery);
  const update = useMutation(AccountService.method.updatePreferences, {
    mutationKey: updatePreferencesFilter.mutationKey,
    onMutate: () => {
      const cached = queryClient.getQueryData<GetPreferencesResponse>(
        preferencesQuery.queryKey,
      );
      return cached?.preferences?.updateTime;
    },
    onSuccess: async (response, submitted, baseUpdateTime) => {
      const { queryKey } = preferencesQuery;
      const cached =
        queryClient.getQueryData<GetPreferencesResponse>(queryKey)?.preferences;
      // A reply that is older than a newer confirmed snapshot must not replace
      // that snapshot or cancel its reads.
      const stale =
        response.preferences !== undefined
          ? isOlderUpdateTime(
              response.preferences.updateTime,
              cached?.updateTime,
            )
          : isNewerUpdateTime(cached?.updateTime, baseUpdateTime);
      if (stale) return;
      // A read from a later visit can still hold the pre-save values. Cancel
      // it before publishing the confirmed values and allowing another save.
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData(
        queryKey,
        (previous: GetPreferencesResponse | undefined) => {
          if (!previous?.preferences) return undefined;
          if (response.preferences !== undefined) {
            if (
              isOlderUpdateTime(
                response.preferences.updateTime,
                previous.preferences.updateTime,
              )
            ) {
              return previous;
            }
            return { ...previous, preferences: response.preferences };
          }
          // An empty success still replaces every submitted preference, unless
          // a newer snapshot arrived while this save was pending.
          if (
            isNewerUpdateTime(previous.preferences.updateTime, baseUpdateTime)
          ) {
            return previous;
          }
          return {
            ...previous,
            preferences: {
              ...previous.preferences,
              language: submitted.language ?? "",
              timeZone: submitted.timeZone ?? "",
              appearance: submitted.appearance ?? AccountAppearance.UNSPECIFIED,
              billingAndAccountNoticesEnabled:
                submitted.billingAndAccountNoticesEnabled ?? false,
              productUpdatesEnabled: submitted.productUpdatesEnabled ?? false,
            },
          };
        },
      );
    },
  });
  const saved = query.data?.preferences;
  const savedValues = savedPreferences(saved);

  // The draft holds only edits that differ from the saved snapshot. Matching a
  // field back to its saved value drops it, except while a save is pending:
  // the in-flight request will store the submitted value, so a newer click
  // must stay as a draft for the next save.
  const [draft, setDraft] = useState<PreferencesDraft>({});
  // The draft as of the latest render, for the save that finishes after the
  // user kept editing.
  const latestDraft = useRef(draft);
  latestDraft.current = draft;
  // A replacement can outlive this visit. Keep the local guard through the
  // confirmation read and track outstanding writes across visits.
  const [submitting, setSubmitting] = useState(false);
  const pendingUpdates = useIsMutating(updatePreferencesFilter);
  const saving = submitting || pendingUpdates > 0;
  const [submitError, setSubmitError] = useState<unknown>(() =>
    retainedSubmitErrors.get(queryClient),
  );

  // The next visit shows a retained failure once, then forgets it before any
  // interaction so a later visit without another failure starts clean.
  useLayoutEffect(() => {
    retainedSubmitErrors.delete(queryClient);
  }, [queryClient]);

  const setDraftField = <K extends keyof PreferencesDraft>(
    key: K,
    value: PreferencesDraft[K],
  ) => {
    setDraft((current) => {
      if (!saving && value === savedValues[key]) {
        if (current[key] === undefined) return current;
        const next = { ...current };
        delete next[key];
        return next;
      }
      if (current[key] === value) return current;
      const next = { ...current };
      next[key] = value;
      return next;
    });
  };

  // Synchronize persisted server preferences (e.g. from a fresh browser or
  // another device) with the active document theme and language provider
  // whenever a new server snapshot loads, without clobbering unsaved edits.
  const lastSyncedRef = useRef<string | undefined>(undefined);
  const lastSyncedLanguageRef = useRef<string | undefined>(undefined);
  const initialSnapshotHandledRef = useRef(false);
  const selectedWhileInitialReadRef = useRef(false);
  useLayoutEffect(() => {
    if (i18n.pendingLanguage !== null) {
      selectedWhileInitialReadRef.current = true;
    }
  }, [i18n.pendingLanguage]);
  // A server snapshot confirms the draft fields whose values match it, so a
  // later refresh can replace them instead of keeping the stale draft. While
  // a save is pending, a refreshed snapshot can still hold the pre-save value,
  // so it must not discard a newer edit that matches that value.
  useEffect(() => {
    if (!saved || saving) return;
    setDraft((current) =>
      pruneMatchingSavedFields(current, savedPreferences(saved)),
    );
  }, [saved, saving]);

  useEffect(() => {
    if (!saved) return;
    const syncKey = `${saved.language ?? ""}|${saved.appearance}|${saved.updateTime?.seconds ?? ""}:${saved.updateTime?.nanos ?? ""}`;
    if (lastSyncedRef.current === syncKey) return;
    lastSyncedRef.current = syncKey;
    const previousLanguage = lastSyncedLanguageRef.current;
    lastSyncedLanguageRef.current = saved.language ?? "";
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
    // A new snapshot applies its language only when the saved language itself
    // changed. Saving another preference changes the snapshot time without
    // changing the language, so an explicit top-bar selection stays active.
    const languageChanged = initialSnapshot
      ? !selectedWhileInitialReadRef.current
      : saved.language !== previousLanguage;
    if (
      draft.language === undefined &&
      languageChanged &&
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

  const savedLanguage = savedValues.language;
  const savedTimeZone = savedValues.timeZone;
  const selectedLanguage = draft.language ?? (savedLanguage || lang);
  const selectedTimeZone = draft.timeZone ?? (savedTimeZone || "UTC");
  // The controls show the effective display language and UTC when the account
  // has no saved value, but a save keeps those stored preferences empty until
  // the user chooses an explicit value.
  const submittedLanguage = draft.language ?? savedLanguage;
  const submittedTimeZone = draft.timeZone ?? savedTimeZone;
  const selectedAppearance = draft.appearance ?? savedValues.appearance;
  const billingNotices = draft.billingNotices ?? savedValues.billingNotices;
  const productUpdates = draft.productUpdates ?? savedValues.productUpdates;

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
    // Check the cache at submit time in case another submit started before
    // React rendered the disabled button.
    if (
      saving ||
      saved === undefined ||
      queryClient.isMutating(updatePreferencesFilter) > 0
    ) {
      return;
    }
    if (
      !queryClient.getQueryData<GetPreferencesResponse>(
        preferencesQuery.queryKey,
      )?.preferences
    ) {
      await query.refetch();
      return;
    }
    // A save that does not edit the account language field leaves the explicit
    // top-bar selection active instead of switching to the carried saved value.
    const languageEdited = draft.language !== undefined;
    const baseUpdateTime = queryClient.getQueryData<GetPreferencesResponse>(
      preferencesQuery.queryKey,
    )?.preferences?.updateTime;
    setSubmitting(true);
    setSubmitError(undefined);
    // A new save clears the previous failure, including one retained for a
    // later visit.
    retainedSubmitErrors.delete(queryClient);
    try {
      const response = await update.mutateAsync({
        language: submittedLanguage,
        timeZone: submittedTimeZone,
        appearance: selectedAppearance,
        billingAndAccountNoticesEnabled: billingNotices,
        productUpdatesEnabled: productUpdates,
      });
      const confirmed = queryClient.getQueryData<GetPreferencesResponse>(
        preferencesQuery.queryKey,
      )?.preferences?.updateTime;
      const stale =
        response.preferences !== undefined
          ? isOlderUpdateTime(response.preferences.updateTime, confirmed)
          : isNewerUpdateTime(confirmed, baseUpdateTime);
      if (!stale) {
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
          languageEdited &&
          submittedLanguage &&
          submittedLanguage !== lang &&
          (latest.language === undefined ||
            latest.language === submittedLanguage)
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
            current.language === submittedLanguage
              ? undefined
              : current.language,
          timeZone:
            current.timeZone === submittedTimeZone
              ? undefined
              : current.timeZone,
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
      }
    } catch (error) {
      if (mountedRef.current) {
        setSubmitError(error);
      } else {
        // The form is gone, so its inline notice cannot show the failure.
        // Show a toast now and keep the error for the next Preferences visit.
        retainedSubmitErrors.set(queryClient, error);
        toast.error(errorMessage(error, currentI18n.current));
      }
    } finally {
      setSubmitting(false);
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
      ) : saved === undefined ? (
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
                  setDraftField("language", value);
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
                  setDraftField("timeZone", value);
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
                setDraftField("appearance", next);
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
                    setDraftField("billingNotices", checked)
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
                    setDraftField("productUpdates", checked)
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
