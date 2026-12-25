// SPDX-License-Identifier: Apache-2.0
import { useMutation, useTransport } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { NumberInput, type NumberInputDraft } from "delino-ui/number-input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import {
  AgentVendor,
  GuestOs,
  NetworkMode,
  Priority,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type RunnerProfile,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { useMemo, useRef, useState } from "react";
import {
  invalidateOrganizationDevSessions,
  resetWorkLists,
  useAgentIntegrations,
} from "../api.ts";
import { SetupEmpty, SetupStep } from "../components/setup.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  copyText,
  CopyValue,
  Empty,
  FormDialog,
  Loading,
  PageHeader,
  QueryBoundary,
  StateBadge,
  showsFullError,
  usableQueryData,
} from "../components/ui.tsx";
import {
  clearedTtlComparisonError,
  CODEX_GUEST_OS_UNAVAILABLE,
  emptyProfileForm,
  formFromProfile,
  HOUR_MS,
  MAX_WARM_COUNT,
  MINUTE_MS,
  parseProfileDurationFieldDraft,
  parseProfileResourceDraft,
  type ProfileErrors,
  localizeProfileErrors,
  profileErrors,
  type ProfileFormValues,
  profileFromForm,
  profileUpdateMask,
  SourceKind,
} from "../forms.ts";
import {
  enumLabel,
  formatDuration,
  guestOsName,
  labels,
  vendorName,
} from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import {
  refreshRunnerProfiles,
  runnerProfilesQueryKey,
  useRunnerProfiles,
} from "../runner-profiles.ts";
import { useOpenerFocus } from "../use-opener-focus.ts";
import { getVerifiedCodexGuestOses } from "../verified-codex-guest-oses.ts";

const ALL_WORKLOADS = "all";

const KINDS = [
  WorkloadKind.GITHUB_JOB,
  WorkloadKind.AGENT_SESSION,
  WorkloadKind.DEV_SESSION,
];
// Windows stays out of the choices: OwnSand Windows guests need NONE
// networking and SandRun requires OUTBOUND, so the API rejects Windows
// profiles. A saved Windows profile still opens in the dialog and must move
// to one of these guests before it can be saved.
const GUEST_OSES = [GuestOs.LINUX, GuestOs.MACOS];
const PRIORITIES = [Priority.HIGH, Priority.NORMAL, Priority.LOW];
const RESOURCE_FIELDS = [
  ["vcpuCount", "profiles.dialog.vcpus"],
  ["memoryMib", "profiles.dialog.memory"],
  ["diskGib", "profiles.dialog.disk"],
] as const satisfies readonly (readonly [
  keyof ProfileFormValues,
  MessageKey,
])[];
const DURATION_FIELDS = [
  ["idleTtlMinutes", "profiles.dialog.idleTtl", MINUTE_MS],
  ["maxTtlHours", "profiles.dialog.maxTtl", HOUR_MS],
  ["maxQueueWaitMinutes", "profiles.dialog.maxQueueWait", MINUTE_MS],
] as const satisfies readonly (readonly [
  keyof ProfileFormValues,
  MessageKey,
  number,
])[];

/** The priority part of a profile summary, such as "priority high". */
const PRIORITY_SUMMARY = {
  [Priority.UNSPECIFIED]: "profiles.item.priority.unspecified",
  [Priority.HIGH]: "profiles.item.priority.high",
  [Priority.NORMAL]: "profiles.item.priority.normal",
  [Priority.LOW]: "profiles.item.priority.low",
} as const satisfies Record<Priority, MessageKey>;

/** Route `profiles`: runner profiles; create, change and delete for `admin`. */
export function ProfilesPage() {
  const i18n = useI18n();
  const { lang, t, rich } = i18n;
  // The catalog interpolation does not format numbers, so pass strings that
  // follow the selected language. Intl.NumberFormat formats bigint exactly.
  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const admin = can(role, Permission.ManageRunnerProfiles);
  const list = useRunnerProfiles(organizationId);
  const agentIntegrations = useAgentIntegrations(organizationId);
  const {
    integrations,
    hasTokenCycle,
    query: integrationQuery,
  } = agentIntegrations;
  const integrationsUnavailable =
    hasTokenCycle || showsFullError(integrationQuery);
  const integrationNames = useMemo(
    () =>
      new Map(
        integrationsUnavailable
          ? []
          : integrations.map((i) => [
              i.agentIntegrationId,
              t("profiles.integrationName", {
                name: i.name,
                vendor: vendorName(i.vendor, t),
              }),
            ]),
      ),
    [integrations, integrationsUnavailable, t],
  );
  const transport = useTransport();
  const remove = useMutation(RunnerProfileService.method.deleteRunnerProfile, {
    transport,
    onMutate: () => transport,
    onSuccess: async (_, { organizationId }, issuingTransport) => {
      if (organizationId === undefined) return;
      await Promise.all([
        refreshRunnerProfiles(queryClient, issuingTransport, organizationId),
        resetWorkLists(queryClient, issuingTransport, organizationId),
      ]);
    },
  });
  const [editing, setEditing] = useState<RunnerProfile | "new">();
  const [deleting, setDeleting] = useState<RunnerProfile>();
  const [workloadFilter, setWorkloadFilter] = useState<string>(ALL_WORKLOADS);
  const availableProfiles = usableQueryData(list);
  const canManageProfile = (
    profile: RunnerProfile,
    profiles: readonly RunnerProfile[] | undefined,
  ) =>
    admin &&
    profiles?.some(
      (current) => current.runnerProfileId === profile.runnerProfileId,
    ) === true;
  const editOpen =
    admin &&
    editing !== undefined &&
    (editing === "new" || canManageProfile(editing, availableProfiles));
  const deleteOpen =
    deleting !== undefined && canManageProfile(deleting, availableProfiles);
  if (editing !== undefined && !editOpen) {
    setEditing(undefined);
  }
  if (deleting !== undefined && !deleteOpen) {
    setDeleting(undefined);
  }
  const setFormOpener = useOpenerFocus(editOpen);
  const openForm = (target: RunnerProfile | "new", opener: HTMLElement) => {
    setFormOpener(opener);
    setEditing(target);
  };
  const canSubmitProfile = (profile: RunnerProfile) =>
    canManageProfile(
      profile,
      usableQueryData(
        queryClient.getQueryState<RunnerProfile[]>(
          runnerProfilesQueryKey(organizationId, transport),
        ),
      ),
    );

  return (
    <>
      <PageHeader
        title={t("profiles.title")}
        description={t("profiles.description", { label: "runs-on" })}
        action={
          admin ? (
            <Button onClick={(event) => openForm("new", event.currentTarget)}>
              {t("profiles.create")}
            </Button>
          ) : undefined
        }
      />
      {integrationQuery.error ? (
        <QueryBoundary
          query={integrationQuery}
          loading={t("profiles.loadingIntegrations")}
        >
          {() => null}
        </QueryBoundary>
      ) : null}
      <QueryBoundary
        query={list}
        loading={t("profiles.loading")}
        errorTitle={t("profiles.loadFailed")}
      >
        {(profiles) => {
          if (profiles.length === 0) {
            return (
              <SetupEmpty
                organizationId={organizationId}
                title={t("profiles.empty.title")}
                hiddenStep={admin ? undefined : SetupStep.CreateRunnerProfile}
              >
                {admin ? t("profiles.empty.admin") : t("profiles.empty.member")}
              </SetupEmpty>
            );
          }
          const filtered =
            workloadFilter === ALL_WORKLOADS
              ? profiles
              : profiles.filter(
                  (p) => String(p.workloadKind) === workloadFilter,
                );
          return (
            <>
              <div className="tabs-toolbar">
                <SegmentedControl
                  aria-label={t("profiles.filter.workloadLabel")}
                  value={workloadFilter}
                  onValueChange={(value) => {
                    if (value) setWorkloadFilter(value);
                  }}
                >
                  <SegmentedControlItem value={ALL_WORKLOADS}>
                    {t("profiles.filter.allWorkloads")}
                  </SegmentedControlItem>
                  {KINDS.map((kind) => (
                    <SegmentedControlItem key={kind} value={String(kind)}>
                      {t(labels.workloadKind[kind])}
                    </SegmentedControlItem>
                  ))}
                </SegmentedControl>
              </div>
              {filtered.length === 0 ? (
                <Empty title={t("profiles.empty.filteredTitle")}>
                  {t("profiles.empty.filteredDescription")}
                </Empty>
              ) : (
                <ul
                  className="list profile-grid"
                  aria-label={t("profiles.title")}
                >
                  {filtered.map((p) => (
                    <li
                      key={p.runnerProfileId}
                      className="list-row profile-card"
                    >
                      <div className="list-main profile-card-main">
                        <div className="profile-card-head">
                          <span className="list-title profile-title">
                            {p.name} ·{" "}
                            {t(enumLabel(labels.workloadKind, p.workloadKind))}{" "}
                            · {guestOsName(p.guestOs, t)}
                          </span>
                          <StateBadge
                            text={t(enumLabel(labels.priority, p.priority))}
                            tone={
                              p.priority === Priority.HIGH
                                ? BadgeVariant.AccentSubtle
                                : BadgeVariant.Neutral
                            }
                          />
                        </div>
                        <span className="muted profile-spec-summary">
                          {[
                            p.source.case === "ownsandTemplateId"
                              ? t("profiles.item.template", {
                                  id: p.source.value,
                                })
                              : t("profiles.item.baseImage"),
                            t("profiles.item.vcpus", {
                              count: formatNumber(p.resources?.vcpuCount ?? 0),
                            }),
                            t("profiles.item.memory", {
                              mib: formatNumber(p.resources?.memoryMib ?? 0n),
                            }),
                            t("profiles.item.disk", {
                              gib: formatNumber(p.resources?.diskGib ?? 0n),
                            }),
                            // An open enum: a priority that this console
                            // does not know reads "priority unknown".
                            t(
                              PRIORITY_SUMMARY[p.priority] ??
                                PRIORITY_SUMMARY[Priority.UNSPECIFIED],
                            ),
                            t("profiles.item.warm", {
                              count: formatNumber(p.warmCount),
                            }),
                            t("profiles.item.maxQueueWait", {
                              duration: formatDuration(p.maxQueueWait, i18n),
                            }),
                            ...(p.workloadKind === WorkloadKind.DEV_SESSION &&
                            p.maxTtl === undefined
                              ? [t("profiles.item.noMaxTtl")]
                              : []),
                          ].join(" · ")}
                        </span>
                        {p.guestOs === GuestOs.WINDOWS ? (
                          <span className="profile-warning" role="note">
                            {t("profiles.item.windowsUnsupported")}
                          </span>
                        ) : null}
                        {p.workloadKind === WorkloadKind.GITHUB_JOB &&
                        p.githubLabel !== "" ? (
                          <span className="profile-meta-chip">
                            runs-on:{" "}
                            <CopyValue
                              label={t("profiles.item.runsOnLabel", {
                                name: p.name,
                              })}
                              value={p.githubLabel}
                            />
                          </span>
                        ) : null}
                        {p.workloadKind === WorkloadKind.AGENT_SESSION ? (
                          <span className="muted profile-integration">
                            {t("profiles.item.integration", {
                              name:
                                integrationNames.get(p.agentIntegrationId) ??
                                p.agentIntegrationId,
                            })}
                          </span>
                        ) : null}
                        {p.workloadKind === WorkloadKind.DEV_SESSION ? (
                          <span className="muted">
                            {rich("profiles.item.workspace", {
                              path: (
                                <code className="profile-workspace-path">
                                  {p.workspacePath}
                                </code>
                              ),
                            })}
                          </span>
                        ) : null}
                      </div>
                      <div className="list-actions profile-card-actions">
                        <Button
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          onClick={() => void copyText(p.runnerProfileId, t)}
                        >
                          {t("profiles.copyId")}
                        </Button>
                        {admin ? (
                          <>
                            <Button
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              onClick={(event) =>
                                openForm(p, event.currentTarget)
                              }
                            >
                              {t("profiles.edit")}
                            </Button>
                            <Button
                              variant={ButtonVariant.Danger}
                              size={ButtonSize.Small}
                              onClick={() => setDeleting(p)}
                            >
                              {t("common.delete")}
                            </Button>
                          </>
                        ) : null}
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </>
          );
        }}
      </QueryBoundary>
      {editOpen && editing !== undefined ? (
        <ProfileDialog
          profile={editing === "new" ? undefined : editing}
          agentIntegrations={agentIntegrations}
          canSubmitProfile={canSubmitProfile}
          onClose={() => setEditing(undefined)}
        />
      ) : null}
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeleting(undefined)}
        title={
          deleting === undefined
            ? t("profiles.deleteDialog.titleUnnamed")
            : t("profiles.deleteDialog.title", { name: deleting.name })
        }
        description={t("profiles.deleteDialog.description")}
        confirmLabel={t("profiles.deleteDialog.confirm")}
        onConfirm={async () => {
          if (deleting === undefined || !canSubmitProfile(deleting)) return;
          await remove.mutateAsync({
            organizationId,
            runnerProfileId: deleting.runnerProfileId,
          });
        }}
      />
    </>
  );
}

/** The create and edit dialog of a runner profile. */
function ProfileDialog({
  profile,
  agentIntegrations,
  canSubmitProfile,
  onClose,
}: {
  profile: RunnerProfile | undefined;
  agentIntegrations: ReturnType<typeof useAgentIntegrations>;
  canSubmitProfile: (profile: RunnerProfile) => boolean;
  onClose: () => void;
}) {
  const i18n = useI18n();
  const { t } = i18n;
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const initial = useMemo(
    () =>
      profile === undefined ? emptyProfileForm() : formFromProfile(profile),
    [profile],
  );
  const [values, setValues] = useState<ProfileFormValues>(initial);
  const [errors, setErrors] = useState<ProfileErrors>({});
  const warmCountDraft = useRef<NumberInputDraft>(null);
  const { integrations, hasNextPage, hasTokenCycle, isLoadingMore, query } =
    agentIntegrations;
  const transport = useTransport();
  const createProfile = useMutation(
    RunnerProfileService.method.createRunnerProfile,
    {
      transport,
      // Keep the issuing transport so a late response refreshes its own cache.
      onMutate: () => transport,
      onSuccess: (_, { organizationId }, issuingTransport) =>
        organizationId === undefined
          ? undefined
          : refreshRunnerProfiles(
              queryClient,
              issuingTransport,
              organizationId,
            ),
    },
  );
  const updateProfile = useMutation(
    RunnerProfileService.method.updateRunnerProfile,
    {
      transport,
      // Keep the issuing transport so a late response invalidates its own cache.
      onMutate: () => transport,
      onSuccess: async (_, { organizationId }, issuingTransport) => {
        await Promise.all([
          organizationId === undefined
            ? undefined
            : refreshRunnerProfiles(
                queryClient,
                issuingTransport,
                organizationId,
              ),
          // A rename changes the profile name that Dev Sessions rows show.
          organizationId === undefined
            ? undefined
            : invalidateOrganizationDevSessions(
                queryClient,
                organizationId,
                issuingTransport,
              ),
        ]);
      },
    },
  );
  const set = <K extends keyof ProfileFormValues>(
    key: K,
    value: ProfileFormValues[K],
  ) => {
    setValues((v) => ({ ...v, [key]: value }));
    setErrors((e) => ({
      ...e,
      [key]: undefined,
    }));
  };
  // The workspace path message was computed for the previous Guest OS, so it
  // no longer describes the draft. The draft path stays; the next save checks
  // it against the selected Guest OS.
  const setGuestOs = (guestOs: GuestOs) => {
    set("guestOs", guestOs);
    setErrors((e) => ({ ...e, workspacePath: undefined }));
  };
  const integrationsUnavailable = hasTokenCycle || showsFullError(query);
  const integrationVendor = (id: string) =>
    integrationsUnavailable
      ? undefined
      : integrations.find((i) => i.agentIntegrationId === id)?.vendor;
  const vendor = integrationVendor(values.agentIntegrationId);
  const agentSession = values.workloadKind === WorkloadKind.AGENT_SESSION;
  const codexGuestOses = getVerifiedCodexGuestOses();
  const guestOsOptions =
    agentSession && vendor === AgentVendor.OPENAI_CODEX
      ? codexGuestOses
      : GUEST_OSES;
  const guestOsUnavailable = guestOsOptions.length === 0;
  const setAgentSelection = (
    workloadKind: WorkloadKind,
    integrationId: string,
  ) => {
    setValues((current) => ({
      ...current,
      workloadKind,
      agentIntegrationId: integrationId,
      guestOs:
        workloadKind === WorkloadKind.AGENT_SESSION &&
        integrationVendor(integrationId) === AgentVendor.OPENAI_CODEX &&
        !codexGuestOses.includes(current.guestOs)
          ? GuestOs.UNSPECIFIED
          : current.guestOs,
    }));
    setErrors((current) => ({
      ...current,
      workloadKind: undefined,
      agentIntegrationId: undefined,
      guestOs: undefined,
      sourceKind: undefined,
      maxQueueWaitMinutes: undefined,
    }));
  };
  const creating = profile === undefined;
  // Translate at render so the errors follow the selected language.
  const errorText = localizeProfileErrors(errors, i18n);

  return (
    <FormDialog
      open
      wide
      onOpenChange={(open) => !open && onClose()}
      title={
        creating
          ? t("profiles.dialog.createTitle")
          : t("profiles.dialog.editTitle", { name: profile.name })
      }
      description={
        creating
          ? t("profiles.dialog.createDescription")
          : t("profiles.dialog.editDescription")
      }
      submitLabel={
        creating ? t("profiles.dialog.createSubmit") : t("common.saveChanges")
      }
      submitDisabled={
        agentSession &&
        (query.isPending ||
          integrationsUnavailable ||
          (values.agentIntegrationId !== "" && vendor === undefined) ||
          guestOsUnavailable)
      }
      onSubmit={async (opening) => {
        if (!can(role, Permission.ManageRunnerProfiles)) return;
        if (profile !== undefined && !canSubmitProfile(profile)) return;
        const submitted = warmCountDraft.current?.isInvalid()
          ? { ...values, warmCount: null }
          : values;
        const found = profileErrors(submitted, vendor);
        if (Object.keys(found).length > 0) {
          setErrors(found);
          return;
        }
        if (creating) {
          await createProfile.mutateAsync({
            organizationId,
            profile: profileFromForm(submitted),
          });
        } else {
          const mask = profileUpdateMask(initial, submitted);
          if (mask.paths.length > 0) {
            await updateProfile.mutateAsync({
              organizationId,
              runnerProfileId: profile.runnerProfileId,
              profile: profileFromForm(submitted),
              updateMask: mask,
            });
          }
        }
        if (opening.isCurrent()) onClose();
      }}
    >
      <TextField
        label={t("profiles.dialog.name")}
        description={t("profiles.dialog.nameDescription", {
          label: "sandrun-<name>",
        })}
        value={values.name}
        onValueChange={(v) => set("name", v)}
        error={errorText.name}
        autoFocus
        maxLength={40}
        autoComplete="off"
      />
      <div className="field-row">
        <Select
          label={t("profiles.dialog.workloadKind")}
          value={String(values.workloadKind)}
          onValueChange={(v) =>
            v &&
            setAgentSelection(
              Number(v) as WorkloadKind,
              values.agentIntegrationId,
            )
          }
          disabled={!creating}
        >
          {KINDS.map((k) => (
            <SelectOption key={k} value={String(k)}>
              {t(labels.workloadKind[k])}
            </SelectOption>
          ))}
        </Select>
        <Select
          label={t("common.column.guestOs")}
          value={
            guestOsOptions.includes(values.guestOs)
              ? String(values.guestOs)
              : null
          }
          placeholder={
            guestOsUnavailable
              ? t("profiles.dialog.guestOsUnavailable")
              : t("profiles.dialog.guestOsPlaceholder")
          }
          onValueChange={(v) => v && setGuestOs(Number(v) as GuestOs)}
          disabled={guestOsUnavailable}
          description={
            guestOsUnavailable
              ? t(CODEX_GUEST_OS_UNAVAILABLE)
              : t("profiles.dialog.guestOsWindowsNotice")
          }
          error={errorText.guestOs}
        >
          {guestOsOptions.map((g) => (
            <SelectOption key={g} value={String(g)}>
              {guestOsName(g, t)}
            </SelectOption>
          ))}
        </Select>
      </div>
      {agentSession ? (
        <QueryBoundary
          query={query}
          loading={t("profiles.loadingIntegrations")}
        >
          {() => (
            <>
              {isLoadingMore ? (
                <Loading label={t("profiles.loadingIntegrations")} />
              ) : null}
              {!creating &&
              values.agentIntegrationId !== "" &&
              vendor === undefined &&
              !hasNextPage &&
              !query.isFetching &&
              query.error === null ? (
                <div className="notice notice-error" role="alert">
                  <p>{t("profiles.dialog.savedIntegrationMissing")}</p>
                </div>
              ) : null}
              <Select
                label={t("profiles.dialog.agentIntegration")}
                value={
                  values.agentIntegrationId === ""
                    ? null
                    : values.agentIntegrationId
                }
                onValueChange={(v) =>
                  v && setAgentSelection(values.workloadKind, v)
                }
                error={errorText.agentIntegrationId}
                disabled={!creating || hasTokenCycle}
              >
                {integrations.map((i) => (
                  <SelectOption
                    key={i.agentIntegrationId}
                    value={i.agentIntegrationId}
                  >
                    {t("profiles.integrationName", {
                      name: i.name,
                      vendor: vendorName(i.vendor, t),
                    })}
                  </SelectOption>
                ))}
              </Select>
            </>
          )}
        </QueryBoundary>
      ) : null}
      {values.workloadKind === WorkloadKind.DEV_SESSION ? (
        <TextField
          label={t("profiles.dialog.workspacePath")}
          description={t("profiles.dialog.workspacePathDescription")}
          value={values.workspacePath}
          onValueChange={(v) => set("workspacePath", v)}
          error={errorText.workspacePath}
          required
          autoComplete="off"
          placeholder={
            values.guestOs === GuestOs.WINDOWS ? "C:\\work" : "/home/dev/work"
          }
        />
      ) : null}
      <div className="field-row">
        <Select
          label={t("profiles.dialog.source")}
          value={values.sourceKind}
          onValueChange={(v) => v && set("sourceKind", v as SourceKind)}
          error={errorText.sourceKind}
        >
          <SelectOption value={SourceKind.BaseImage}>
            {t("profiles.dialog.sourceBaseImage")}
          </SelectOption>
          <SelectOption value={SourceKind.Template}>
            {t("profiles.dialog.sourceTemplate")}
          </SelectOption>
        </Select>
        {values.sourceKind === SourceKind.Template ? (
          <TextField
            label={t("profiles.dialog.templateId")}
            value={values.templateId}
            onValueChange={(v) => set("templateId", v)}
            error={errorText.templateId}
            autoComplete="off"
          />
        ) : null}
      </div>
      <div className="field-row">
        {RESOURCE_FIELDS.map(([field, label]) => (
          <TextField
            key={field}
            label={t(label)}
            type="number"
            inputMode="decimal"
            step="any"
            defaultValue={String(initial[field] ?? "")}
            onChange={(event) =>
              set(field, parseProfileResourceDraft(event.currentTarget.value))
            }
            error={errorText[field]}
          />
        ))}
      </div>
      <div className="field-row">
        {DURATION_FIELDS.map(([field, label, unitMs]) => (
          <TextField
            key={field}
            label={t(label)}
            type="number"
            inputMode="decimal"
            step="any"
            defaultValue={String(initial[field] ?? "")}
            onChange={(event) => {
              // The browser reports text that is no number as an empty value.
              // Keep it apart from a cleared field, which has a meaning for the
              // maximum TTL of a dev session profile.
              const { validity, value } = event.currentTarget;
              const next =
                value === "" && validity.badInput
                  ? Number.NaN
                  : parseProfileDurationFieldDraft(
                      value,
                      unitMs,
                      initial[field],
                    );
              set(field, next);
              // The idle-versus-maximum comparison error belongs to the idle
              // field, so correcting the other field must clear it too.
              setErrors((e) =>
                clearedTtlComparisonError(e, { ...values, [field]: next }),
              );
            }}
            description={
              field === "maxTtlHours" &&
              values.workloadKind === WorkloadKind.DEV_SESSION
                ? t("profiles.dialog.maxTtlDevSessionDescription")
                : undefined
            }
            error={errorText[field]}
          />
        ))}
      </div>
      <div className="field-row">
        <Select
          label={t("common.column.priority")}
          value={String(values.priority)}
          onValueChange={(v) => v && set("priority", Number(v) as Priority)}
        >
          {creating ? (
            // Only CreateRunnerProfile resolves UNSPECIFIED to the default
            // of the workload kind; UpdateRunnerProfile requires a priority.
            <SelectOption value={String(Priority.UNSPECIFIED)}>
              {t("profiles.dialog.priorityDefault")}
            </SelectOption>
          ) : null}
          {PRIORITIES.map((p) => (
            <SelectOption key={p} value={String(p)}>
              {t(labels.priority[p])}
            </SelectOption>
          ))}
        </Select>
        <NumberInput
          label={t("profiles.dialog.warmCount")}
          description={t("profiles.dialog.warmCountDescription")}
          decrementLabel={t("common.decrease")}
          incrementLabel={t("common.increase")}
          value={values.warmCount}
          onValueChange={(v) => set("warmCount", v)}
          draftRef={warmCountDraft}
          validateDraftBounds
          min={0}
          max={MAX_WARM_COUNT}
          error={errorText.warmCount}
        />
      </div>
      <p className="muted">
        {t("profiles.dialog.network", {
          mode: t(labels.networkMode[NetworkMode.OUTBOUND]),
        })}
      </p>
    </FormDialog>
  );
}
