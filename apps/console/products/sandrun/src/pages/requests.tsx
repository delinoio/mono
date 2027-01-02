// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  skipToken,
  useInfiniteQuery,
  useIsMutating,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid } from "delino-ui/stat-card";
import {
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  type ListRequestsResponse,
  type Request,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  refreshAuditEventsAfterWrite,
  invalidateServices,
  PAGE_SIZE,
} from "../api.ts";
import { refetchUnlessContinuationFailed } from "../complete-list-pagination.ts";
import {
  canceledDevSession,
  endCachedDevSession,
} from "../dev-session-cache.ts";
import { updateCachedRequest } from "../work-list-cache.ts";
import { SetupEmpty } from "../components/setup.tsx";
import {
  RunnerProfileFilter,
  RunnerProfileNotice,
  useWorkRunnerProfiles,
} from "../components/work-runner-profiles.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  ListPagination,
  PageHeader,
  QueryBoundary,
  ShortId,
  StateBadge,
  usableQueryData,
} from "../components/ui.tsx";
import {
  enumLabel,
  formatQueueWait,
  formatTime,
  labels,
  queueWaitMs,
  RUNNING_REQUEST_STATES,
  TERMINAL_REQUEST_STATES,
} from "../format.ts";
import { useI18n } from "../i18n.ts";
import { can, Permission } from "../roles.ts";
import { useMobileTableLayout } from "../use-media-query.ts";
import { FilterParam, useListFilters } from "../use-list-filters.ts";
import { useQueueWaitClock } from "../use-queue-wait-clock.ts";

const ALL = "all";

const KINDS = [WorkloadKind.GITHUB_JOB, WorkloadKind.DEV_SESSION];

/**
 * Finds the mounted Cancel action of a request in the current layout. The
 * table and card layouts replace each other at the mobile breakpoint, so the
 * action that opened the confirmation can leave the page while it is open.
 */
function cancelActionFor(requestId: string): HTMLButtonElement | undefined {
  for (const action of document.querySelectorAll<HTMLButtonElement>(
    "[data-cancel-request-id]",
  )) {
    if (action.dataset.cancelRequestId === requestId) return action;
  }
  return undefined;
}

const STATES = [
  RequestState.QUEUED,
  RequestState.STARTING,
  RequestState.RUNNING,
  RequestState.PAUSING,
  RequestState.PAUSED,
  RequestState.RESUME_QUEUED,
  RequestState.RESUMING,
  RequestState.ENDED,
  RequestState.CANCELED,
  RequestState.EXPIRED,
  RequestState.FAILED,
];

export function requestStateTone(state: RequestState): BadgeVariant {
  if (state === RequestState.FAILED || state === RequestState.EXPIRED) {
    return BadgeVariant.DangerSubtle;
  }
  if (state === RequestState.RUNNING) return BadgeVariant.Success;
  if (
    state === RequestState.STARTING ||
    state === RequestState.PAUSING ||
    state === RequestState.RESUMING
  ) {
    return BadgeVariant.AccentSubtle;
  }
  if (state === RequestState.QUEUED || state === RequestState.RESUME_QUEUED) {
    return BadgeVariant.Warning;
  }
  return BadgeVariant.Neutral;
}

/** The GitHub repository and job name of a request, when present. */
function githubJobLabel(r: Request): string | undefined {
  if (r.githubJob === undefined) return undefined;
  return `${r.githubJob.repositoryFullName} · ${r.githubJob.jobName}`;
}

/** The GitHub job ID of a request, or its source key when the job ID is unset. */
function githubJobReference(r: Request): string {
  const jobId = r.githubJob?.githubJobId;
  if (jobId !== undefined && jobId !== 0n) return jobId.toString();
  return r.sourceKey;
}

/** The source of a request, for display. */
function requestSource(r: Request): string {
  const label = githubJobLabel(r);
  if (label !== undefined) return label;
  if (r.kind === WorkloadKind.DEV_SESSION) {
    // The API omits source_key for dev sessions. Show the owner, or the
    // session ID when the owner is missing.
    return r.ownerUserId || r.requestId;
  }
  return r.sourceKey;
}

/**
 * The displayed source of each request, keyed by request ID. Two or more
 * loaded GitHub jobs can share a repository and job name; each then shows its
 * job reference too, so the rows stay distinguishable.
 */
function requestSources(
  requests: Iterable<Request>,
): ReadonlyMap<string, string> {
  const list = Array.from(requests);
  const labelCounts = new Map<string, number>();
  for (const r of list) {
    const label = githubJobLabel(r);
    if (label !== undefined) {
      labelCounts.set(label, (labelCounts.get(label) ?? 0) + 1);
    }
  }
  const sources = new Map<string, string>();
  for (const r of list) {
    const label = githubJobLabel(r);
    const source =
      label !== undefined && (labelCounts.get(label) ?? 0) > 1
        ? [label, githubJobReference(r)].filter(Boolean).join(" · ")
        : requestSource(r);
    sources.set(r.requestId, source);
  }
  return sources;
}

function requestsById(data: InfiniteData<ListRequestsResponse> | undefined) {
  const requests = new Map<string, Request>();
  // An ended request can move across a page boundary. Updating the existing
  // entry keeps its position while showing the terminal data.
  for (const page of data?.pages ?? []) {
    for (const request of page.requests) {
      const existing = requests.get(request.requestId);
      if (
        !existing ||
        (!TERMINAL_REQUEST_STATES.has(existing.state) &&
          TERMINAL_REQUEST_STATES.has(request.state))
      ) {
        requests.set(request.requestId, request);
      }
    }
  }
  return requests;
}

/** Route `requests`: requests with filters; cancel for `admin`. */
export function RequestsPage() {
  const i18n = useI18n();
  const { lang, t } = i18n;
  const { organizationId, role } = useOrg();
  const queryClient = useQueryClient();
  const transport = useTransport();
  const filters = useListFilters();
  const filterBar = useRef<HTMLDivElement>(null);
  const kind = filters.readChoice(FilterParam.Kind, KINDS) ?? ALL;
  const state = filters.readChoice(FilterParam.State, STATES) ?? ALL;
  const profileId = filters.read(FilterParam.Profile) ?? "";
  const includeEnded = filters.read(FilterParam.Ended) === "1";
  const [canceling, setCanceling] =
    useState<Pick<Request, "requestId" | "startAttempts">>();
  const [cancellationRejection, setCancellationRejection] = useState<{
    requestId: string;
    startAttempts: number;
    filterKey: string;
    index: number;
  }>();
  // Keep rejections with the query cache so they also cover stale filtered
  // lists and cached rows shown after navigating back to Requests.
  const rejectedCancellationsKey = [
    "rejectedRequestCancellations",
    organizationId,
  ];
  const { data: rejectedAttempts } = useQuery<ReadonlyMap<string, number>>({
    queryKey: rejectedCancellationsKey,
    queryFn: skipToken,
  });
  const isCancellationRejected = (request: Request) =>
    request.startAttempts <= (rejectedAttempts?.get(request.requestId) ?? -1);
  const { query: profiles, profileNames } =
    useWorkRunnerProfiles(organizationId);
  const effectiveProfileId = profileNames?.has(profileId) ? profileId : "";
  const stateFilter = state === ALL ? [] : [Number(state) as RequestState];
  const hasStateFilter = stateFilter.length > 0;
  // An explicit state takes precedence over the history preference on the
  // server, so the checkbox shows what that state implies; the saved
  // preference applies again under "All states".
  const effectiveIncludeEnded = hasStateFilter
    ? stateFilter.some((s) => TERMINAL_REQUEST_STATES.has(s))
    : includeEnded;
  const listFilterKey = JSON.stringify([
    organizationId,
    kind,
    state,
    effectiveProfileId,
    effectiveIncludeEnded,
  ]);
  const listOptions = createInfiniteQueryOptions(
    WorkService.method.listRequests,
    {
      organizationId,
      pageSize: PAGE_SIZE,
      pageToken: "",
      kind:
        kind === ALL
          ? WorkloadKind.UNSPECIFIED
          : (Number(kind) as WorkloadKind),
      runnerProfileId: effectiveProfileId,
      states: stateFilter,
      includeEnded: effectiveIncludeEnded,
    },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  );
  // A failed continuation keeps its loaded rows and retry until the person
  // retries it. An automatic refresh would restart at the first page.
  const list = useInfiniteQuery({
    ...listOptions,
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
  });
  // An expired page token cannot succeed on retry, so drop the loaded pages
  // and fetch the first page again with a fresh empty token.
  const restart = () =>
    queryClient.resetQueries({
      queryKey: listOptions.queryKey,
      exact: true,
    });
  // The mutation cache survives navigation. Match the exact queue attempt
  // (including zero) so a requeued request can be canceled independently.
  const cancelInput =
    canceling === undefined
      ? undefined
      : {
          organizationId,
          requestId: canceling.requestId,
          expectedStartAttempts: canceling.startAttempts,
        };
  const mutationKey = createConnectQueryKey({
    schema: WorkService.method.cancelRequest,
    input: cancelInput,
    transport,
    cardinality: "finite",
  });
  const cancelFilter = { mutationKey, exact: true };
  const cancelPending = useIsMutating(cancelFilter) > 0;
  const cancel = useMutation(WorkService.method.cancelRequest, {
    mutationKey,
    onSuccess: async (response) => {
      // Show the confirmed cancellation in the cached Requests lists before
      // they refetch, so a failed read cannot keep the Cancel action of the row.
      await updateCachedRequest(
        queryClient,
        transport,
        organizationId,
        response.request,
      );
      // Hide the canceled dev session in the cached Dev Sessions lists before
      // they refetch, so a pending or failed read cannot show it as active.
      await endCachedDevSession(
        queryClient,
        transport,
        organizationId,
        canceledDevSession(response.request),
      );
      await Promise.all([
        invalidateServices(queryClient, WorkService, DevSessionService),
        refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
      ]);
    },
  });
  const admin = can(role, Permission.CancelRequests);
  const now = useQueueWaitClock(list.dataUpdatedAt);
  const mobileCards = useMobileTableLayout();
  const requests = requestsById(usableQueryData(list));
  const orderedRequests = Array.from(requests.values());
  const sources = requestSources(orderedRequests);
  // The confirmation stays open when the layout changes. Remember the request
  // it was opened for so closing returns focus to that row's current action.
  const cancelFocusRequestId = useRef<string | undefined>(undefined);
  const cancelRejectionAnchor = useRef<{ filterKey: string; index: number }>({
    filterKey: listFilterKey,
    index: 0,
  });
  const cancellationNoticeRef = useRef<HTMLDivElement>(null);
  const openCancel = (r: Request) => {
    cancelFocusRequestId.current = r.requestId;
    cancelRejectionAnchor.current = {
      filterKey: listFilterKey,
      index: Math.max(0, Array.from(requests.keys()).indexOf(r.requestId)),
    };
    setCancellationRejection(undefined);
    setCanceling({
      requestId: r.requestId,
      startAttempts: r.startAttempts,
    });
  };
  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );
  const summary = useMemo(() => {
    let queued = 0;
    let running = 0;
    let ended = 0;
    let canceled = 0;
    let expired = 0;
    let failed = 0;
    for (const r of requests.values()) {
      if (
        r.state === RequestState.QUEUED ||
        r.state === RequestState.RESUME_QUEUED
      ) {
        queued++;
      } else if (RUNNING_REQUEST_STATES.has(r.state)) {
        running++;
      } else if (r.state === RequestState.ENDED) {
        ended++;
      } else if (r.state === RequestState.CANCELED) {
        canceled++;
      } else if (r.state === RequestState.EXPIRED) {
        expired++;
      } else if (r.state === RequestState.FAILED) {
        failed++;
      }
    }
    return { queued, running, ended, canceled, expired, failed };
  }, [requests]);
  const hasActiveFilters =
    kind !== ALL || state !== ALL || effectiveProfileId !== "" || includeEnded;
  const canCancelSelection = (
    requests: ReadonlyMap<string, Request>,
    rejections: ReadonlyMap<string, number> | undefined,
  ) => {
    if (!admin || canceling === undefined) return false;
    const current = requests.get(canceling.requestId);
    return (
      current?.state === RequestState.QUEUED &&
      current.startAttempts === canceling.startAttempts &&
      current.startAttempts > (rejections?.get(current.requestId) ?? -1)
    );
  };
  const cancelOpen = canCancelSelection(requests, rejectedAttempts);
  if (canceling !== undefined && !cancelOpen) {
    setCanceling(undefined);
  }
  const cancelingRequest =
    canceling === undefined ? undefined : requests.get(canceling.requestId);
  const rejectedRequest =
    cancellationRejection === undefined
      ? undefined
      : requests.get(cancellationRejection.requestId);
  const rejectionFilterUnchanged =
    cancellationRejection !== undefined &&
    cancellationRejection.filterKey === listFilterKey;
  const cancellationNoticeText = (() => {
    if (cancellationRejection === undefined) return undefined;
    if (rejectedRequest === undefined) {
      // A refresh can remove the rejected request from the filtered list.
      // Keep the rejection at the row's former position so the owner can
      // distinguish a failed cancellation from success.
      return rejectionFilterUnchanged && usableQueryData(list) !== undefined
        ? t("requests.cancellationRejected")
        : undefined;
    }
    return rejectedRequest.state === RequestState.QUEUED &&
      rejectedRequest.startAttempts > cancellationRejection.startAttempts
      ? t("requests.cancellationAttemptChanged")
      : t("requests.cancellationRejected");
  })();
  const cancellationNoticeIndex = (() => {
    if (
      cancellationRejection === undefined ||
      cancellationNoticeText === undefined
    ) {
      return undefined;
    }
    if (rejectedRequest !== undefined) {
      const index = orderedRequests.findIndex(
        (r) => r.requestId === cancellationRejection.requestId,
      );
      return index === -1 ? orderedRequests.length : index + 1;
    }
    return Math.min(cancellationRejection.index, orderedRequests.length);
  })();
  const cancellationNotice =
    cancellationNoticeText === undefined ? null : (
      <div
        ref={cancellationNoticeRef}
        className="notice"
        role="alert"
        tabIndex={-1}
        onFocus={(event) =>
          event.currentTarget.scrollIntoView?.({ block: "nearest" })
        }
      >
        <p>{cancellationNoticeText}</p>
      </div>
    );
  // The notice moves between the list and the empty state when a refresh
  // removes the rejected request. If focus falls to the document body after
  // that replacement, move it to the newly mounted notice.
  useLayoutEffect(() => {
    if (cancellationNoticeText === undefined) return;
    const notice = cancellationNoticeRef.current;
    if (notice === null) return;
    const active = document.activeElement;
    if (active !== null && active !== document.body) return;
    notice.focus({ preventScroll: true });
    notice.scrollIntoView?.({ block: "nearest" });
  }, [cancellationNoticeText, cancellationNoticeIndex, mobileCards]);

  return (
    <>
      <PageHeader
        title={t("requests.title")}
        description={t("requests.description")}
      />
      {usableQueryData(list) !== undefined ? (
        <StatGrid className="kpi-grid">
          <StatCard
            label={t("requests.kpi.queued")}
            value={formatNumber(summary.queued)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("requests.kpi.running")}
            value={formatNumber(summary.running)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("requests.kpi.ended")}
            value={formatNumber(summary.ended)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("requests.kpi.canceled")}
            value={formatNumber(summary.canceled)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("requests.kpi.expired")}
            value={formatNumber(summary.expired)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
          <StatCard
            label={t("requests.kpi.failed")}
            value={formatNumber(summary.failed)}
            detail={list.hasNextPage ? t("requests.kpi.loadedOnly") : undefined}
          />
        </StatGrid>
      ) : null}
      <div className="filters filters-card" ref={filterBar}>
        <Select
          label={t("common.column.kind")}
          value={kind}
          onValueChange={(v) =>
            filters.write({
              [FilterParam.Kind]: v === ALL ? undefined : (v ?? undefined),
            })
          }
        >
          <SelectOption value={ALL}>
            {t("requests.filter.allKinds")}
          </SelectOption>
          {KINDS.map((k) => (
            <SelectOption key={k} value={String(k)}>
              {t(labels.workloadKind[k])}
            </SelectOption>
          ))}
        </Select>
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
              {t(labels.requestState[s])}
            </SelectOption>
          ))}
        </Select>
        <RunnerProfileFilter
          profileNames={profileNames}
          value={effectiveProfileId}
          onValueChange={(v) => filters.write({ [FilterParam.Profile]: v })}
        />
        <Checkbox
          label={t("requests.filter.showEnded")}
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
                [FilterParam.Kind]: undefined,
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
      <QueryBoundary query={list} loading={t("requests.loading")}>
        {() => {
          return orderedRequests.length === 0 ? (
            <>
              {cancellationNotice}
              <SetupEmpty
                organizationId={organizationId}
                title={t("requests.empty.title")}
              >
                {t("requests.empty.description")}
              </SetupEmpty>
            </>
          ) : mobileCards ? (
            <ul className="data-card-list" aria-label={t("requests.title")}>
              {orderedRequests.flatMap((r, index) => {
                const wait = queueWaitMs(r, now);
                const ended = TERMINAL_REQUEST_STATES.has(r.state);
                const canCancel =
                  admin &&
                  r.state === RequestState.QUEUED &&
                  !isCancellationRejected(r);
                const card = (
                  <li key={r.requestId} className="data-card">
                    <div className="data-card-head">
                      <span className="data-card-title">
                        <ShortId id={r.requestId} />
                      </span>
                      <span className="data-card-status">
                        <StateBadge
                          text={t(enumLabel(labels.requestState, r.state))}
                          tone={requestStateTone(r.state)}
                        />
                      </span>
                    </div>
                    <dl className="data-card-fields">
                      <div className="data-card-field data-card-field-wide">
                        <dt>{t("requests.column.source")}</dt>
                        <dd>{sources.get(r.requestId) || "—"}</dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.kind")}</dt>
                        <dd>{t(enumLabel(labels.workloadKind, r.kind))}</dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.profile")}</dt>
                        <dd>
                          {profileNames?.get(r.runnerProfileId) ?? (
                            <ShortId id={r.runnerProfileId} />
                          )}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.priority")}</dt>
                        <dd>{t(enumLabel(labels.priority, r.priority))}</dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("requests.column.queueWait")}</dt>
                        <dd>{formatQueueWait(wait, i18n)}</dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.queued")}</dt>
                        <dd>{formatTime(r.queuedAt, lang)}</dd>
                      </div>
                      {ended ? (
                        <div className="data-card-field data-card-field-wide">
                          <dt>{t("common.column.endReason")}</dt>
                          <dd>
                            {t(enumLabel(labels.requestEndReason, r.endReason))}
                          </dd>
                        </div>
                      ) : null}
                    </dl>
                    {canCancel ? (
                      <div className="data-card-actions">
                        <Button
                          aria-label={t("requests.cancelAction", {
                            requestId: r.requestId,
                          })}
                          variant={ButtonVariant.Danger}
                          size={ButtonSize.Small}
                          data-cancel-request-id={r.requestId}
                          onClick={() => openCancel(r)}
                        >
                          {t("common.cancel")}
                        </Button>
                      </div>
                    ) : null}
                  </li>
                );
                return index === cancellationNoticeIndex
                  ? [
                      <li
                        key="cancellation-rejection"
                        className="data-card-list-notice"
                      >
                        {cancellationNotice}
                      </li>,
                      card,
                    ]
                  : [card];
              })}
              {cancellationNoticeIndex === orderedRequests.length &&
              cancellationNotice !== null ? (
                <li
                  key="cancellation-rejection"
                  className="data-card-list-notice"
                >
                  {cancellationNotice}
                </li>
              ) : null}
            </ul>
          ) : (
            <div
              className="table-wrap"
              role="region"
              aria-label={t("requests.tableRegion")}
              tabIndex={0}
            >
              <table className="table" aria-label={t("requests.title")}>
                <thead>
                  <tr>
                    <th scope="col">{t("common.column.request")}</th>
                    <th scope="col">{t("common.column.kind")}</th>
                    <th scope="col">{t("common.column.profile")}</th>
                    <th scope="col">{t("requests.column.source")}</th>
                    <th scope="col">{t("common.column.state")}</th>
                    <th scope="col">{t("common.column.endReason")}</th>
                    <th scope="col">{t("common.column.priority")}</th>
                    <th scope="col">{t("requests.column.queueWait")}</th>
                    <th scope="col">{t("common.column.queued")}</th>
                    {admin ? (
                      <th scope="col">{t("common.column.actions")}</th>
                    ) : null}
                  </tr>
                </thead>
                <tbody>
                  {orderedRequests.flatMap((r, index) => {
                    const wait = queueWaitMs(r, now);
                    const row = (
                      <tr key={r.requestId}>
                        <td>
                          <ShortId id={r.requestId} />
                        </td>
                        <td>{t(enumLabel(labels.workloadKind, r.kind))}</td>
                        <td>
                          {profileNames?.get(r.runnerProfileId) ?? (
                            <ShortId id={r.runnerProfileId} />
                          )}
                        </td>
                        <td className="wrap">
                          {sources.get(r.requestId) || "—"}
                        </td>
                        <td>
                          <StateBadge
                            text={t(enumLabel(labels.requestState, r.state))}
                            tone={requestStateTone(r.state)}
                          />
                        </td>
                        <td>
                          {TERMINAL_REQUEST_STATES.has(r.state)
                            ? t(enumLabel(labels.requestEndReason, r.endReason))
                            : "—"}
                        </td>
                        <td>{t(enumLabel(labels.priority, r.priority))}</td>
                        <td>{formatQueueWait(wait, i18n)}</td>
                        <td>{formatTime(r.queuedAt, lang)}</td>
                        {admin ? (
                          <td>
                            {r.state === RequestState.QUEUED &&
                            !isCancellationRejected(r) ? (
                              <Button
                                aria-label={t("requests.cancelAction", {
                                  requestId: r.requestId,
                                })}
                                variant={ButtonVariant.Danger}
                                size={ButtonSize.Small}
                                data-cancel-request-id={r.requestId}
                                onClick={() => openCancel(r)}
                              >
                                {t("common.cancel")}
                              </Button>
                            ) : null}
                          </td>
                        ) : null}
                      </tr>
                    );
                    return index === cancellationNoticeIndex
                      ? [
                          <tr key="cancellation-rejection">
                            <td colSpan={admin ? 10 : 9}>
                              {cancellationNotice}
                            </td>
                          </tr>,
                          row,
                        ]
                      : [row];
                  })}
                  {cancellationNoticeIndex === orderedRequests.length &&
                  cancellationNotice !== null ? (
                    <tr key="cancellation-rejection">
                      <td colSpan={admin ? 10 : 9}>{cancellationNotice}</td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          );
        }}
      </QueryBoundary>
      <ListPagination query={list} onRestart={restart} />
      <ConfirmDialog
        open={cancelOpen}
        onOpenChange={(open) => !open && setCanceling(undefined)}
        title={t("requests.cancelDialog.title")}
        description={
          cancelingRequest === undefined ? (
            t("requests.cancelDialog.description")
          ) : (
            <>
              <span className="confirm-dialog-target">
                {t("requests.cancelDialog.target", {
                  requestId: cancelingRequest.requestId,
                  source: sources.get(cancelingRequest.requestId) || "—",
                })}
              </span>{" "}
              {t("requests.cancelDialog.description")}
            </>
          )
        }
        confirmLabel={t("requests.cancelDialog.confirm")}
        finalFocus={() => {
          if (cancellationNoticeRef.current !== null) {
            return cancellationNoticeRef.current;
          }
          const requestId = cancelFocusRequestId.current;
          return requestId === undefined
            ? undefined
            : cancelActionFor(requestId);
        }}
        confirmDisabled={cancelPending}
        onConfirm={async (opening) => {
          if (
            cancelInput === undefined ||
            queryClient.isMutating(cancelFilter) > 0 ||
            !canCancelSelection(
              requestsById(
                usableQueryData(
                  queryClient.getQueryState(listOptions.queryKey),
                ),
              ),
              queryClient.getQueryData(rejectedCancellationsKey),
            )
          ) {
            return;
          }
          const { requestId, expectedStartAttempts: startAttempts } =
            cancelInput;
          try {
            await cancel.mutateAsync(cancelInput);
          } catch (error) {
            if (
              !(error instanceof ConnectError) ||
              error.code !== Code.FailedPrecondition
            ) {
              throw error;
            }
            // A request can return to the queue after a failed runner start.
            // A higher start-attempt count identifies that new queue entry.
            queryClient.setQueryData<ReadonlyMap<string, number>>(
              rejectedCancellationsKey,
              (previous) =>
                new Map(previous).set(
                  requestId,
                  Math.max(previous?.get(requestId) ?? -1, startAttempts),
                ),
            );
            if (opening.isCurrent()) {
              setCancellationRejection({
                requestId,
                startAttempts,
                filterKey: cancelRejectionAnchor.current.filterKey,
                index: cancelRejectionAnchor.current.index,
              });
              setCanceling(undefined);
            }
            await invalidateServices(
              queryClient,
              WorkService,
              DevSessionService,
            );
          }
        }}
      />
    </>
  );
}
