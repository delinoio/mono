// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import { useIsMutating, useQueryClient } from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { NumberInput, type NumberInputDraft } from "delino-ui/number-input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import {
  GuestOs,
  NetworkMode,
  Priority,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type RunnerProfile,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  invalidateOrganizationCapacity,
  invalidateOrganizationDevSessions,
  refreshAuditEventsAfterWrite,
  resetWorkLists,
} from "../api.ts";
import { SetupEmpty, SetupStep } from "../components/setup.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  copyText,
  CopyValue,
  Empty,
  FormDialog,
  PageHeader,
  QueryBoundary,
  StateBadge,
  usableQueryData,
} from "../components/ui.tsx";
import {
  updatedTtlErrors,
  emptyProfileForm,
  formatDurationText,
  formFromProfile,
  HOUR_MS,
  MAX_PROFILE_NAME_LENGTH,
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
  requiresBaseImage,
  readNumberText,
  recheckedTtlErrors,
  SourceKind,
  SUPPORTED_GUEST_OSES,
} from "../forms.ts";
import { enumLabel, formatDuration, guestOsName, labels } from "../format.ts";
import { type MessageKey, useI18n, useLatestTranslate } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import {
  refreshRunnerProfiles,
  runnerProfilesQueryKey,
  useRunnerProfiles,
} from "../runner-profiles.ts";
import { FilterParam, useListFilters } from "../use-list-filters.ts";
import { useOpenerFocus } from "../use-opener-focus.ts";

const ALL_WORKLOADS = "all";

const KINDS = [WorkloadKind.GITHUB_JOB, WorkloadKind.DEV_SESSION];

/**
 * How far to keep a segmented item inside its strip: the 4px forced-colors
 * focus outline (a 2px ring with a 2px offset) plus 1px for subpixel rounding.
 */
const SEGMENT_FOCUS_REACH = 5;

function WorkloadFilter({
  value,
  onValueChange,
}: {
  value: string;
  onValueChange: (value: string | null) => void;
}) {
  const { t, lang } = useI18n();
  const strip = useRef<HTMLDivElement>(null);

  // A compact strip scrolls horizontally, so the selected segment can sit
  // outside it. Reveal keyboard focus and selection changes inside the strip
  // only, without moving the page vertically.
  useLayoutEffect(() => {
    const element = strip.current;
    if (!element) return;
    const reveal = (segment: Element | null) => {
      if (!segment) return;
      const view = element.getBoundingClientRect();
      const item = segment.getBoundingClientRect();
      const delta = Math.min(
        item.left - SEGMENT_FOCUS_REACH - view.left,
        Math.max(0, item.right + SEGMENT_FOCUS_REACH - view.right),
      );
      if (delta !== 0) element.scrollLeft += delta;
    };
    const revealSelected = () => {
      const selected = element.querySelector(
        '[role="radio"][aria-checked="true"]',
      );
      if (selected) reveal(selected);
    };
    const onFocusIn = (event: FocusEvent) => {
      if (
        event.target instanceof Element &&
        event.target.matches('[role="radio"]')
      ) {
        reveal(event.target);
      }
    };
    revealSelected();
    element.addEventListener("focusin", onFocusIn);
    const resize =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(revealSelected);
    resize?.observe(element);
    return () => {
      element.removeEventListener("focusin", onFocusIn);
      resize?.disconnect();
    };
  }, [value, lang]);

  return (
    <div className="tabs-toolbar" ref={strip}>
      <SegmentedControl
        aria-label={t("profiles.filter.workloadLabel")}
        value={value}
        onValueChange={onValueChange}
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
  );
}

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

/** The priority part of a profile summary, such as "high priority". */
const PRIORITY_SUMMARY = {
  [Priority.UNSPECIFIED]: "profiles.item.priority.unspecified",
  [Priority.HIGH]: "profiles.item.priority.high",
  [Priority.NORMAL]: "profiles.item.priority.normal",
  [Priority.LOW]: "profiles.item.priority.low",
} as const satisfies Record<Priority, MessageKey>;

/** Route `profiles`: runner profiles; create, change and delete for `admin`. */
export function ProfilesPage() {
  const i18n = useI18n();
  const { lang, t, rich, plural } = i18n;
  // Profile creation can finish after a language change or navigation, so
  // the provider holds the translator, not this component.
  const translateOnCompletion = useLatestTranslate();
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
  const transport = useTransport();
  // Only the ID is kept: the confirmation names the profile as the current list
  // has it, not as it was when the dialog opened.
  const [deletingId, setDeletingId] = useState<string>();
  // The mutation cache survives a closed dialog and navigation, so a reopened
  // confirmation of the same profile stays locked while its request runs.
  const deleteInput =
    deletingId === undefined
      ? undefined
      : { organizationId, runnerProfileId: deletingId };
  const deleteMutationKey = createConnectQueryKey({
    schema: RunnerProfileService.method.deleteRunnerProfile,
    input: deleteInput,
    transport,
    cardinality: "finite",
  });
  const deleteFilter = { mutationKey: deleteMutationKey, exact: true };
  const deletePending = useIsMutating(deleteFilter) > 0;
  const remove = useMutation(RunnerProfileService.method.deleteRunnerProfile, {
    mutationKey: deleteMutationKey,
    transport,
    onMutate: () => transport,
    onSuccess: async (
      _,
      { organizationId, runnerProfileId },
      issuingTransport,
    ) => {
      if (organizationId === undefined || runnerProfileId === undefined) return;
      await Promise.all([
        // The cached list drops the deleted profile first, so a failed
        // refetch does not keep its card and management actions.
        refreshRunnerProfiles(queryClient, issuingTransport, organizationId, {
          deletedId: runnerProfileId,
        }),
        resetWorkLists(queryClient, issuingTransport, organizationId),
        invalidateOrganizationCapacity(
          queryClient,
          issuingTransport,
          organizationId,
        ),
        refreshAuditEventsAfterWrite(
          queryClient,
          issuingTransport,
          organizationId,
        ),
      ]);
    },
  });
  const [editing, setEditing] = useState<RunnerProfile | "new">();
  // A failed clipboard write asks the user to copy the identifier from the
  // page, so show the full value on the card of the last failed copy.
  const [copyFailedId, setCopyFailedId] = useState<string>();
  const filters = useListFilters();
  const workloadFilter =
    filters.readChoice(FilterParam.Kind, KINDS) ?? ALL_WORKLOADS;
  // Creating from a workload filter starts with that workload, so the new
  // profile does not land hidden behind the filter.
  const createWorkloadKind =
    KINDS.find((kind) => String(kind) === workloadFilter) ??
    WorkloadKind.GITHUB_JOB;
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
  const deleteTarget = availableProfiles?.find(
    (p) => p.runnerProfileId === deletingId,
  );
  const deleteOpen = admin && deleteTarget !== undefined;
  if (editing !== undefined && !editOpen) {
    setEditing(undefined);
  }
  if (deletingId !== undefined && !deleteOpen) {
    setDeletingId(undefined);
  }
  const setFormOpener = useOpenerFocus(editOpen);
  const openForm = (target: RunnerProfile | "new", opener: HTMLElement) => {
    setFormOpener(opener);
    setEditing(target);
  };
  // The delete dialog stays mounted, but its opener leaves the page when the
  // delete succeeds, so the focus needs the page heading as a fallback.
  const setDeleteOpener = useOpenerFocus(deleteOpen);
  const openDelete = (profileId: string, opener: HTMLElement) => {
    setDeleteOpener(opener);
    setDeletingId(profileId);
  };
  const copyProfileId = async (profileId: string) => {
    setCopyFailedId((await copyText(profileId, t)) ? undefined : profileId);
  };

  const profileCreated = (profile: RunnerProfile) => {
    const kind = KINDS.includes(profile.workloadKind)
      ? String(profile.workloadKind)
      : undefined;
    // A filter for another workload kind would hide the new card. Switch to
    // the created kind, or to all profiles when the kind is unknown.
    if (
      workloadFilter !== ALL_WORKLOADS &&
      workloadFilter !== String(profile.workloadKind)
    ) {
      filters.write({ [FilterParam.Kind]: kind });
    }
    toast.success(
      translateOnCompletion("profiles.created", { name: profile.name }),
    );
  };
  const currentProfile = (profile: RunnerProfile) =>
    admin
      ? usableQueryData(
          queryClient.getQueryState<RunnerProfile[]>(
            runnerProfilesQueryKey(organizationId, transport),
          ),
        )?.find((p) => p.runnerProfileId === profile.runnerProfileId)
      : undefined;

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
                onCreateProfile={
                  admin ? (opener) => openForm("new", opener) : undefined
                }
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
              <WorkloadFilter
                value={workloadFilter}
                onValueChange={(value) => {
                  if (!value) return;
                  filters.write({
                    [FilterParam.Kind]:
                      value === ALL_WORKLOADS ? undefined : value,
                  });
                }}
              />
              {filtered.length === 0 ? (
                <Empty title={t("profiles.empty.filteredTitle")}>
                  {admin
                    ? t("profiles.empty.filteredDescription")
                    : t("profiles.empty.filteredMemberDescription")}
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
                              : p.source.case === "baseImage"
                                ? t("profiles.item.baseImage")
                                : t("profiles.item.sourceUnknown"),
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
                            // does not know reads "unknown priority".
                            t(
                              PRIORITY_SUMMARY[p.priority] ??
                                PRIORITY_SUMMARY[Priority.UNSPECIFIED],
                            ),
                            p.workloadKind === WorkloadKind.GITHUB_JOB
                              ? plural(
                                  "profiles.item.warmPerInstallation",
                                  p.warmCount,
                                  {
                                    count: formatNumber(p.warmCount),
                                  },
                                )
                              : plural("profiles.item.warm", p.warmCount, {
                                  count: formatNumber(p.warmCount),
                                }),
                            t("profiles.item.idleTtl", {
                              duration: formatDuration(p.idleTtl, i18n),
                            }),
                            p.maxTtl === undefined
                              ? t("profiles.item.noMaxTtl")
                              : t("profiles.item.maxTtl", {
                                  duration: formatDuration(p.maxTtl, i18n),
                                }),
                            t("profiles.item.maxQueueWait", {
                              duration: formatDuration(p.maxQueueWait, i18n),
                            }),
                          ].join(" · ")}
                        </span>
                        {p.guestOs === GuestOs.WINDOWS ? (
                          <span className="profile-warning" role="note">
                            {admin
                              ? t("profiles.item.windowsUnsupported")
                              : t("profiles.item.windowsUnsupportedMember")}
                          </span>
                        ) : null}
                        {p.workloadKind === WorkloadKind.GITHUB_JOB &&
                        p.githubLabel !== "" ? (
                          <span className="profile-meta-chip">
                            runs-on:{" "}
                            <CopyValue
                              label={(translate) =>
                                translate("profiles.item.runsOnLabel", {
                                  name: p.name,
                                })
                              }
                              value={p.githubLabel}
                            />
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
                        {copyFailedId === p.runnerProfileId ? (
                          <span
                            className="profile-warning profile-copy-fallback"
                            role="note"
                          >
                            <code>{p.runnerProfileId}</code>
                          </span>
                        ) : null}
                      </div>
                      <div className="list-actions profile-card-actions">
                        <Button
                          variant={ButtonVariant.Secondary}
                          size={ButtonSize.Small}
                          aria-label={t("profiles.action.copyId", {
                            name: p.name,
                          })}
                          onClick={() => void copyProfileId(p.runnerProfileId)}
                        >
                          {t("profiles.copyId")}
                        </Button>
                        {admin ? (
                          <>
                            <Button
                              variant={ButtonVariant.Secondary}
                              size={ButtonSize.Small}
                              aria-label={t("profiles.action.edit", {
                                name: p.name,
                              })}
                              onClick={(event) =>
                                openForm(p, event.currentTarget)
                              }
                            >
                              {t("profiles.edit")}
                            </Button>
                            <Button
                              variant={ButtonVariant.Danger}
                              size={ButtonSize.Small}
                              aria-label={t("profiles.action.delete", {
                                name: p.name,
                              })}
                              onClick={(event) =>
                                openDelete(
                                  p.runnerProfileId,
                                  event.currentTarget,
                                )
                              }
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
          defaultWorkloadKind={createWorkloadKind}
          currentProfile={currentProfile}
          onCreated={profileCreated}
          onClose={() => setEditing(undefined)}
        />
      ) : null}
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeletingId(undefined)}
        title={
          deleteTarget === undefined
            ? t("profiles.deleteDialog.titleUnnamed")
            : t("profiles.deleteDialog.title", { name: deleteTarget.name })
        }
        description={t("profiles.deleteDialog.description")}
        confirmLabel={t("profiles.deleteDialog.confirm")}
        confirmDisabled={deletePending}
        onConfirm={async () => {
          if (
            deleteInput === undefined ||
            deleteTarget === undefined ||
            queryClient.isMutating(deleteFilter) > 0 ||
            !currentProfile(deleteTarget)
          )
            return;
          await remove.mutateAsync(deleteInput);
        }}
      />
    </>
  );
}

/** The create and edit dialog of a runner profile. */
function ProfileDialog({
  profile,
  defaultWorkloadKind,
  currentProfile,
  onCreated,
  onClose,
}: {
  profile: RunnerProfile | undefined;
  defaultWorkloadKind: WorkloadKind;
  currentProfile: (profile: RunnerProfile) => RunnerProfile | undefined;
  onCreated: (profile: RunnerProfile) => void;
  onClose: () => void;
}) {
  const i18n = useI18n();
  const { lang, t } = i18n;
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const initial = useMemo(
    () =>
      profile === undefined
        ? { ...emptyProfileForm(), workloadKind: defaultWorkloadKind }
        : formFromProfile(profile),
    [profile, defaultWorkloadKind],
  );
  const [values, setValues] = useState<ProfileFormValues>(initial);
  // A template belongs to one guest OS. After a conflict, validate the
  // pair together and keep the opening snapshot for unrelated fields.
  const [savedTemplate, setSavedTemplate] =
    useState<Pick<ProfileFormValues, "guestOs" | "templateId">>();
  const before =
    savedTemplate === undefined
      ? initial
      : {
          ...initial,
          sourceKind: SourceKind.Template,
          ...savedTemplate,
        };
  const [errors, setErrors] = useState<ProfileErrors>({});
  const warmCountDraft = useRef<NumberInputDraft>(null);
  const workspacePathLineBreak = useRef(false);
  const workspacePathField = useRef<HTMLDivElement>(null);
  const transport = useTransport();
  const createProfile = useMutation(
    RunnerProfileService.method.createRunnerProfile,
    { transport },
  );
  const updateProfile = useMutation(
    RunnerProfileService.method.updateRunnerProfile,
    { transport },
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
  const setWorkspacePath = (workspacePath: string) => {
    workspacePathLineBreak.current = false;
    set("workspacePath", workspacePath);
  };
  // A single-line input turns a line feed into a space before React receives
  // the change, so the workspace path validator never sees the line feed.
  // Reject the insertion and keep the text the field held before it.
  useEffect(() => {
    const field = workspacePathField.current;
    if (field === null) return;
    const rejectLineBreak = (event: Event) => {
      const text =
        event.type === "paste"
          ? (event as ClipboardEvent).clipboardData?.getData("text/plain")
          : (event as InputEvent).data;
      if (text == null || !/[\r\n]/.test(text)) return;
      event.preventDefault();
      workspacePathLineBreak.current = true;
      setErrors((e) => ({
        ...e,
        workspacePath: ["profiles.form.workspacePath.invalidCharacter"],
      }));
    };
    field.addEventListener("beforeinput", rejectLineBreak, true);
    field.addEventListener("paste", rejectLineBreak, true);
    return () => {
      field.removeEventListener("beforeinput", rejectLineBreak, true);
      field.removeEventListener("paste", rejectLineBreak, true);
    };
  }, [values.workloadKind]);
  // The workspace path and inherited template messages were computed for the
  // previous Guest OS, so they no longer describe the draft. The draft values
  // stay; the next save checks them against the selected Guest OS.
  const setGuestOs = (guestOs: GuestOs) => {
    set("guestOs", guestOs);
    setErrors((e) => ({
      ...e,
      workspacePath: undefined,
      templateId:
        e.templateId?.[0] === "profiles.form.templateGuestOsMismatch"
          ? undefined
          : e.templateId,
    }));
  };
  const setWorkloadKind = (workloadKind: WorkloadKind) => {
    set("workloadKind", workloadKind);
    setErrors((e) => recheckedTtlErrors(e, { ...values, workloadKind }));
  };
  const submittedValues = (): ProfileFormValues =>
    warmCountDraft.current?.isInvalid()
      ? { ...values, warmCount: null }
      : values;
  const creating = profile === undefined;
  // Translate at render so the errors follow the selected language.
  const errorText = localizeProfileErrors(errors, i18n);

  return (
    <FormDialog
      open
      wide
      onOpenChange={(open) => !open && onClose()}
      // The API rejects a duplicate profile name with `AlreadyExists`.
      conflictValue={values.name}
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
      validate={() => {
        const submitted = submittedValues();
        const found = profileErrors(
          submitted,
          warmCountDraft.current?.hasFraction(),
          profile === undefined ? undefined : before,
        );
        const current = profile && currentProfile(profile);
        if (
          current?.source.case === "ownsandTemplateId" &&
          (requiresBaseImage(before, submitted) ||
            (savedTemplate !== undefined &&
              submitted.sourceKind === SourceKind.Unknown))
        ) {
          const templateId = current.source.value;
          setSavedTemplate({ guestOs: current.guestOs, templateId });
          setValues({
            ...values,
            sourceKind: SourceKind.Unknown,
            templateId,
          });
          found.sourceKind = [
            "profiles.form.sourceChanged",
            { id: templateId },
          ];
        }
        if (
          workspacePathLineBreak.current &&
          submitted.workloadKind === WorkloadKind.DEV_SESSION
        ) {
          found.workspacePath = [
            "profiles.form.workspacePath.invalidCharacter",
          ];
        }
        if (Object.keys(found).length === 0) return true;
        setErrors(found);
        return false;
      }}
      onSubmit={async (opening, submission) => {
        if (!can(role, Permission.ManageRunnerProfiles)) return;
        if (profile !== undefined && !currentProfile(profile)) return;
        const submitted = submittedValues();
        if (creating) {
          const { profile: created } = await createProfile.mutateAsync({
            organizationId,
            profile: profileFromForm(submitted),
          });
          submission.saved();
          await Promise.all([
            refreshRunnerProfiles(queryClient, transport, organizationId),
            refreshAuditEventsAfterWrite(
              queryClient,
              transport,
              organizationId,
            ),
          ]);
          if (opening.isCurrent()) {
            if (created !== undefined) onCreated(created);
            onClose();
          }
          return;
        } else {
          const mask = profileUpdateMask(before, submitted);
          if (mask.paths.length > 0) {
            const requireBaseImage = requiresBaseImage(before, submitted);
            const { profile: updated } = await updateProfile
              .mutateAsync({
                organizationId,
                runnerProfileId: profile.runnerProfileId,
                profile: profileFromForm(submitted),
                updateMask: mask,
                requireBaseImage,
              })
              .catch(async (error: unknown) => {
                if (
                  requireBaseImage &&
                  ConnectError.from(error).code === Code.FailedPrecondition
                ) {
                  await refreshRunnerProfiles(
                    queryClient,
                    transport,
                    organizationId,
                  );
                }
                throw error;
              });
            submission.saved();
            await Promise.all([
              // The cached list takes the returned profile first, so a failed
              // refetch does not reopen the edit dialog with the old values.
              refreshRunnerProfiles(
                queryClient,
                transport,
                organizationId,
                updated === undefined ? undefined : { written: updated },
              ),
              // A rename changes the profile name that Dev Sessions rows show.
              invalidateOrganizationDevSessions(
                queryClient,
                organizationId,
                transport,
              ),
              refreshAuditEventsAfterWrite(
                queryClient,
                transport,
                organizationId,
              ),
            ]);
          }
        }
        if (opening.isCurrent()) onClose();
      }}
    >
      {(conflict) => (
        <>
          <TextField
            label={t("profiles.dialog.name")}
            description={t("profiles.dialog.nameDescription", {
              label: "sandrun-<name>",
              max: MAX_PROFILE_NAME_LENGTH,
            })}
            value={values.name}
            onValueChange={(v) => set("name", v)}
            error={errorText.name ?? conflict}
            autoFocus
            autoComplete="off"
            required
          />
          <div className="field-row">
            <Select
              label={t("profiles.dialog.workloadKind")}
              value={String(values.workloadKind)}
              onValueChange={(v) =>
                v && setWorkloadKind(Number(v) as WorkloadKind)
              }
              disabled={!creating}
            >
              {/* A workload kind that this console does not offer, such as
                  one from a newer server, still needs an option. Otherwise
                  the closed select shows its number. */}
              {KINDS.includes(values.workloadKind) ? null : (
                <SelectOption value={String(values.workloadKind)} disabled>
                  {t(enumLabel(labels.workloadKind, values.workloadKind))}
                </SelectOption>
              )}
              {KINDS.map((k) => (
                <SelectOption key={k} value={String(k)}>
                  {t(labels.workloadKind[k])}
                </SelectOption>
              ))}
            </Select>
            <Select
              label={t("common.column.guestOs")}
              value={
                SUPPORTED_GUEST_OSES.includes(values.guestOs)
                  ? String(values.guestOs)
                  : null
              }
              placeholder={t("profiles.dialog.guestOsPlaceholder")}
              description={t("profiles.dialog.guestOsWindowsNotice")}
              onValueChange={(v) => v && setGuestOs(Number(v) as GuestOs)}
              error={errorText.guestOs}
            >
              {SUPPORTED_GUEST_OSES.map((g) => (
                <SelectOption key={g} value={String(g)}>
                  {guestOsName(g, t)}
                </SelectOption>
              ))}
            </Select>
          </div>
          {values.workloadKind === WorkloadKind.DEV_SESSION ? (
            <div ref={workspacePathField}>
              <TextField
                label={t("profiles.dialog.workspacePath")}
                description={t("profiles.dialog.workspacePathDescription")}
                value={values.workspacePath}
                onValueChange={setWorkspacePath}
                error={errorText.workspacePath}
                required
                autoComplete="off"
                placeholder={
                  values.guestOs === GuestOs.WINDOWS
                    ? "C:\\work"
                    : "/home/dev/work"
                }
              />
            </div>
          ) : null}
          <div className="field-row">
            <Select
              label={t("profiles.dialog.source")}
              // A saved profile with a source this console does not know shows
              // no selected source until the administrator picks one.
              value={
                values.sourceKind === SourceKind.Unknown
                  ? null
                  : values.sourceKind
              }
              placeholder={t("profiles.dialog.sourcePlaceholder")}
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
                // A text field: a number input follows the browser locale, not
                // the console language, and can drop a decimal comma.
                inputMode="decimal"
                autoComplete="off"
                defaultValue={String(initial[field] ?? "")}
                required
                onChange={(event) => {
                  const draft = readNumberText(event.currentTarget.value, lang);
                  set(
                    field,
                    draft === undefined
                      ? Number.NaN
                      : parseProfileResourceDraft(draft),
                  );
                }}
                error={errorText[field]}
              />
            ))}
          </div>
          <div className="field-row">
            {DURATION_FIELDS.map(([field, label, unitMs]) => (
              <TextField
                key={field}
                label={t(label)}
                // A text field: a number input follows the browser locale, not the
                // console language, and hides text that is no number.
                inputMode="decimal"
                autoComplete="off"
                defaultValue={formatDurationText(initial[field], lang)}
                required={
                  field !== "maxTtlHours" ||
                  values.workloadKind !== WorkloadKind.DEV_SESSION
                }
                onChange={(event) => {
                  // Text that is no number is not an empty field, which has a
                  // meaning for the maximum TTL of a dev session profile.
                  const draft = readNumberText(event.currentTarget.value, lang);
                  const next =
                    draft === undefined
                      ? Number.NaN
                      : parseProfileDurationFieldDraft(
                          draft,
                          unitMs,
                          initial[field],
                        );
                  setValues((v) => ({ ...v, [field]: next }));
                  setErrors((e) =>
                    updatedTtlErrors(e, field, { ...values, [field]: next }),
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
              {/* A priority without an option, such as one from a newer server
                  or UNSPECIFIED on an existing profile, still needs an option.
                  Otherwise the closed select shows its number. */}
              {PRIORITIES.includes(values.priority) ||
              (creating && values.priority === Priority.UNSPECIFIED) ? null : (
                <SelectOption value={String(values.priority)} disabled>
                  {t(enumLabel(labels.priority, values.priority))}
                </SelectOption>
              )}
              {PRIORITIES.map((p) => (
                <SelectOption key={p} value={String(p)}>
                  {t(labels.priority[p])}
                </SelectOption>
              ))}
            </Select>
            <NumberInput
              label={t("profiles.dialog.warmCount")}
              description={
                values.workloadKind === WorkloadKind.GITHUB_JOB
                  ? t("profiles.dialog.warmCountDescriptionPerInstallation")
                  : t("profiles.dialog.warmCountDescription")
              }
              decrementLabel={t("common.decrease")}
              incrementLabel={t("common.increase")}
              value={values.warmCount}
              onValueChange={(v) => set("warmCount", v)}
              // An out-of-bounds draft changes no numeric value, so a draft that
              // returns to the stored value emits only a draft change.
              onDraftChange={(invalid) => {
                if (!invalid) {
                  setErrors((e) => ({ ...e, warmCount: undefined }));
                }
              }}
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
        </>
      )}
    </FormDialog>
  );
}
