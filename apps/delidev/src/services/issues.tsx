// SPDX-License-Identifier: Apache-2.0
import { ButtonVariant } from "delino-ui/button";
import { dateMs, formatAgo } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import {
  type Paging,
  readService,
  useServiceChanged,
  useServiceData,
  useServicePages,
} from "../queries.ts";
import { navigate } from "../router.tsx";
import { anyDashHref } from "../tools.ts";
import type { Connection, ServiceData } from "../types.ts";
import { OpenLink, Segments } from "../ui/actions.tsx";
import { ChangeButton, WriteAccess } from "../ui/change-button.tsx";
import { useChoice } from "../ui/choice.ts";
import { Loading, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Picker } from "../ui/picker.tsx";
import { Facts, List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import { serviceName } from "./catalog.ts";
import type { ServiceScreenProps } from "./screens.ts";
import { type AttentionItem, oldest, type SummaryReader } from "./summary.ts";

export interface Organization {
  slug: string;
  name: string;
}

export interface Issue {
  id: string;
  name: string;
  title: string;
  culprit: string | null;
  level: string;
  status: string;
  project: { id: string; slug: string | null; name: string } | null;
  eventCount: number | null;
  userCount: number | null;
  firstSeen: string | null;
  lastSeen: string | null;
  webUrl: string | null;
}

interface Frame {
  file: string | null;
  function: string | null;
  line: number | null;
  inApp: boolean;
}

export interface IssueEvent {
  id: string;
  title: string;
  message: string | null;
  platform: string | null;
  receivedAt: string | null;
  exceptions: { type: string | null; value: string | null; frames: Frame[] }[];
}

interface OrganizationPage {
  organizations: Organization[];
  nextCursor: string | null;
}

interface IssuePage {
  issues: Issue[];
  nextCursor: string | null;
}

/** The status filters, as route segments. */
enum IssueFilter {
  Unresolved = "unresolved",
  Ignored = "ignored",
  Resolved = "resolved",
}

const filters = [
  [IssueFilter.Unresolved, "issues.unresolved"],
  [IssueFilter.Ignored, "issues.ignored"],
  [IssueFilter.Resolved, "issues.resolved"],
] as const;

export const organizationPaging: Paging<OrganizationPage, Organization> = {
  argument: "cursor",
  items: (page) => page.organizations,
  next: (page) => page.nextCursor,
};

const issuePaging: Paging<IssuePage, Issue> = {
  argument: "cursor",
  items: (page) => page.issues,
  next: (page) => page.nextCursor,
};

/**
 * Routes: `<filter>/<organization>` for a list, where the organization is
 * optional, and `<filter>/<organization>/<issue ID>` for an issue.
 */
export function IssuesScreen({ connection, route }: ServiceScreenProps) {
  const { lang, plural, t } = useI18n();
  const filter =
    filters.find(([value]) => value === route[0])?.[0] ??
    IssueFilter.Unresolved;
  const organizations = useServicePages(
    connection.id,
    "issue_organizations_list",
    {},
    organizationPaging,
  );
  const { selected, searching, select } = useChoice(
    connection.id,
    "organization",
    organizations,
    ({ slug }) => slug,
    // A link from the home screen names its organization.
    route[1],
  );
  const organization = route[1] ?? selected?.slug;
  const issueId = route[2];
  const issues = useServicePages(
    connection.id,
    "issues_list",
    { organization, query: `is:${filter}` },
    issuePaging,
    organization !== undefined,
  );

  return (
    <ListDetail
      detailLabel={t("issues.detail")}
      list={
        <>
          <ServiceList
            view={organizations}
            connection={connection}
            empty={t("issues.noOrganization")}
          >
            {() => (
              <Picker
                label={t("issues.organization")}
                view={organizations}
                selected={selected}
                idOf={({ slug }) => slug}
                nameOf={({ name }) => name}
                onSelect={(slug) => {
                  select(slug);
                  navigate(anyDashHref("c", connection.id, filter, slug));
                }}
              />
            )}
          </ServiceList>
          <Segments
            label={t("issues.status")}
            value={filter}
            options={filters}
            onSelect={(value) =>
              navigate(
                anyDashHref(
                  "c",
                  connection.id,
                  value,
                  ...(organization === undefined ? [] : [organization]),
                ),
              )
            }
          />
          {organization === undefined ? (
            searching ? (
              <Loading />
            ) : null
          ) : (
            <ServiceList
              view={issues}
              connection={connection}
              empty={t("issues.empty")}
            >
              {(items) => (
                <List label={t("service.issues")}>
                  {items.map((issue) => {
                    const seen = dateMs(issue.lastSeen);
                    return (
                      <Row
                        key={issue.id}
                        title={issue.title}
                        detail={[issue.culprit, impact(issue, plural)]
                          .filter(Boolean)
                          .join(", ")}
                        end={seen === null ? null : formatAgo(seen, lang)}
                        selected={issue.id === issueId}
                        to={anyDashHref(
                          "c",
                          connection.id,
                          filter,
                          organization,
                          issue.id,
                        )}
                      />
                    );
                  })}
                </List>
              )}
            </ServiceList>
          )}
        </>
      }
      detail={
        organization !== undefined && issueId !== undefined ? (
          <IssueDetail
            key={issueId}
            connection={connection}
            organization={organization}
            issueId={issueId}
          />
        ) : null
      }
    />
  );
}

/** The numbers that the service reports. */
function impact(
  { eventCount, userCount }: Issue,
  plural: ReturnType<typeof useI18n>["plural"],
): string {
  return [
    eventCount === null ? null : plural("issues.events", eventCount),
    userCount === null ? null : plural("issues.users", userCount),
  ]
    .filter(Boolean)
    .join(", ");
}

/** More frames than this rarely help on a phone. */
const MAX_FRAMES = 12;

function IssueDetail({
  connection,
  organization,
  issueId,
}: {
  connection: Connection;
  organization: string;
  issueId: string;
}) {
  const { lang, plural, t } = useI18n();
  const changed = useServiceChanged(connection.id);
  const args = { organization, issueId };
  const view = useServiceData<Issue>(connection.id, "issue_read", args);
  const event = useServiceData<IssueEvent>(
    connection.id,
    "issue_latest_event_read",
    args,
  );
  const time = (value: string | null) => {
    const ms = dateMs(value);
    return ms === null
      ? null
      : new Intl.DateTimeFormat(lang, {
          dateStyle: "medium",
          timeStyle: "short",
        }).format(ms);
  };
  return (
    <ServiceContent view={view} connection={connection}>
      {(issue) => {
        const change = async (command: "issue_resolve" | "issue_ignore") => {
          await call(command, {
            connectionId: connection.id,
            ...args,
            issueName: issue.name,
          });
          await changed();
        };
        const place = issue.project?.name ?? serviceName(connection.serviceId);
        return (
          <article className="card">
            <h2>{issue.title}</h2>
            <Facts
              items={[
                [
                  t("issues.name"),
                  issue.name === issue.title ? null : issue.name,
                ],
                [t("issues.project"), issue.project?.name],
                [t("issues.culprit"), issue.culprit || null],
                [t("issues.impact"), impact(issue, plural) || null],
                [t("issues.firstSeen"), time(issue.firstSeen)],
                [t("issues.lastSeen"), time(issue.lastSeen)],
              ]}
            />
            <ServiceContent view={event} connection={connection}>
              {(latest) => <Exceptions event={latest} />}
            </ServiceContent>
            <div className="buttons">
              {issue.status === "resolved" ? null : (
                <ChangeButton
                  connection={connection}
                  label={t("issues.resolve")}
                  variant={ButtonVariant.Primary}
                  title={t("issues.resolveTitle", { name: issue.name })}
                  description={
                    <ChangedIssue
                      issue={issue}
                      text={t("issues.resolveText", { project: place })}
                    />
                  }
                  confirmLabel={t("issues.resolve")}
                  onConfirm={() => change("issue_resolve")}
                />
              )}
              {issue.status === "ignored" ? null : (
                <ChangeButton
                  connection={connection}
                  label={t("issues.ignore")}
                  title={t("issues.ignoreTitle", { name: issue.name })}
                  description={
                    <ChangedIssue
                      issue={issue}
                      text={t("issues.ignoreText", { project: place })}
                    />
                  }
                  confirmLabel={t("issues.ignore")}
                  onConfirm={() => change("issue_ignore")}
                />
              )}
              <OpenLink url={issue.webUrl}>
                {t("common.openInBrowser")}
              </OpenLink>
            </div>
            <WriteAccess connection={connection} />
          </article>
        );
      }}
    </ServiceContent>
  );
}

function ChangedIssue({ issue, text }: { issue: Issue; text: string }) {
  return (
    <>
      <p>{text}</p>
      {issue.name === issue.title ? null : (
        <p>
          <strong>{issue.title}</strong>
        </p>
      )}
    </>
  );
}

function Exceptions({ event }: { event: IssueEvent }) {
  const { plural, t } = useI18n();
  if (event.exceptions.length === 0) {
    return event.message ? (
      <pre className="code-block">
        <code>{event.message}</code>
      </pre>
    ) : null;
  }
  return event.exceptions.map((exception, index) => {
    // The last frame is the newest one. Show it first.
    const newest = exception.frames.toReversed();
    const own = newest.filter((frame) => frame.inApp);
    const frames = (own.length > 0 ? own : newest).slice(0, MAX_FRAMES);
    return (
      // The service gives an exception no ID, and the list does not change.
      <div key={index} className="exception">
        <h3>{exception.type ?? t("issues.exception")}</h3>
        {exception.value ? <p>{exception.value}</p> : null}
        {frames.length > 0 ? (
          <pre className="code-block" tabIndex={0}>
            <code>
              {frames
                .map(
                  (frame) =>
                    `${frame.file ?? "?"}${frame.line === null ? "" : `:${frame.line}`}${frame.function ? `  ${frame.function}` : ""}`,
                )
                .join("\n")}
            </code>
          </pre>
        ) : null}
        {frames.length < exception.frames.length ? (
          <p className="muted">
            {plural(
              "issues.hiddenFrames",
              exception.frames.length - frames.length,
            )}
          </p>
        ) : null}
      </div>
    );
  });
}

/** The home screen reads the first organizations only. */
const MAX_SUMMARY_ORGANIZATIONS = 5;

export const readIssueSummary: SummaryReader = async ({ id: connectionId }) => {
  const organizations = await readService<OrganizationPage>(
    "issue_organizations_list",
    { connectionId },
  );
  const lists = await Promise.all(
    organizations.data.organizations
      .slice(0, MAX_SUMMARY_ORGANIZATIONS)
      .map(async ({ slug }) => ({
        slug,
        // A failed organization does not hide the others.
        result: await call<ServiceData<IssuePage>>("issues_list", {
          connectionId,
          organization: slug,
          query: `is:${IssueFilter.Unresolved}`,
        }),
      })),
  );
  const attention = lists.flatMap(({ slug, result }) =>
    (result.data?.issues ?? []).map((issue): AttentionItem => ({
      id: `${slug}/${issue.id}`,
      title: issue.title,
      status:
        issue.eventCount === null
          ? { kind: "text", text: "issues.unresolved" }
          : {
              kind: "count",
              text: "issues.events",
              count: issue.eventCount,
              more: false,
            },
      atMs: dateMs(issue.lastSeen),
      route: [IssueFilter.Unresolved, slug, issue.id],
    })),
  );
  return {
    status: {
      kind: "count",
      text: "status.unresolved",
      count: attention.length,
      more: lists.some(({ result }) => result.data?.nextCursor != null),
    },
    tone: Tone.Neutral,
    attention,
    ...oldest([organizations, ...lists.map(({ result }) => result)]),
  };
};
