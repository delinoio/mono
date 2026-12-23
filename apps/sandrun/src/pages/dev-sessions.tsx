// SPDX-License-Identifier: Apache-2.0
import {
  createInfiniteQueryOptions,
  useMutation,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Checkbox } from "delino-ui/checkbox";
import { Select, SelectOption } from "delino-ui/select";
import {
  DevSessionService,
  type DevSession,
  type ListDevSessionsResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { useMemo, useState } from "react";
import {
  refreshAuditEventsAfterWrite,
  invalidateServices,
  PAGE_SIZE,
} from "../api.ts";
import { SetupEmpty } from "../components/setup.tsx";
import { useOrg } from "../components/shell.tsx";
import {
  ConfirmDialog,
  CopyValue,
  ListPagination,
  PageHeader,
  QueryBoundary,
  ShortId,
  StateBadge,
  usableQueryData,
} from "../components/ui.tsx";
import {
  enumLabel,
  formatTime,
  guestOsName,
  labels,
  memberName,
  TERMINAL_REQUEST_STATES,
} from "../format.ts";
import { useI18n } from "../i18n.ts";
import {
  deletedDevSession,
  endCachedDevSession,
} from "../dev-session-cache.ts";
import { useMembers } from "../members.ts";
import { canDeleteDevSession } from "../roles.ts";
import { Link, orgPath, RouteId } from "../router.tsx";
import { requestStateTone } from "./requests.tsx";

/** Owner filter of the dev session list. */
export enum OwnerFilter {
  Everyone = "everyone",
  Mine = "mine",
}

/**
 * Route `dev-sessions`: dev session metadata of the organization. It shows
 * no command, output or file content and runs no command; commands and
 * file transfers are available only through the CLI, the MCP server and
 * the SDKs.
 */
export function DevSessionsPage() {
  const { lang, t, rich } = useI18n();
  const { organizationId, role, userId } = useOrg();
  const queryClient = useQueryClient();
  const [owner, setOwner] = useState<OwnerFilter>(OwnerFilter.Everyone);
  const [includeEnded, setIncludeEnded] = useState(false);
  const [deletingId, setDeletingId] = useState<string>();
  const [showQuickStart, setShowQuickStart] = useState(true);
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
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  );
  const list = useInfiniteQuery(listOptions);
  const remove = useMutation(DevSessionService.method.deleteDevSession, {
    onSuccess: async (response, variables) => {
      // Apply the confirmed terminal result to the cached lists before they
      // refetch, so a pending or failed read cannot offer Delete again.
      await endCachedDevSession(
        queryClient,
        transport,
        variables.organizationId!,
        deletedDevSession(response.devSession),
      );
      await Promise.all([
        invalidateServices(queryClient, DevSessionService, WorkService),
        refreshAuditEventsAfterWrite(queryClient, transport, organizationId),
      ]);
    },
  });
  function canDeleteSession(session: DevSession) {
    return (
      !TERMINAL_REQUEST_STATES.has(session.state) &&
      canDeleteDevSession(role, userId, session)
    );
  }
  function canDeleteSelection(
    data: InfiniteData<ListDevSessionsResponse> | undefined,
  ) {
    if (deletingId === undefined) return false;
    const selected = data?.pages
      .flatMap((page) => page.devSessions)
      .find((session) => session.devSessionId === deletingId);
    return selected !== undefined && canDeleteSession(selected);
  }
  const deleteOpen = canDeleteSelection(usableQueryData(list));
  if (deletingId !== undefined && !deleteOpen) {
    setDeletingId(undefined);
  }

  return (
    <>
      <PageHeader
        title={t("devSessions.title")}
        description={t("devSessions.description")}
      />
      <section
        className="section quickstart-card"
        aria-labelledby="dev-quickstart-title"
      >
        <div className="section-header">
          <div>
            <h2 id="dev-quickstart-title">
              {t("devSessions.quickStart.title")}
            </h2>
            <p className="muted section-description">
              {t("devSessions.quickStart.description")}
            </p>
          </div>
          <Button
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={() => setShowQuickStart((current) => !current)}
          >
            {showQuickStart
              ? t("devSessions.quickStart.hide")
              : t("devSessions.quickStart.show")}
          </Button>
        </div>
        {showQuickStart ? (
          <div className="quickstart-body">
            <div className="quickstart-command">
              <span className="quickstart-label">
                {t("devSessions.quickStart.cliLabel")}
              </span>
              <CopyValue
                label={t("devSessions.quickStart.cliLabel")}
                value="sandrun session create <profile-name>"
              />
            </div>
            <div className="quickstart-command">
              <span className="quickstart-label">
                {t("devSessions.quickStart.mcpLabel")}
              </span>
              <CopyValue
                label={t("devSessions.quickStart.mcpLabel")}
                value="sandrun mcp"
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
                command: <code>sandrun session profiles</code>,
              })}
            </p>
            <p className="muted quickstart-hint">
              {rich("devSessions.empty.apiKey", {
                link: (
                  <Link to={orgPath(RouteId.ApiKeys, organizationId)}>
                    {t("devSessions.empty.apiKeyLink")}
                  </Link>
                ),
              })}
            </p>
          </div>
        ) : null}
      </section>
      <div className="filters filters-card">
        <Select
          label={t("devSessions.filter.owner")}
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
      <QueryBoundary query={list} loading={t("devSessions.loading")}>
        {(data) => {
          const sessions = data.pages.flatMap((p) => p.devSessions);
          return sessions.length === 0 ? (
            <SetupEmpty
              organizationId={organizationId}
              title={t("devSessions.empty.title")}
            >
              {rich("devSessions.empty.description", {
                command: (
                  <code>sandrun session create &lt;profile-name&gt;</code>
                ),
              })}{" "}
              {rich("devSessions.empty.apiKey", {
                link: (
                  <Link to={orgPath(RouteId.ApiKeys, organizationId)}>
                    {t("devSessions.empty.apiKeyLink")}
                  </Link>
                ),
              })}
            </SetupEmpty>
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
                    return (
                      <tr key={s.devSessionId}>
                        <td>
                          {s.label !== "" ? `${s.label} ` : null}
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
                        </td>
                        <td>
                          {ended
                            ? t(enumLabel(labels.requestEndReason, s.endReason))
                            : "—"}
                        </td>
                        <td>{formatTime(s.queuedAt, lang)}</td>
                        <td>
                          {canDeleteSession(s) ? (
                            <Button
                              variant={ButtonVariant.Danger}
                              size={ButtonSize.Small}
                              onClick={() => setDeletingId(s.devSessionId)}
                            >
                              {t("common.delete")}
                            </Button>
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
      <ListPagination query={list} />
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => !open && setDeletingId(undefined)}
        title={t("devSessions.deleteDialog.title")}
        description={t("devSessions.deleteDialog.description")}
        confirmLabel={t("devSessions.deleteDialog.confirm")}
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
            devSessionId: deletingId,
          });
        }}
      />
    </>
  );
}
