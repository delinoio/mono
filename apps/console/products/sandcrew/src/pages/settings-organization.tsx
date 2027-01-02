// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  durationFromMs,
  FieldMaskSchema,
  type Timestamp,
} from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import { CredentialScope } from "@delino/sandcrew-protos/v1/common_pb";
import {
  type GetOrganizationSettingsResponse,
  type OrganizationSettings,
  type OrganizationSettingsSchema,
  OrganizationService,
  type RunnerProfile,
} from "@delino/sandcrew-protos/v1/organization_pb";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { NumberInput, type NumberInputDraft } from "delino-ui/number-input";
import { Select, SelectOption } from "delino-ui/select";
import { toast } from "delino-ui/toast";
import { type FormEvent, useEffect, useRef, useState } from "react";
import { invalidateServices } from "../api.ts";
import { VendorCredentialSection } from "../components/credentials.tsx";
import { useOrg } from "../components/shell.tsx";
import { ErrorNotice, PageHeader, QueryBoundary } from "../components/ui.tsx";
import { sandrunProfilesUrl } from "../config.ts";
import { useRouter } from "../router.tsx";
import { durationMs, labels, profileSummary } from "../format.ts";
import { type MessageKey, useI18n, useLatestTranslate } from "../i18n.ts";
import { useRunnerProfiles } from "../queries.ts";

const MINUTE_MS = 60_000;
const DAY_MS = 24 * 3600_000;

/** The pause delay range of the control plane, in minutes. */
const PAUSE_DELAY_MIN_MINUTES = 1;
const PAUSE_DELAY_MAX_MINUTES = 24 * 60;
/** The paused-session retention range of the control plane, in days. */
const RETENTION_MIN_DAYS = 1;
const RETENTION_MAX_DAYS = 365;

/** The retention choice of the form. */
enum RetentionKind {
  Days = "days",
  Unlimited = "unlimited",
}

/** The editable values of the organization settings. */
interface SettingsDraft {
  allowedRunnerProfileIds: string[];
  pauseDelayMinutes: number | null;
  retention: RetentionKind;
  retentionDays: number | null;
}

export function draftFromSettings(
  settings: OrganizationSettings,
): SettingsDraft {
  const retention = settings.pausedSessionRetention?.retention;
  return {
    allowedRunnerProfileIds: [...settings.allowedRunnerProfileIds],
    pauseDelayMinutes:
      settings.pauseDelay === undefined
        ? 10
        : durationMs(settings.pauseDelay)! / MINUTE_MS,
    retention:
      retention?.case === "unlimited" && retention.value
        ? RetentionKind.Unlimited
        : RetentionKind.Days,
    retentionDays:
      retention?.case === "duration"
        ? durationMs(retention.value)! / DAY_MS
        : 30,
  };
}

/** The values of the validation messages. */
const LIMITS = {
  minMinutes: PAUSE_DELAY_MIN_MINUTES,
  maxMinutes: PAUSE_DELAY_MAX_MINUTES,
  minDays: RETENTION_MIN_DAYS,
  maxDays: RETENTION_MAX_DAYS,
};

type DurationField = "pauseDelay" | "retentionDays";
type InvalidDurationDrafts = Partial<Record<DurationField, boolean>>;

/**
 * Validates a draft against the saved values. Returns the catalog keys of
 * field errors. The control plane allows whole seconds, so an untouched
 * pause delay can appear as a fraction and stay valid.
 */
export function validateDraft(
  draft: SettingsDraft,
  saved: SettingsDraft,
  invalidDurations: InvalidDurationDrafts = {},
): Partial<Record<DurationField, MessageKey>> {
  const errors: Partial<Record<DurationField, MessageKey>> = {};
  const delay = draft.pauseDelayMinutes;
  if (
    invalidDurations.pauseDelay ||
    (delay !== saved.pauseDelayMinutes &&
      (delay === null ||
        !Number.isInteger(delay) ||
        delay < PAUSE_DELAY_MIN_MINUTES ||
        delay > PAUSE_DELAY_MAX_MINUTES))
  ) {
    errors.pauseDelay = "orgSettings.error.pauseDelay";
  }
  const days = draft.retentionDays;
  if (
    draft.retention === RetentionKind.Days &&
    (invalidDurations.retentionDays ||
      days === null ||
      !Number.isInteger(days) ||
      days < RETENTION_MIN_DAYS ||
      days > RETENTION_MAX_DAYS)
  ) {
    errors.retentionDays = "orgSettings.error.retentionDays";
  }
  return errors;
}

function sameProfiles(saved: SettingsDraft, draft: SettingsDraft): boolean {
  return (
    saved.allowedRunnerProfileIds.length ===
      draft.allowedRunnerProfileIds.length &&
    saved.allowedRunnerProfileIds.every((id) =>
      draft.allowedRunnerProfileIds.includes(id),
    )
  );
}

/**
 * The checked profiles that are no longer selectable while the allowed list
 * changes. The control plane rejects a replacement list that keeps one, so
 * the form requires the user to clear it first.
 */
function clearRequiredProfileIds(
  profiles: readonly RunnerProfile[] | undefined,
  saved: SettingsDraft,
  draft: SettingsDraft,
): string[] {
  if (profiles === undefined || sameProfiles(saved, draft)) return [];
  return profiles
    .filter(
      (p) =>
        !p.selectable &&
        draft.allowedRunnerProfileIds.includes(p.runnerProfileId),
    )
    .map((p) => p.runnerProfileId);
}

function sameRetention(saved: SettingsDraft, draft: SettingsDraft): boolean {
  return (
    saved.retention === draft.retention &&
    (draft.retention === RetentionKind.Unlimited ||
      saved.retentionDays === draft.retentionDays)
  );
}

/**
 * Merges the allow list as a set of three versions. The local edit is the
 * difference between the saved and the draft list: profiles the user added
 * and profiles the user removed. The result is the incoming list without the
 * local removals, followed by the local additions, so a change of another
 * admin to a profile that the user did not touch survives. An unedited list
 * follows the incoming list.
 */
function mergeAllowedProfiles(
  saved: SettingsDraft,
  draft: SettingsDraft,
  incoming: SettingsDraft,
): string[] {
  if (sameProfiles(saved, draft)) {
    return incoming.allowedRunnerProfileIds;
  }
  const savedIds = new Set(saved.allowedRunnerProfileIds);
  const draftIds = new Set(draft.allowedRunnerProfileIds);
  const incomingIds = new Set(incoming.allowedRunnerProfileIds);
  const added = draft.allowedRunnerProfileIds.filter(
    (id) => !savedIds.has(id) && !incomingIds.has(id),
  );
  const kept = incoming.allowedRunnerProfileIds.filter(
    (id) => !savedIds.has(id) || draftIds.has(id),
  );
  return [...kept, ...added];
}

export function mergeDraft(
  saved: SettingsDraft,
  draft: SettingsDraft,
  incoming: SettingsDraft,
  invalidDurations: InvalidDurationDrafts,
): SettingsDraft {
  const retention =
    !invalidDurations.retentionDays && sameRetention(saved, draft)
      ? incoming
      : draft;
  return {
    allowedRunnerProfileIds: mergeAllowedProfiles(saved, draft, incoming),
    pauseDelayMinutes:
      !invalidDurations.pauseDelay &&
      saved.pauseDelayMinutes === draft.pauseDelayMinutes
        ? incoming.pauseDelayMinutes
        : draft.pauseDelayMinutes,
    retention: retention.retention,
    retentionDays: retention.retentionDays,
  };
}

function isOlder(
  incoming: Timestamp | undefined,
  saved: Timestamp | undefined,
): boolean {
  return (
    incoming !== undefined &&
    saved !== undefined &&
    (incoming.seconds < saved.seconds ||
      (incoming.seconds === saved.seconds && incoming.nanos < saved.nanos))
  );
}

/**
 * The update of the changed fields only, so a save does not overwrite
 * newer changes of other fields. Undefined when nothing changed.
 */
export function settingsUpdate(
  saved: SettingsDraft,
  draft: SettingsDraft,
):
  | {
      paths: string[];
      settings: MessageInitShape<typeof OrganizationSettingsSchema>;
    }
  | undefined {
  const paths: string[] = [];
  const settings: MessageInitShape<typeof OrganizationSettingsSchema> = {};
  if (!sameProfiles(saved, draft)) {
    paths.push("allowed_runner_profile_ids");
    settings.allowedRunnerProfileIds = draft.allowedRunnerProfileIds;
  }
  if (saved.pauseDelayMinutes !== draft.pauseDelayMinutes) {
    paths.push("pause_delay");
    settings.pauseDelay = durationFromMs(draft.pauseDelayMinutes! * MINUTE_MS);
  }
  if (!sameRetention(saved, draft)) {
    paths.push("paused_session_retention");
    settings.pausedSessionRetention = {
      retention:
        draft.retention === RetentionKind.Unlimited
          ? { case: "unlimited", value: true }
          : {
              case: "duration",
              value: durationFromMs(draft.retentionDays! * DAY_MS),
            },
    };
  }
  return paths.length === 0 ? undefined : { paths, settings };
}

/** Whether a settings read or save reply holds every submitted value. */
function confirmsSettings(
  confirmed: OrganizationSettings,
  submitted: SettingsDraft,
  paths: readonly string[],
): boolean {
  const actual = draftFromSettings(confirmed);
  return paths.every((path) => {
    switch (path) {
      case "allowed_runner_profile_ids":
        return sameProfiles(submitted, actual);
      case "pause_delay":
        return submitted.pauseDelayMinutes === actual.pauseDelayMinutes;
      case "paused_session_retention":
        return sameRetention(submitted, actual);
      default:
        return false;
    }
  });
}

/**
 * Reads the organization settings. The editor needs the settings message, so a
 * reply without it fails the read and is not cached: a failed refresh then
 * keeps the previous settings.
 */
function useOrganizationSettings(organizationId: string) {
  const options = createQueryOptions(
    OrganizationService.method.getOrganizationSettings,
    { organizationId },
    { transport: useTransport() },
  );
  return useQuery({
    ...options,
    async queryFn(context: Parameters<typeof options.queryFn>[0]) {
      const { settings, ...response } = await options.queryFn(context);
      if (settings === undefined) {
        throw new ConnectError(
          "organization settings reply has no settings",
          Code.Internal,
        );
      }
      return { ...response, settings };
    },
  });
}

/** Route `SETTINGS_ORG`: owners and admins only. */
export function OrganizationSettingsPage() {
  const { organizationId } = useOrg();
  const { t } = useI18n();
  const settings = useOrganizationSettings(organizationId);
  return (
    <>
      <PageHeader
        title={t("nav.organizationSettings")}
        description={t("orgSettings.description")}
      />
      <section className="section" aria-labelledby="org-credentials-heading">
        <h2 id="org-credentials-heading">
          {t("credentials.organizationList")}
        </h2>
        <p className="muted">{t("orgSettings.credentialsHelp")}</p>
        <VendorCredentialSection scope={CredentialScope.ORGANIZATION} />
      </section>
      <QueryBoundary
        query={settings}
        loading={t("orgSettings.loading")}
        organizationScoped
      >
        {(data) => (
          <SettingsForm key={organizationId} settings={data.settings} />
        )}
      </QueryBoundary>
    </>
  );
}

function SettingsForm({ settings }: { settings: OrganizationSettings }) {
  const { mount } = useRouter();
  const { organizationId } = useOrg();
  const { t, lang } = useI18n();
  const latestT = useLatestTranslate();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const profiles = useRunnerProfiles(organizationId);
  const pauseDelayInput = useRef<NumberInputDraft>(null);
  const retentionDaysInput = useRef<NumberInputDraft>(null);
  const editedDurations = useRef<Partial<Record<DurationField, boolean>>>({});
  const previousLang = useRef(lang);
  const pendingSave = useRef<{
    draft: SettingsDraft;
    paths: readonly string[];
  } | null>(null);
  const [unconfirmed, setUnconfirmed] = useState(false);
  const [form, setForm] = useState(() => {
    const saved = draftFromSettings(settings);
    return {
      read: settings,
      updateTime: settings.updateTime,
      saved,
      draft: saved,
      invalidDurations: { pauseDelay: false, retentionDays: false },
    };
  });
  const { saved, draft, invalidDurations } = form;
  if (form.read !== settings) {
    if (isOlder(settings.updateTime, form.updateTime)) {
      setForm({ ...form, read: settings });
    } else {
      const incoming = draftFromSettings(settings);
      setForm({
        ...form,
        read: settings,
        updateTime: settings.updateTime,
        saved: incoming,
        draft: mergeDraft(saved, draft, incoming, invalidDurations),
      });
    }
  }
  const setDraft = (edit: (draft: SettingsDraft) => SettingsDraft) =>
    setForm((current) => ({ ...current, draft: edit(current.draft) }));
  const [errors, setErrors] = useState<ReturnType<typeof validateDraft>>({});
  const validation = validateDraft(draft, saved, invalidDurations);
  const clearRequiredIds = clearRequiredProfileIds(profiles.data, saved, draft);
  const setDurationDraftInvalid = (field: DurationField, invalid: boolean) => {
    setForm((current) =>
      current.invalidDurations[field] === invalid
        ? current
        : {
            ...current,
            invalidDurations: { ...current.invalidDurations, [field]: invalid },
          },
    );
    setErrors((current) =>
      current[field] === undefined
        ? current
        : { ...current, [field]: undefined },
    );
  };
  // A language switch changes how the retained text is parsed while the text
  // stays as typed. Revalidate a typed draft under the selected language so
  // the previous language's invalid state does not remain on the field.
  useEffect(() => {
    if (previousLang.current === lang) return;
    previousLang.current = lang;
    for (const [field, ref] of [
      ["pauseDelay", pauseDelayInput],
      ["retentionDays", retentionDaysInput],
    ] as const) {
      if (!editedDurations.current[field] || ref.current === null) continue;
      const invalid = ref.current.isInvalid();
      if (invalid !== invalidDurations[field]) {
        setDurationDraftInvalid(field, invalid);
      }
    }
  }, [lang]);
  const showDurationError = (field: DurationField) => {
    const error = validation[field];
    if (error !== undefined)
      setErrors((current) => ({ ...current, [field]: error }));
  };
  const update = useMutation(
    OrganizationService.method.updateOrganizationSettings,
    {
      onSuccess: ({ settings: confirmed }) => {
        const pending = pendingSave.current;
        if (
          confirmed !== undefined &&
          pending !== null &&
          confirmsSettings(confirmed, pending.draft, pending.paths)
        ) {
          setForm((current) => {
            // A read may already have confirmed a newer update.
            if (isOlder(confirmed.updateTime, current.updateTime)) {
              return { ...current, draft: current.saved };
            }
            const saved = draftFromSettings(confirmed);
            return {
              ...current,
              updateTime: confirmed.updateTime,
              saved,
              draft: saved,
            };
          });
          setErrors({});
          setUnconfirmed(false);
        }
        return invalidateServices(queryClient, OrganizationService);
      },
    },
  );
  const change = settingsUpdate(saved, draft);
  // The SDK can keep a typed draft without emitting a numeric change.
  const hasChanges =
    change !== undefined ||
    invalidDurations.pauseDelay ||
    invalidDurations.retentionDays;
  const formatNumber = new Intl.NumberFormat(lang).format;
  const saving = update.isPending;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setErrors(validation);
    if (
      validation.pauseDelay ||
      validation.retentionDays ||
      clearRequiredIds.length > 0
    )
      return;
    if (change === undefined || update.isPending) return;
    const submitted = draft;
    const paths = change.paths;
    pendingSave.current = { draft: submitted, paths };
    setUnconfirmed(false);
    try {
      const response = await update.mutateAsync({
        organizationId,
        settings: { organizationId, ...change.settings },
        updateMask: create(FieldMaskSchema, { paths }),
      });
      const confirmedByReply =
        response.settings !== undefined &&
        confirmsSettings(response.settings, submitted, paths);
      const readState =
        queryClient.getQueryState<GetOrganizationSettingsResponse>(
          createConnectQueryKey({
            schema: OrganizationService.method.getOrganizationSettings,
            input: { organizationId },
            transport,
            cardinality: "finite",
          }),
        );
      // A failed refresh keeps the previous cached settings, so only a
      // successful read can confirm the submitted values.
      const refreshed =
        readState?.error == null ? readState?.data?.settings : undefined;
      const confirmedByRefresh =
        refreshed !== undefined &&
        confirmsSettings(refreshed, submitted, paths);
      if (confirmedByReply || confirmedByRefresh) {
        setUnconfirmed(false);
        toast.success(latestT("orgSettings.saved"));
      } else {
        setUnconfirmed(true);
      }
    } catch {
      // The form shows the mutation error and keeps the edits.
    } finally {
      pendingSave.current = null;
    }
  };

  const toggleProfile = (id: string, on: boolean) =>
    setDraft((d) => ({
      ...d,
      allowedRunnerProfileIds: on
        ? [...d.allowedRunnerProfileIds.filter((p) => p !== id), id]
        : d.allowedRunnerProfileIds.filter((p) => p !== id),
    }));

  return (
    <form className="form" onSubmit={submit} noValidate>
      <section className="section" aria-labelledby="profiles-heading">
        <div className="section-header">
          <div>
            <h2 id="profiles-heading">{t("orgSettings.profiles")}</h2>
            <p className="muted">{t("orgSettings.profilesHelp")}</p>
          </div>
          <a
            className="section-link"
            href={
              mount
                ? `${mount.organizationPath}/sandrun/profiles`
                : sandrunProfilesUrl(organizationId)
            }
            target="_blank"
            rel="noopener noreferrer"
          >
            {t("orgSettings.manageProfiles")}
          </a>
        </div>
        <QueryBoundary
          query={profiles}
          loading={t("profiles.loading")}
          organizationScoped
        >
          {(list) => (
            <ProfileChoices
              profiles={list}
              saved={saved.allowedRunnerProfileIds}
              allowed={draft.allowedRunnerProfileIds}
              onToggle={toggleProfile}
              disabled={saving}
              clearRequiredIds={clearRequiredIds}
            />
          )}
        </QueryBoundary>
      </section>
      <section className="section" aria-labelledby="pause-heading">
        <h2 id="pause-heading">{t("orgSettings.pause")}</h2>
        <div className="field-row">
          <NumberInput
            label={t("orgSettings.pauseDelay")}
            decrementLabel={t("orgSettings.pauseDelayDecrease")}
            incrementLabel={t("orgSettings.pauseDelayIncrease")}
            description={t("orgSettings.pauseDelayHelp")}
            value={draft.pauseDelayMinutes}
            // Workaround: the UI SDK reads the page language once, when the
            // field binds, so without `locale` a language switch would keep
            // the old separators and read a German "1.200" as 1. Remove when
            // the SDK follows later page language changes.
            locale={lang}
            draftRef={pauseDelayInput}
            validateDraftBounds
            onDraftChange={(invalid) => {
              editedDurations.current.pauseDelay = true;
              setDurationDraftInvalid("pauseDelay", invalid);
            }}
            onBlur={() => showDurationError("pauseDelay")}
            onValueChange={(v: number | null) => {
              editedDurations.current.pauseDelay = true;
              setDraft((d) => ({ ...d, pauseDelayMinutes: v }));
              setErrors((e) => ({ ...e, pauseDelay: undefined }));
            }}
            min={PAUSE_DELAY_MIN_MINUTES}
            max={PAUSE_DELAY_MAX_MINUTES}
            disabled={saving}
            error={
              errors.pauseDelay === undefined ||
              validation.pauseDelay === undefined
                ? undefined
                : t(errors.pauseDelay, {
                    minMinutes: formatNumber(LIMITS.minMinutes),
                    maxMinutes: formatNumber(LIMITS.maxMinutes),
                  })
            }
          />
          <Select
            label={t("orgSettings.retention")}
            description={t("orgSettings.retentionHelp")}
            value={draft.retention}
            disabled={saving}
            onValueChange={(v) => {
              if (v === null) return;
              const next =
                v === RetentionKind.Unlimited
                  ? RetentionKind.Unlimited
                  : RetentionKind.Days;
              if (next === draft.retention) return;
              const restoreSavedDays =
                draft.retention === RetentionKind.Days &&
                invalidDurations.retentionDays;
              setDraft((d) => ({
                ...d,
                retention: next,
                retentionDays: restoreSavedDays
                  ? saved.retentionDays
                  : d.retentionDays,
              }));
              setDurationDraftInvalid("retentionDays", false);
            }}
          >
            <SelectOption value={RetentionKind.Days}>
              {t("orgSettings.retentionDaysOption")}
            </SelectOption>
            <SelectOption value={RetentionKind.Unlimited}>
              {t("orgSettings.retentionUnlimited")}
            </SelectOption>
          </Select>
        </div>
        {draft.retention === RetentionKind.Days ? (
          <NumberInput
            label={t("orgSettings.retentionDays")}
            decrementLabel={t("orgSettings.retentionDaysDecrease")}
            incrementLabel={t("orgSettings.retentionDaysIncrease")}
            value={draft.retentionDays}
            // Follows a language switch; see the pause delay field.
            locale={lang}
            draftRef={retentionDaysInput}
            validateDraftBounds
            onDraftChange={(invalid) => {
              editedDurations.current.retentionDays = true;
              setDurationDraftInvalid("retentionDays", invalid);
            }}
            onBlur={() => showDurationError("retentionDays")}
            onValueChange={(v: number | null) => {
              editedDurations.current.retentionDays = true;
              setDraft((d) => ({ ...d, retentionDays: v }));
              setErrors((e) => ({ ...e, retentionDays: undefined }));
            }}
            min={RETENTION_MIN_DAYS}
            max={RETENTION_MAX_DAYS}
            disabled={saving}
            error={
              errors.retentionDays === undefined ||
              validation.retentionDays === undefined
                ? undefined
                : t(errors.retentionDays, LIMITS)
            }
          />
        ) : null}
      </section>
      {unconfirmed ? (
        <div className="notice notice-error" role="alert">
          <p>{t("orgSettings.unconfirmed")}</p>
        </div>
      ) : null}
      {update.error ? <ErrorNotice error={update.error} /> : null}
      <div className="form-actions">
        <Button
          type="submit"
          disabled={!hasChanges || saving || clearRequiredIds.length > 0}
        >
          {t("orgSettings.save")}
        </Button>
      </div>
    </form>
  );
}

function ProfileChoices({
  profiles,
  saved,
  allowed,
  onToggle,
  disabled,
  clearRequiredIds,
}: {
  profiles: readonly RunnerProfile[];
  saved: readonly string[];
  allowed: readonly string[];
  onToggle: (id: string, on: boolean) => void;
  disabled: boolean;
  clearRequiredIds: readonly string[];
}) {
  const i18n = useI18n();
  const { t, lang } = i18n;
  const known = new Set(profiles.map((p) => p.runnerProfileId));
  const savedIds = new Set(saved);
  // A cleared missing profile stays visible until the removal is saved, so the
  // user can restore it.
  const missing = [...new Set([...saved, ...allowed])].filter(
    (id) => !known.has(id),
  );
  if (profiles.length === 0 && missing.length === 0) {
    return <p className="muted">{t("orgSettings.noProfiles")}</p>;
  }
  return (
    <div className="checkbox-list">
      {profiles.map((p) => {
        const reasons = new Intl.ListFormat(lang, { type: "unit" }).format(
          p.ineligibility.map((r) =>
            t(labels.ineligibility[r] ?? "enum.unknown"),
          ),
        );
        const checked = allowed.includes(p.runnerProfileId);
        const notSelectable = t("orgSettings.notSelectable", {
          reasons: reasons || t("orgSettings.cannotUse"),
        });
        return (
          <Checkbox
            key={p.runnerProfileId}
            label={p.name}
            description={
              p.selectable
                ? profileSummary(p, i18n)
                : clearRequiredIds.includes(p.runnerProfileId)
                  ? `${notSelectable} ${t("orgSettings.ineligibleProfileHelp")}`
                  : notSelectable
            }
            checked={checked}
            // A profile that is not selectable can still be removed, and an
            // unsaved removal can be restored.
            disabled={
              disabled ||
              (!p.selectable && !checked && !savedIds.has(p.runnerProfileId))
            }
            onCheckedChange={(on) => onToggle(p.runnerProfileId, on === true)}
          />
        );
      })}
      {missing.map((id) => (
        <Checkbox
          key={id}
          label={t("orgSettings.missingProfile", { id })}
          description={t("orgSettings.missingProfileHelp")}
          checked={allowed.includes(id)}
          disabled={disabled}
          onCheckedChange={(on) => onToggle(id, on === true)}
        />
      ))}
    </div>
  );
}
