// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  focusManager,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import { DeviceState, RequestState } from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionService,
  type DevSession,
  type ListDevSessionsResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import {
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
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
import { refetchUnlessContinuationFailed } from "../complete-list-pagination.ts";
import { SetupEmpty } from "../components/setup.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  CopyValue,
  ErrorNotice,
  ListPagination,
  PageHeader,
  QueryBoundary,
  ShortId,
  StateBadge,
  useActionSignInNotice,
  usableQueryData,
} from "../components/ui.tsx";
import {
  enumLabel,
  formatTime,
  guestOsName,
  labels,
  memberName,
  PAUSE_TRANSITION_STATES,
  TERMINAL_REQUEST_STATES,
} from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  cachedDevSessionEnded,
  deletedDevSession,
  endCachedDevSession,
  syncListedDevSessions,
  updateCachedDevSession,
} from "../dev-session-cache.ts";
import {
  beginPendingPause,
  endPendingPause,
  pendingPauseKey,
  usePendingPauses,
} from "../dev-session-pending.ts";
import { useMembers } from "../members.ts";
import { useOpenerFocus } from "../use-opener-focus.ts";
import { canDeleteDevSession, canPauseDevSession } from "../roles.ts";
import { Link, orgPath, RouteId } from "../router.tsx";
import { useMobileTableLayout } from "../use-media-query.ts";
import { updateCachedRequest, updateCachedRunner } from "../work-list-cache.ts";
import { requestStateTone } from "./requests.tsx";

/** How often the list refreshes while a pause or a resume is in progress. */
const PAUSE_REFRESH_INTERVAL_MS = 5_000;

const DELETABLE_DEV_SESSION_STATES: ReadonlySet<RequestState> = new Set([
  RequestState.QUEUED,
  RequestState.STARTING,
  RequestState.RUNNING,
  RequestState.PAUSING,
  RequestState.PAUSED,
  RequestState.RESUME_QUEUED,
  RequestState.RESUMING,
]);

/**
 * Finds the mounted Pause or Resume action of a dev session in the current
 * layout. The table and card layouts replace each other at the mobile
 * breakpoint, so the action that started a request can leave the page.
 */
function pauseResumeActionFor(
  devSessionId: string,
): HTMLButtonElement | undefined {
  for (const action of document.querySelectorAll<HTMLButtonElement>(
    "[data-pause-dev-session-id]",
  )) {
    if (action.dataset.pauseDevSessionId === devSessionId) return action;
  }
  return undefined;
}

/** Owner filter of the dev session list. */
enum OwnerFilter {
  Everyone = "everyone",
  Mine = "mine",
}

/** Lists each loaded dev session once, at its first position. */
function devSessionsById(
  data: InfiniteData<ListDevSessionsResponse> | undefined,
) {
  return uniqueRows(
    data?.pages,
    (page) => page.devSessions,
    (session) => session.devSessionId,
  );
}

/**
 * Renders a dev session label with its exact spaces before the shortened ID.
 * Labels can differ only by leading, trailing or repeated spaces, so the label
 * must keep them as written.
 */
function DevSessionLabel({ label }: { label: string }) {
  if (label === "") return null;
  return (
    <>
      <span className="dev-session-label">{label}</span>{" "}
    </>
  );
}

/**
 * Route `dev-sessions`: dev session metadata of the organization. The owner of
 * a session can pause and resume it. The route shows no command, output or file
 * content and runs no command; commands and
 * file transfers are available only through the CLI, the MCP server and
 * the SDKs.
 */
export function DevSessionsPage() {
  const { lang, t, rich } = useI18n();
  const { organizationId, role, userId } = useOrg();
  const sandrunCommand = `delino sandrun --org ${organizationId}`;
  const createSessionCommand = `${sandrunCommand} session create <profile-name>`;
  const queryClient = useQueryClient();
  const [owner, setOwner] = useState<OwnerFilter>(OwnerFilter.Everyone);
  const [includeEnded, setIncludeEnded] = useState(false);
  const [deletingId, setDeletingId] = useState<string>();
  const [showQuickStart, setShowQuickStart] = useState(true);
  const quickStartId = useId();
  const quickStartTitleId = `${quickStartId}-title`;
  const quickStartActionId = `${quickStartId}-action`;
  const quickStartContentId = `${quickStartId}-content`;
  const mobileCards = useMobileTableLayout();
  const { members } = useMembers(organizationId);
  const names = useMemo(
    () => new Map(members.map((member) => [member.userId, member.displayName])),
    [members],
  );
  const transport = useTransport();
  const listOptions = createInfiniteQueryOptions(
    DevSessionService.method.listDevSessions,
    {
      organizationId,
      pageSize: PAGE_SIZE,
      pageToken: "",
      owner:
        owner === OwnerFilter.Mine
          ? { case: "ownedByCaller", value: true }
          : { case: undefined },
      includeEnded,
    },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: nextPageTokenUnlessRepeated,
    },
  );
  const list = useInfiniteQuery({
    ...listOptions,
    queryFn: async (context) => {
      const requestStartedAt = Date.now();
      const page = await listOptions.queryFn(context);
      return syncListedDevSessions(
        queryClient,
        transport,
        organizationId,
        context.queryKey,
        page,
        requestStartedAt,
      );
    },
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
  });
  const showsPauseTransition =
    list.data?.pages.some((page) =>
      page.devSessions.some((session) =>
        PAUSE_TRANSITION_STATES.has(session.state),
      ),
    ) ?? false;
  // React Query restarts refetchInterval on every query update, so loading a
  // later page with Show more would postpone the transition poll. Keep the
  // poll on its own five second schedule, and skip it while a failed
  // continuation keeps its retry, because an automatic refresh restarts at
  // the first page and would clear the retry without loading its page.
  const continuationFailed = list.isFetchNextPageError;
  useEffect(() => {
    if (!showsPauseTransition || continuationFailed) return;
    const timer = setInterval(() => {
      if (!focusManager.isFocused()) return;
      void list.refetch({ cancelRefetch: false });
    }, PAUSE_REFRESH_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [showsPauseTransition, continuationFailed, list.refetch]);
  const { signInError, startAction } = useActionSignInNotice();
  // The dev sessions whose pause or resume request has no answer yet. The guard
  // lives outside the page, so it also holds after a route change remounts it.
  const pendingPauseIds = usePendingPauses(queryClient);
  const pause = useMutation(DevSessionService.method.pauseDevSession);
  const resume = useMutation(DevSessionService.method.resumeDevSession);
  // The dev session whose Pause or Resume action sent the latest request from
  // this page. A browser drops the focus of a button that becomes disabled, so
  // the action gets the focus back once its request settles and it is available
  // again, unless the user moved the focus elsewhere.
  const pauseAttempted = useRef<string | undefined>(undefined);
  const previousPendingPauseIds = useRef(pendingPauseIds);
  useLayoutEffect(() => {
    const previous = previousPendingPauseIds.current;
    previousPendingPauseIds.current = pendingPauseIds;
    const id = pauseAttempted.current;
    if (id === undefined) return;
    const key = pendingPauseKey(organizationId, id);
    // Wait while the request keeps the action disabled.
    if (pendingPauseIds.has(key)) return;
    // The button never committed as disabled, so the browser dropped no focus.
    if (!previous.has(key)) return;
    pauseAttempted.current = undefined;
    const active = document.activeElement;
    if (
      active !== null &&
      active.isConnected &&
      active !== document.body &&
      active !== document.documentElement
    ) {
      return;
    }
    const action = pauseResumeActionFor(id);
    if (action !== undefined && !action.disabled) {
      action.focus({ preventScroll: true });
    }
  }, [pendingPauseIds, organizationId]);
  async function changePause(session: DevSession) {
    const id = session.devSessionId;
    const key = pendingPauseKey(organizationId, id);
    if (!beginPendingPause(queryClient, key)) return;
    pauseAttempted.current = id;
    const result = startAction();
    const actionStartedAt = Date.now();
    let succeeded = false;
    try {
      const request = { organizationId, devSessionId: id };
      const response =
        session.state === RequestState.PAUSED
          ? await resume.mutateAsync(request)
          : await pause.mutateAsync(request);
      succeeded = true;
      result.reportSuccess();
      await updateCachedDevSession(
        queryClient,
        transport,
        organizationId,
        response.devSession,
        actionStartedAt,
      );
    } catch (error) {
      result.reportError(error);
    } finally {
      endPendingPause(queryClient, key);
    }
    // A rejected action also refreshes the work lists, because its usual cause
    // is a state that changed after the list was read. Only a successful write
    // records an audit event, so a rejection must leave an in-flight Audit read
    // alone.
    await Promise.all([
      invalidateServices(queryClient, DevSessionService, WorkService),
      ...(succeeded
        ? [refreshAuditEventsAfterWrite(queryClient, transport, organizationId)]
        : []),
    ]);
  }
  const remove = useMutation(DevSessionService.method.deleteDevSession, {
    onSuccess: async (response, variables) => {
      // Retire actions on all three lists before a refresh can fail.
      const ended = deletedDevSession(response.devSession);
      const org = variables.organizationId!;
      await Promise.all([
        endCachedDevSession(queryClient, transport, org, ended),
        updateCachedRequest(queryClient, transport, org, ended),
        updateCachedRunner(queryClient, transport, org, ended),
      ]);
      await Promise.all([
        invalidateServices(queryClient, DevSessionService, WorkService),
        refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
      ]);
    },
  });
  function canDeleteSession(session: DevSession) {
    return (
      DELETABLE_DEV_SESSION_STATES.has(session.state) &&
      canDeleteDevSession(role, userId, session)
    );
  }
  function canDeleteSelection(
    data: InfiniteData<ListDevSessionsResponse> | undefined,
  ) {
    if (deletingId === undefined) return false;
    const selected = devSessionsById(data).find(
      (session) => session.devSessionId === deletingId,
    );
    return selected !== undefined && canDeleteSession(selected);
  }
  const deleteOpen = canDeleteSelection(usableQueryData(list));
  if (deletingId !== undefined && !deleteOpen) {
    setDeletingId(undefined);
  }
  const deletingSession =
    deletingId === undefined
      ? undefined
      : devSessionsById(usableQueryData(list)).find(
          (session) => session.devSessionId === deletingId,
        );
  // The delete dialog stays mounted, but its opener leaves the page when the
  // delete succeeds, so the focus needs the page heading as a fallback.
  const setDeleteOpener = useOpenerFocus(deleteOpen);
  const openDelete = (sessionId: string, opener: HTMLElement) => {
    setDeleteOpener(opener);
    setDeletingId(sessionId);
  };
  const repeatedContinuation = hasRepeatedContinuation(list.data);
  const restart = () =>
    queryClient.resetQueries({
      queryKey: listOptions.queryKey,
      exact: true,
    });

  return (
    <>
      <PageHeader
        title={t("devSessions.title")}
        description={t("devSessions.description")}
      />
      <section
        className="section quickstart-card"
        aria-labelledby={quickStartTitleId}
      >
        <div className="section-header">
          <div>
            <h2 id={quickStartTitleId}>{t("devSessions.quickStart.title")}</h2>
            <p className="muted section-description">
              {t("devSessions.quickStart.description")}
            </p>
          </div>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            aria-labelledby={`${quickStartActionId} ${quickStartTitleId}`}
            aria-expanded={showQuickStart}
            aria-controls={quickStartContentId}
            onClick={() => setShowQuickStart((current) => !current)}
          >
            <span id={quickStartActionId}>
              {showQuickStart
                ? t("devSessions.quickStart.hide")
                : t("devSessions.quickStart.show")}
            </span>
          </Button>
        </div>
        <div id={quickStartContentId} hidden={!showQuickStart}>
          {showQuickStart ? (
            <div className="quickstart-body">
              <div className="quickstart-command">
                <span className="quickstart-label">
                  {t("devSessions.quickStart.cliLabel")}
                </span>
                <CopyValue
                  label={(translate) =>
                    translate("devSessions.quickStart.cliLabel")
                  }
                  value={createSessionCommand}
                />
              </div>
              <div className="quickstart-command">
                <span className="quickstart-label">
                  {t("devSessions.quickStart.mcpLabel")}
                </span>
                <CopyValue
                  label={(translate) =>
                    translate("devSessions.quickStart.mcpLabel")
                  }
                  value={`delino mcp --org ${organizationId}`}
                />
              </div>
              <p className="muted quickstart-hint">
                {rich("devSessions.quickStart.profileHint", {
                  placeholder: <code>{"<profile-name>"}</code>,
                  link: (
                    <Link to={orgPath(RouteId.Profiles, organizationId)}>
                      {t("devSessions.quickStart.profilesLink")}
                    </Link>
                  ),
                  command: <code>{sandrunCommand} session profiles</code>,
                })}
              </p>
              <p className="muted quickstart-hint">
                {rich("devSessions.empty.apiKey", {
                  link: (
                    <Link to={orgPath(RouteId.ApiKeys, organizationId)}>
                      {t("apiKeys.createDialog.title")}
                    </Link>
                  ),
                })}
              </p>
            </div>
          ) : null}
        </div>
      </section>
      <div className="filters filters-card">
        <Select
          label={t("devSessions.column.owner")}
          value={owner}
          onValueChange={(v) =>
            setOwner((v as OwnerFilter) ?? OwnerFilter.Everyone)
          }
        >
          <SelectOption value={OwnerFilter.Everyone}>
            {t("devSessions.filter.everyone")}
          </SelectOption>
          <SelectOption value={OwnerFilter.Mine}>
            {t("devSessions.filter.mine")}
          </SelectOption>
        </Select>
        <Checkbox
          label={t("devSessions.filter.showEnded")}
          checked={includeEnded}
          onCheckedChange={(checked) => setIncludeEnded(checked === true)}
        />
      </div>
      {signInError === undefined ? null : <ErrorNotice error={signInError} />}
      <QueryBoundary query={list} loading={t("devSessions.loading")}>
        {(data) => {
          const sessions = devSessionsById(data);
          return sessions.length === 0 ? (
            <SetupEmpty
              organizationId={organizationId}
              title={t("devSessions.empty.title")}
            >
              {rich("devSessions.empty.description", {
                command: <code>{createSessionCommand}</code>,
              })}{" "}
              {rich("devSessions.empty.apiKey", {
                link: (
                  <Link to={orgPath(RouteId.ApiKeys, organizationId)}>
                    {t("apiKeys.createDialog.title")}
                  </Link>
                ),
              })}
            </SetupEmpty>
          ) : mobileCards ? (
            <ul className="data-card-list" aria-label={t("devSessions.title")}>
              {sessions.map((s) => {
                const ended = TERMINAL_REQUEST_STATES.has(s.state);
                const showPause =
                  canPauseDevSession(role, userId, s) &&
                  (s.state === RequestState.RUNNING ||
                    s.state === RequestState.PAUSED);
                const showDelete = canDeleteSession(s);
                return (
                  <li key={s.devSessionId} className="data-card">
                    <div className="data-card-head">
                      <span className="data-card-title">
                        <DevSessionLabel label={s.label} />
                        <ShortId id={s.devSessionId} />
                      </span>
                      <span className="data-card-status">
                        <StateBadge
                          text={t(enumLabel(labels.requestState, s.state))}
                          tone={requestStateTone(s.state)}
                        />
                        {!ended && s.deviceState === DeviceState.OFFLINE ? (
                          <StateBadge
                            text={t("devSessions.deviceOffline")}
                            tone={BadgeVariant.DangerSubtle}
                          />
                        ) : null}
                      </span>
                    </div>
                    <PauseTime session={s} className="data-card-subtitle" />
                    <dl className="data-card-fields">
                      <div className="data-card-field">
                        <dt>{t("devSessions.column.owner")}</dt>
                        <dd>
                          {memberName(names, s.ownerUserId)}
                          {s.ownerUserId === userId ? (
                            <span className="muted"> {t("common.you")}</span>
                          ) : null}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.profile")}</dt>
                        <dd>
                          {s.runnerProfileName || (
                            <ShortId id={s.runnerProfileId} />
                          )}
                        </dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.guestOs")}</dt>
                        <dd>{guestOsName(s.guestOs, t)}</dd>
                      </div>
                      <div className="data-card-field">
                        <dt>{t("common.column.queued")}</dt>
                        <dd>{formatTime(s.queuedAt, lang)}</dd>
                      </div>
                      {ended ? (
                        <div className="data-card-field data-card-field-wide">
                          <dt>{t("common.column.endReason")}</dt>
                          <dd>
                            {t(enumLabel(labels.requestEndReason, s.endReason))}
                          </dd>
                        </div>
                      ) : null}
                    </dl>
                    {showPause || showDelete ? (
                      <div className="data-card-actions">
                        {showPause ? (
                          <Button
                            variant={ButtonVariant.Secondary}
                            size={ButtonSize.Small}
                            data-pause-dev-session-id={s.devSessionId}
                            disabled={pendingPauseIds.has(
                              pendingPauseKey(organizationId, s.devSessionId),
                            )}
                            onClick={() => void changePause(s)}
                          >
                            {s.state === RequestState.PAUSED
                              ? t("devSessions.resume")
                              : t("devSessions.pause")}
                          </Button>
                        ) : null}
                        {showDelete ? (
                          <Button
                            variant={ButtonVariant.Danger}
                            size={ButtonSize.Small}
                            onClick={(event) =>
                              openDelete(s.devSessionId, event.currentTarget)
                            }
                          >
                            {t("common.delete")}
                          </Button>
                        ) : null}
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
              aria-label={t("devSessions.tableRegion")}
              tabIndex={0}
            >
              <table className="table" aria-label={t("devSessions.title")}>
                <thead>
                  <tr>
                    <th scope="col">{t("devSessions.column.session")}</th>
                    <th scope="col">{t("devSessions.column.owner")}</th>
                    <th scope="col">{t("common.column.profile")}</th>
                    <th scope="col">{t("common.column.guestOs")}</th>
                    <th scope="col">{t("common.column.state")}</th>
                    <th scope="col">{t("common.column.endReason")}</th>
                    <th scope="col">{t("common.column.queued")}</th>
                    <th scope="col">{t("common.column.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {sessions.map((s) => {
                    const ended = TERMINAL_REQUEST_STATES.has(s.state);
                    const showPause =
                      canPauseDevSession(role, userId, s) &&
                      (s.state === RequestState.RUNNING ||
                        s.state === RequestState.PAUSED);
                    const showDelete = canDeleteSession(s);
                    return (
                      <tr key={s.devSessionId}>
                        <td>
                          <DevSessionLabel label={s.label} />
                          <ShortId id={s.devSessionId} />
                        </td>
                        <td>
                          {memberName(names, s.ownerUserId)}
                          {s.ownerUserId === userId ? (
                            <span className="muted"> {t("common.you")}</span>
                          ) : null}
                        </td>
                        <td>
                          {s.runnerProfileName || (
                            <ShortId id={s.runnerProfileId} />
                          )}
                        </td>
                        <td>{guestOsName(s.guestOs, t)}</td>
                        <td>
                          <StateBadge
                            text={t(enumLabel(labels.requestState, s.state))}
                            tone={requestStateTone(s.state)}
                          />
                          {!ended && s.deviceState === DeviceState.OFFLINE ? (
                            <>
                              {" "}
                              <StateBadge
                                text={t("devSessions.deviceOffline")}
                                tone={BadgeVariant.DangerSubtle}
                              />
                            </>
                          ) : null}
                          <PauseTime session={s} />
                        </td>
                        <td>
                          {ended
                            ? t(enumLabel(labels.requestEndReason, s.endReason))
                            : "—"}
                        </td>
                        <td>{formatTime(s.queuedAt, lang)}</td>
                        <td>
                          {showPause || showDelete ? (
                            <div className="table-actions">
                              {showPause ? (
                                <Button
                                  variant={ButtonVariant.Secondary}
                                  size={ButtonSize.Small}
                                  data-pause-dev-session-id={s.devSessionId}
                                  disabled={pendingPauseIds.has(
                                    pendingPauseKey(
                                      organizationId,
                                      s.devSessionId,
                                    ),
                                  )}
                                  onClick={() => void changePause(s)}
                                >
                                  {s.state === RequestState.PAUSED
                                    ? t("devSessions.resume")
                                    : t("devSessions.pause")}
                                </Button>
                              ) : null}
                              {showDelete ? (
                                <Button
                                  variant={ButtonVariant.Danger}
                                  size={ButtonSize.Small}
                                  onClick={(event) =>
                                    openDelete(
                                      s.devSessionId,
                                      event.currentTarget,
                                    )
                                  }
                                >
                                  {t("common.delete")}
                                </Button>
                              ) : null}
                            </div>
                          ) : null}
                        </td>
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
        title={t("devSessions.deleteDialog.title")}
        description={
          deletingSession === undefined ? (
            t("devSessions.deleteDialog.description")
          ) : (
            <>
              <span className="confirm-dialog-target">
                {t("devSessions.deleteDialog.target", {
                  devSessionId: deletingSession.devSessionId,
                  label: deletingSession.label || "—",
                })}
              </span>{" "}
              {t("devSessions.deleteDialog.description")}
            </>
          )
        }
        confirmLabel={t("devSessions.deleteDialog.confirm")}
        onConfirm={async () => {
          if (
            deletingId === undefined ||
            cachedDevSessionEnded(
              queryClient,
              transport,
              organizationId,
              deletingId,
            ) ||
            !canDeleteSelection(
              usableQueryData(queryClient.getQueryState(listOptions.queryKey)),
            )
          )
            return;
          await remove.mutateAsync({
            organizationId,
            devSessionId: deletingId,
          });
        }}
      />
    </>
  );
}

/**
 * When the session was paused, or when its owner asked for the resume that
 * still waits or runs.
 */
function PauseTime({
  session,
  className,
}: {
  session: DevSession;
  className?: string;
}) {
  const { lang, t } = useI18n();
  const resuming =
    session.state === RequestState.RESUME_QUEUED ||
    session.state === RequestState.RESUMING;
  const time = resuming ? session.resumeQueuedAt : session.pausedAt;
  if (
    time === undefined ||
    (!resuming && session.state !== RequestState.PAUSED)
  ) {
    return null;
  }
  return (
    <div className={className ? `muted ${className}` : "muted"}>
      {t(resuming ? "devSessions.resumeQueuedAt" : "devSessions.pausedAt", {
        time: formatTime(time, lang),
      })}
    </div>
  );
}
