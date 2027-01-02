// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import { shortIdText } from "delino-ui/short-id";
import { StatCard, StatGrid } from "delino-ui/stat-card";
import { RunnerState, WorkloadKind } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  type ListRunnersResponse,
  type Runner,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { useMemo, useRef, useState } from "react";
import {
  refreshAuditEventsAfterWrite,
  invalidateServices,
  PAGE_SIZE,
} from "../api.ts";
import {
  hasRepeatedContinuation,
  nextPageTokenUnlessRepeated,
  uniqueRows,
} from "../../../../src/shared/pagination.ts";
import {
  deletedRunnerDevSession,
  endCachedDevSession,
} from "../dev-session-cache.ts";
import { updateCachedRequest, updateCachedRunner } from "../work-list-cache.ts";
import { SetupEmpty } from "../components/setup.tsx";
import {
  RunnerProfileFilter,
  RunnerProfileNotice,
  useWorkRunnerProfiles,
} from "../components/work-runner-profiles.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  ErrorNotice,
  ListPagination,
  PageHeader,
  QueryBoundary,
  RefreshFailedNotice,
  ShortId,
  showsFullError,
  StateBadge,
  usableQueryData,
} from "../components/ui.tsx";
import {
  enumLabel,
  formatTime,
  guestOsName,
  labels,
  TERMINAL_RUNNER_STATES,
  WARM_RUNNER_STATES,
} from "../format.ts";
import { useGitHubInstallations } from "../github-installations.ts";
import { useI18n } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import { FilterParam, useListFilters } from "../use-list-filters.ts";
import { useMobileTableLayout } from "../use-media-query.ts";
import { useRefreshRejectedLink } from "../use-refresh-rejected-link.ts";

const ALL = "all";

const STATES = [
  RunnerState.CREATING,
  RunnerState.PREPARING,
  RunnerState.WARM,
  RunnerState.WAITING_FOR_WORK,
  RunnerState.BUSY,
  RunnerState.DELETING,
  RunnerState.DELETED,
  RunnerState.FAILED,
];

function runnerTone(state: RunnerState): BadgeVariant {
  if (state === RunnerState.FAILED) return BadgeVariant.DangerSubtle;
  if (state === RunnerState.BUSY) return BadgeVariant.Success;
  if (state === RunnerState.WARM || state === RunnerState.WAITING_FOR_WORK) {
    return BadgeVariant.AccentSubtle;
  }
  if (state === RunnerState.CREATING || state === RunnerState.PREPARING) {
    return BadgeVariant.Warning;
  }
  return BadgeVariant.Neutral;
}

function isDeletableRunnerState(state: RunnerState): boolean {
  return (
    state === RunnerState.CREATING ||
    state === RunnerState.PREPARING ||
    state === RunnerState.WARM ||
    state === RunnerState.WAITING_FOR_WORK ||
    state === RunnerState.BUSY
  );
}

/** Lists each loaded runner once, at its first position. */
function runnersById(data: InfiniteData<ListRunnersResponse> | undefined) {
  return uniqueRows(
    data?.pages,
    (page) => page.runners,
    (runner) => runner.runnerId,
  );
}

/**
 * The ID text of each row in the runner list, keyed by runner ID. The
 * shortened ID text is unique in most lists. When two or more loaded rows
 * shorten to the same text, each of them shows its full ID instead, so its
 * visible and accessible row text stays distinct.
 */
function runnerIdLabels(
  runners: readonly Runner[],
): ReadonlyMap<string, string> {
  const shortIdCounts = new Map<string, number>();
  for (const { runnerId } of runners) {
    const shortId = shortIdText(runnerId);
    shortIdCounts.set(shortId, (shortIdCounts.get(shortId) ?? 0) + 1);
  }
  return new Map(
    runners.map(({ runnerId }) => {
      const shortId = shortIdText(runnerId);
      return [runnerId, shortIdCounts.get(shortId) === 1 ? shortId : runnerId];
    }),
  );
}

/** Shows the full runner ID when its shortened text collides with another row. */
function RunnerId({
  runnerId,
  idLabel,
}: {
  runnerId: string;
  idLabel: string;
}) {
  return idLabel === shortIdText(runnerId) ? (
    <ShortId id={runnerId} />
  ) : (
    <code className="id-full">{idLabel}</code>
  );
}

/**
 * The GitHub installation that owns a GitHub job runner's pool. The runner
 * keeps a numeric installation ID when the installation name is unavailable.
 */
function RunnerInstallation({
  runner,
  installationLogins,
}: {
  runner: Runner;
  installationLogins: ReadonlyMap<bigint, string>;
}) {
  if (
    runner.kind !== WorkloadKind.GITHUB_JOB ||
    runner.githubInstallationId <= 0n
  ) {
    return <>—</>;
  }
  const login = installationLogins.get(runner.githubInstallationId);
  return login ? (
    <>{login}</>
  ) : (
    <code className="id-full">{runner.githubInstallationId.toString()}</code>
  );
}

/** Route `runners`: runners with profile, device, state and end reason. */
export function RunnersPage() {
  const { lang, t } = useI18n();
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const filters = useListFilters();
  const filterBar = useRef<HTMLDivElement>(null);
  const state = filters.readChoice(FilterParam.State, STATES) ?? ALL;
  const profileId = filters.read(FilterParam.Profile) ?? "";
  const includeEnded = filters.read(FilterParam.Ended) === "1";
  const [deletingId, setDeletingId] = useState<string>();
  const { query: profiles, profileNames } =
    useWorkRunnerProfiles(organizationId);
  const effectiveProfileId = profileNames?.has(profileId) ? profileId : "";
  const devices = useQuery(WorkService.method.getCapacity, { organizationId });
  useRefreshRejectedLink(organizationId, devices);
  const usableDevices = usableQueryData(devices);
  const deviceNames = useMemo(
    () =>
      new Map(
        (usableDevices?.devices ?? []).map((d) => [d.ownsandDeviceId, d.name]),
      ),
    [usableDevices],
  );
  const stateFilter = state === ALL ? [] : [Number(state) as RunnerState];
  const hasStateFilter = stateFilter.length > 0;
  const effectiveIncludeEnded = hasStateFilter
    ? stateFilter.some((s) => TERMINAL_RUNNER_STATES.has(s))
    : includeEnded;
  const transport = useTransport();
  const listOptions = createInfiniteQueryOptions(
    WorkService.method.listRunners,
    {
      organizationId,
      pageSize: PAGE_SIZE,
      pageToken: "",
      runnerProfileId: effectiveProfileId,
      states: stateFilter,
      includeEnded: effectiveIncludeEnded,
    },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: nextPageTokenUnlessRepeated,
    },
  );
  const list = useInfiniteQuery(listOptions);
  const remove = useMutation(WorkService.method.deleteRunner, {
    onSuccess: async (response) => {
      // Show the confirmed deletion in the cached Runners lists and retire the
      // paired dev session and its request before the lists refetch, so a
      // failed read cannot keep the actions or count the ended work as active.
      const ended = deletedRunnerDevSession(response.runner);
      await Promise.all([
        updateCachedRunner(
          queryClient,
          transport,
          organizationId,
          response.runner,
        ),
        updateCachedRequest(queryClient, transport, organizationId, ended),
        endCachedDevSession(queryClient, transport, organizationId, ended),
      ]);
      await Promise.all([
        invalidateServices(queryClient, WorkService, DevSessionService),
        refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
      ]);
    },
  });
  const admin = can(role, Permission.DeleteRunners);
  const mobileCards = useMobileTableLayout();
  function canDeleteSelection(
    data: InfiniteData<ListRunnersResponse> | undefined,
  ) {
    if (!admin || deletingId === undefined) return false;
    const selected = runnersById(data).find(
      (runner) => runner.runnerId === deletingId,
    );
    return selected !== undefined && isDeletableRunnerState(selected.state);
  }
  const deleteOpen = canDeleteSelection(usableQueryData(list));
  if (deletingId !== undefined && !deleteOpen) {
    setDeletingId(undefined);
  }
  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const loadedData = usableQueryData(list);
  const loadedRunners = useMemo(
    () => (loadedData === undefined ? undefined : runnersById(loadedData)),
    [loadedData],
  );
  const needsInstallationNames =
    loadedRunners?.some(
      (runner) =>
        runner.kind === WorkloadKind.GITHUB_JOB &&
        runner.githubInstallationId > 0n,
    ) ?? false;
  const installations = useGitHubInstallations(organizationId, {
    enabled: needsInstallationNames,
  });
  const usableInstallations = usableQueryData(installations);
  const installationLogins = useMemo(
    () =>
      new Map(
        (usableInstallations ?? []).map((installation) => [
          installation.githubInstallationId,
          installation.githubAccountLogin,
        ]),
      ),
    [usableInstallations],
  );
  const deletingRunner =
    deletingId === undefined
      ? undefined
      : loadedRunners?.find((runner) => runner.runnerId === deletingId);
  const summary = useMemo(() => {
    let busy = 0;
    let warm = 0;
    let starting = 0;
    let failed = 0;
    for (const r of loadedRunners ?? []) {
      if (r.state === RunnerState.BUSY) busy++;
      else if (WARM_RUNNER_STATES.has(r.state)) {
        warm++;
      } else if (
        r.state === RunnerState.CREATING ||
        r.state === RunnerState.PREPARING
      ) {
        starting++;
      } else if (r.state === RunnerState.FAILED) {
        failed++;
      }
    }
    return { busy, warm, starting, failed };
  }, [loadedRunners]);
  const hasActiveFilters =
    state !== ALL || effectiveProfileId !== "" || includeEnded;
  const repeatedContinuation = hasRepeatedContinuation(list.data);
  const restart = () =>
    queryClient.resetQueries({
      queryKey: listOptions.queryKey,
      exact: true,
    });

  return (
    <>
      <PageHeader
        title={t("runners.title")}
        description={t("runners.description")}
      />
      {loadedRunners !== undefined ? (
        <StatGrid className="kpi-grid">
          <StatCard
            label={t("runners.kpi.busy")}
            value={formatNumber(summary.busy)}
            detail={
              list.hasNextPage || repeatedContinuation
                ? t("runners.kpi.loadedOnly")
                : undefined
            }
          />
          <StatCard
            label={t("runners.kpi.warm")}
            value={formatNumber(summary.warm)}
            detail={
              list.hasNextPage || repeatedContinuation
                ? t("runners.kpi.loadedOnly")
                : undefined
            }
          />
          <StatCard
            label={t("runners.kpi.starting")}
            value={formatNumber(summary.starting)}
            detail={
              list.hasNextPage || repeatedContinuation
                ? t("runners.kpi.loadedOnly")
                : undefined
            }
          />
          <StatCard
            label={t("runners.kpi.failed")}
            value={formatNumber(summary.failed)}
            detail={
              list.hasNextPage || repeatedContinuation
                ? t("runners.kpi.loadedOnly")
                : undefined
            }
          />
        </StatGrid>
      ) : null}
      <div className="filters filters-card" ref={filterBar}>
        <Select
          label={t("common.column.state")}
          value={state}
          onValueChange={(v) =>
            filters.write({
              [FilterParam.State]: v === ALL ? undefined : (v ?? undefined),
            })
          }
        >
          <SelectOption value={ALL}>
            {t("common.filter.allStates")}
          </SelectOption>
          {STATES.map((s) => (
            <SelectOption key={s} value={String(s)}>
              {t(labels.runnerState[s])}
            </SelectOption>
          ))}
        </Select>
        <RunnerProfileFilter
          profileNames={profileNames}
          value={effectiveProfileId}
          onValueChange={(v) => filters.write({ [FilterParam.Profile]: v })}
        />
        <Checkbox
          label={t("runners.filter.showEnded")}
          checked={effectiveIncludeEnded}
          disabled={hasStateFilter}
          onCheckedChange={(checked) =>
            filters.write({
              [FilterParam.Ended]: checked === true ? "1" : undefined,
            })
          }
        />
        {hasActiveFilters ? (
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={() => {
              const firstFilter =
                filterBar.current?.querySelector<HTMLElement>(
                  '[role="combobox"]',
                );
              filters.write({
                [FilterParam.State]: undefined,
                [FilterParam.Profile]: undefined,
                [FilterParam.Ended]: undefined,
              });
              firstFilter?.focus();
            }}
          >
            {t("common.clearFilters")}
          </Button>
        ) : null}
      </div>
      <RunnerProfileNotice query={profiles} />
      {showsFullError(devices) ? (
        <ErrorNotice
          title={t("runners.deviceNamesLoadFailed")}
          error={devices.error}
          onRetry={() => devices.refetch()}
        />
      ) : devices.error != null ? (
        <RefreshFailedNotice query={devices} />
      ) : null}
      {needsInstallationNames && showsFullError(installations) ? (
        <ErrorNotice
          title={t("runners.installationNamesLoadFailed")}
          error={installations.error}
          onRetry={() => installations.refetch()}
        />
      ) : needsInstallationNames && installations.error != null ? (
        <RefreshFailedNotice query={installations} />
      ) : null}
      <QueryBoundary query={list} loading={t("runners.loading")}>
        {(data) => {
          const runners = runnersById(data);
          const idLabels = runnerIdLabels(runners);
          return runners.length === 0 ? (
            <SetupEmpty
              organizationId={organizationId}
              title={t("runners.empty.title")}
            >
              {t("runners.empty.description")}
            </SetupEmpty>
          ) : mobileCards ? (
            <ul className="data-card-list" aria-label={t("runners.title")}>
              {runners.map((r) => {
                const ended = TERMINAL_RUNNER_STATES.has(r.state);
                const canDelete = admin && isDeletableRunnerState(r.state);
                const idLabel =
                  idLabels.get(r.runnerId) ?? shortIdText(r.runnerId);
                return (
                  <li key={r.runnerId} className="data-card">
                    <div className="data-card-head">
                      <span className="data-card-title">
                        <RunnerId runnerId={r.runnerId} idLabel={idLabel} />
                      </span>
                      <span className="data-card-status">
                        <StateBadge
                          text={t(enumLabel(labels.runnerState, r.state))}
                          tone={runnerTone(r.state)}
                        />
                      </span>
                    </div>
                    <dl className="data-card-fields">
                      <div className="data-card-field">
                        <dt>{t("common.column.profile")}</dt>
                        <dd>
                          {profileNames?.get(r.runnerProfileId) ?? (
                            <ShortId id={r.runnerProfileId} />
                          )}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.kind")}</dt>
                        <dd>
                          {t(enumLabel(labels.workloadKind, r.kind))} ·{" "}
                          {guestOsName(r.guestOs, t)}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.installation")}</dt>
                        <dd>
                          <RunnerInstallation
                            runner={r}
                            installationLogins={installationLogins}
                          />
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.device")}</dt>
                        <dd>
                          {r.ownsandDeviceId === ""
                            ? "—"
                            : (deviceNames.get(r.ownsandDeviceId) ?? (
                                <ShortId id={r.ownsandDeviceId} />
                              ))}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.created")}</dt>
                        <dd>{formatTime(r.createdAt, lang)}</dd>
                      </div>
                      {ended ? (
                        <div className="data-card-field data-card-field-wide">
                          <dt>{t("common.column.endReason")}</dt>
                          <dd>
                            {r.ownsandEndReason
                              ? t("runners.endReasonWithDetail", {
                                  reason: t(
                                    enumLabel(
                                      labels.runnerEndReason,
                                      r.endReason,
                                    ),
                                  ),
                                  detail: r.ownsandEndReason,
                                })
                              : t(
                                  enumLabel(
                                    labels.runnerEndReason,
                                    r.endReason,
                                  ),
                                )}
                          </dd>
                        </div>
                      ) : null}
                    </dl>
                    {canDelete ? (
                      <div className="data-card-actions">
                        <Button
                          aria-label={t("runners.deleteAction", {
                            runnerId: r.runnerId,
                          })}
                          variant={ButtonVariant.Danger}
                          size={ButtonSize.Small}
                          onClick={() => setDeletingId(r.runnerId)}
                        >
                          {t("common.delete")}
                        </Button>
                      </div>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          ) : (
            <div
              className="table-wrap"
              role="region"
              aria-label={t("runners.tableRegion")}
              tabIndex={0}
            >
              <table className="table" aria-label={t("runners.title")}>
                <thead>
                  <tr>
                    <th scope="col">{t("enum.auditTargetKind.runner")}</th>
                    <th scope="col">{t("common.column.profile")}</th>
                    <th scope="col">{t("common.column.kind")}</th>
                    <th scope="col">{t("common.column.installation")}</th>
                    <th scope="col">{t("common.column.device")}</th>
                    <th scope="col">{t("common.column.state")}</th>
                    <th scope="col">{t("common.column.endReason")}</th>
                    <th scope="col">{t("common.column.created")}</th>
                    {admin ? (
                      <th scope="col">{t("common.column.actions")}</th>
                    ) : null}
                  </tr>
                </thead>
                <tbody>
                  {runners.map((r) => {
                    const ended = TERMINAL_RUNNER_STATES.has(r.state);
                    const idLabel =
                      idLabels.get(r.runnerId) ?? shortIdText(r.runnerId);
                    return (
                      <tr key={r.runnerId}>
                        <td>
                          <RunnerId runnerId={r.runnerId} idLabel={idLabel} />
                        </td>
                        <td>
                          {profileNames?.get(r.runnerProfileId) ?? (
                            <ShortId id={r.runnerProfileId} />
                          )}
                        </td>
                        <td>
                          {t(enumLabel(labels.workloadKind, r.kind))} ·{" "}
                          {guestOsName(r.guestOs, t)}
                        </td>
                        <td>
                          <RunnerInstallation
                            runner={r}
                            installationLogins={installationLogins}
                          />
                        </td>
                        <td>
                          {r.ownsandDeviceId === ""
                            ? "—"
                            : (deviceNames.get(r.ownsandDeviceId) ?? (
                                <ShortId id={r.ownsandDeviceId} />
                              ))}
                        </td>
                        <td>
                          <StateBadge
                            text={t(enumLabel(labels.runnerState, r.state))}
                            tone={runnerTone(r.state)}
                          />
                        </td>
                        <td className="wrap">
                          {!ended
                            ? "—"
                            : r.ownsandEndReason
                              ? t("runners.endReasonWithDetail", {
                                  reason: t(
                                    enumLabel(
                                      labels.runnerEndReason,
                                      r.endReason,
                                    ),
                                  ),
                                  detail: r.ownsandEndReason,
                                })
                              : t(
                                  enumLabel(
                                    labels.runnerEndReason,
                                    r.endReason,
                                  ),
                                )}
                        </td>
                        <td>{formatTime(r.createdAt, lang)}</td>
                        {admin ? (
                          <td>
                            {isDeletableRunnerState(r.state) ? (
                              <Button
                                aria-label={t("runners.deleteAction", {
                                  runnerId: r.runnerId,
                                })}
                                variant={ButtonVariant.Danger}
                                size={ButtonSize.Small}
                                onClick={() => setDeletingId(r.runnerId)}
                              >
                                {t("common.delete")}
                              </Button>
                            ) : null}
                          </td>
                        ) : null}
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          );
        }}
      </QueryBoundary>
      <ListPagination
        query={list}
        onRestart={restart}
        repeatedContinuation={repeatedContinuation}
      />
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeletingId(undefined)}
        title={t("runners.deleteDialog.title")}
        description={
          deletingRunner === undefined ? (
            t("runners.deleteDialog.description")
          ) : (
            <>
              <span className="confirm-dialog-target">
                {t("runners.deleteDialog.target", {
                  runnerId: deletingRunner.runnerId,
                  profile:
                    profileNames?.get(deletingRunner.runnerProfileId) ??
                    deletingRunner.runnerProfileId,
                })}
              </span>{" "}
              {t("runners.deleteDialog.description")}
            </>
          )
        }
        confirmLabel={t("runners.deleteDialog.confirm")}
        onConfirm={async () => {
          if (
            deletingId === undefined ||
            !canDeleteSelection(
              usableQueryData(queryClient.getQueryState(listOptions.queryKey)),
            )
          )
            return;
          await remove.mutateAsync({
            organizationId,
            runnerId: deletingId,
          });
        }}
      />
    </>
  );
}
