// SPDX-License-Identifier: Apache-2.0
import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import {
  createConnectQueryKey,
  useInfiniteQuery,
} from "@connectrpc/connect-query";
import {
  type AuditEvent,
  AuditService,
  type ListAuditEventsResponse,
} from "@delino/sandrun-protos/v1/audit_pb";
import { useQueryClient } from "@tanstack/react-query";
import { useMemo } from "react";
import { PAGE_SIZE } from "../api.ts";
import { refetchUnlessContinuationFailed } from "../complete-list-pagination.ts";
import { useOrg } from "../components/shell.tsx";
import {
  CopyValue,
  Empty,
  ListPagination,
  PageHeader,
  QueryBoundary,
  ShortId,
} from "../components/ui.tsx";
import { enumLabel, formatPreciseTime, labels, memberName } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { useMembers } from "../members.ts";
import { useMobileTableLayout } from "../use-media-query.ts";

/**
 * The precise event time as visible text and a machine-readable timestamp.
 * Seconds and the local time zone keep events in the same minute distinct on
 * desktop and touch screens, where a hover title is unavailable.
 */
function EventTime({ ts, lang }: { ts: Timestamp | undefined; lang: string }) {
  return ts === undefined ? (
    <>—</>
  ) : (
    <time dateTime={timestampDate(ts).toISOString()}>
      {formatPreciseTime(ts, lang)}
    </time>
  );
}

/**
 * The full ID of an audit target with a copy action, so reading or copying it
 * needs no hover. The kind and ID in the label tell the copy buttons apart.
 */
function TargetId({ kind, id }: { kind: string; id: string }) {
  return <CopyValue label={`${kind} ${id}`} value={id} />;
}

/**
 * How an audit event reached the API besides the user: the personal API key
 * and the calling service of a delegated call. Both appear as visible text, so
 * reading them needs no hover. The console has no mapping from a Logto client
 * ID to a product name, so the full client ID identifies the service.
 */
function ActorVia({
  apiKeyId,
  clientId,
}: {
  apiKeyId: string;
  clientId: string;
}) {
  const { rich } = useI18n();
  return (
    <>
      {apiKeyId !== "" ? (
        <span className="muted">
          {" "}
          {rich("audit.withApiKey", { key: <ShortId id={apiKeyId} /> })}
        </span>
      ) : null}
      {clientId !== "" ? (
        <span className="muted">
          {" "}
          {rich("audit.viaService", {
            client: <code className="client-id">{clientId}</code>,
          })}
        </span>
      ) : null}
    </>
  );
}

/** Lists each loaded audit event once, at its first position. */
function auditEventsById(
  data: { pages: readonly ListAuditEventsResponse[] } | undefined,
) {
  const events = new Map<string, AuditEvent>();
  for (const page of data?.pages ?? []) {
    for (const event of page.events) {
      if (!events.has(event.auditEventId)) {
        events.set(event.auditEventId, event);
      }
    }
  }
  return [...events.values()];
}

/** Route `audit`: audit events of the organization, newest first. */
export function AuditPage() {
  const { lang, t } = useI18n();
  const { organizationId } = useOrg();
  const mobileCards = useMobileTableLayout();
  const { members } = useMembers(organizationId);
  const names = useMemo(
    () => new Map(members.map((member) => [member.userId, member.displayName])),
    [members],
  );
  const queryClient = useQueryClient();
  const input = { organizationId, pageSize: PAGE_SIZE, pageToken: "" };
  const list = useInfiniteQuery(AuditService.method.listAuditEvents, input, {
    pageParamKey: "pageToken",
    // A repeated cursor cannot advance the list, so stop offering Show more.
    getNextPageParam: (last, _pages, _lastPageParam, pageParams) => {
      const next = last.nextPageToken;
      return next !== "" && !pageParams.includes(next) ? next : undefined;
    },
    // A failed continuation keeps its loaded rows and Start over until the
    // person acts. An automatic refresh would restart at the first page.
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
  });

  // An expired page token cannot succeed on retry, so drop the loaded pages
  // and fetch the first page again with a fresh empty token.
  const restart = () =>
    void queryClient.resetQueries({
      queryKey: createConnectQueryKey({
        schema: AuditService.method.listAuditEvents,
        input,
        cardinality: "infinite",
      }),
    });

  return (
    <>
      <PageHeader
        title={t("audit.title")}
        description={t("audit.description")}
      />
      <QueryBoundary query={list} loading={t("audit.loading")}>
        {(data) => {
          const events = auditEventsById(data);
          return events.length === 0 ? (
            <Empty title={t("audit.empty")} />
          ) : mobileCards ? (
            <ul className="data-card-list" aria-label={t("audit.title")}>
              {events.map((e) => (
                <li key={e.auditEventId} className="data-card">
                  <div className="data-card-head">
                    <span className="data-card-title">
                      {t(enumLabel(labels.auditAction, e.action))}
                    </span>
                    <span className="muted data-card-time">
                      <EventTime ts={e.createTime} lang={lang} />
                    </span>
                  </div>
                  <dl className="data-card-fields">
                    <div
                      className={
                        e.actorApiKeyId !== "" || e.actorClientId !== ""
                          ? "data-card-field data-card-field-wide"
                          : "data-card-field"
                      }
                    >
                      <dt>{t("audit.column.actor")}</dt>
                      <dd>
                        {memberName(names, e.actorUserId)}
                        <ActorVia
                          apiKeyId={e.actorApiKeyId}
                          clientId={e.actorClientId}
                        />
                      </dd>
                    </div>
                    <div
                      className={
                        e.targetId !== ""
                          ? "data-card-field data-card-field-wide"
                          : "data-card-field"
                      }
                    >
                      <dt>{t("audit.column.target")}</dt>
                      <dd>
                        {t(enumLabel(labels.auditTargetKind, e.targetKind))}{" "}
                        {e.targetId !== "" ? (
                          <TargetId
                            kind={t(
                              enumLabel(labels.auditTargetKind, e.targetKind),
                            )}
                            id={e.targetId}
                          />
                        ) : null}
                      </dd>
                    </div>
                    <div className="data-card-field">
                      <dt>{t("audit.column.subject")}</dt>
                      <dd>
                        {e.subjectUserId === ""
                          ? "—"
                          : memberName(names, e.subjectUserId)}
                      </dd>
                    </div>
                  </dl>
                </li>
              ))}
            </ul>
          ) : (
            <div
              className="table-wrap"
              role="region"
              aria-label={t("audit.tableRegion")}
              tabIndex={0}
            >
              <table className="table" aria-label={t("audit.title")}>
                <thead>
                  <tr>
                    <th scope="col">{t("audit.column.time")}</th>
                    <th scope="col">{t("audit.column.action")}</th>
                    <th scope="col">{t("audit.column.actor")}</th>
                    <th scope="col">{t("audit.column.target")}</th>
                    <th scope="col">{t("audit.column.subject")}</th>
                  </tr>
                </thead>
                <tbody>
                  {events.map((e) => (
                    <tr key={e.auditEventId}>
                      <td>
                        <EventTime ts={e.createTime} lang={lang} />
                      </td>
                      <td className="wrap">
                        {t(enumLabel(labels.auditAction, e.action))}
                      </td>
                      <td className="wrap">
                        {memberName(names, e.actorUserId)}
                        <ActorVia
                          apiKeyId={e.actorApiKeyId}
                          clientId={e.actorClientId}
                        />
                      </td>
                      <td className="wrap">
                        {t(enumLabel(labels.auditTargetKind, e.targetKind))}{" "}
                        {e.targetId !== "" ? (
                          <TargetId
                            kind={t(
                              enumLabel(labels.auditTargetKind, e.targetKind),
                            )}
                            id={e.targetId}
                          />
                        ) : null}
                      </td>
                      <td className="wrap">
                        {e.subjectUserId === ""
                          ? "—"
                          : memberName(names, e.subjectUserId)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }}
      </QueryBoundary>
      <ListPagination query={list} onRestart={restart} />
    </>
  );
}
