// SPDX-License-Identifier: Apache-2.0
import { Button, ButtonVariant } from "delino-ui/button";
import { TextField } from "delino-ui/text-field";
import { type FormEvent, useState } from "react";
import { dateMs, formatAgo, formatNumber, formatPercent } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { call, ErrorCode } from "../ipc.ts";
import { numberedPages, useServiceData, useServicePages } from "../queries.ts";
import { Link, navigate } from "../router.tsx";
import { anyDashHref } from "../tools.ts";
import type { Connection, ServiceData } from "../types.ts";
import { OpenLink, Segments } from "../ui/actions.tsx";
import { type ChartSeries, LineChart } from "../ui/chart.tsx";
import { readChoice, useChoice } from "../ui/choice.ts";
import { Empty, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Picker } from "../ui/picker.tsx";
import { List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import { DataTable } from "../ui/table.tsx";
import type { ServiceScreenProps } from "./screens.ts";
import { oldest, type SummaryReader } from "./summary.ts";

export interface Named {
  id: string;
  name: string;
}

interface InsightSummary {
  id: string;
  name: string;
  description: string | null;
  kind: string | null;
  updatedAt: string | null;
  webUrl: string | null;
}

type InsightResult =
  | { type: "series"; series: ChartSeries[] }
  | {
      type: "funnel";
      groups: {
        breakdown: string | null;
        steps: { name: string; count: number }[];
      }[];
    }
  | { type: "table"; columns: string[]; rows: unknown[][] }
  | { type: "unsupported" };

interface Insight extends InsightSummary {
  calculatedAt: string | null;
  result: InsightResult;
}

interface DashboardSummary {
  id: string;
  name: string;
  description: string | null;
  pinned: boolean;
  webUrl: string | null;
}

interface Dashboard extends DashboardSummary {
  tiles: (
    | { type: "insight"; insight: InsightSummary }
    | { type: "text"; text: string }
    | { type: "unsupported" }
  )[];
}

enum PosthogView {
  Insights = "insights",
  Dashboards = "dashboards",
}

const views = [
  [PosthogView.Insights, "posthog.insights"],
  [PosthogView.Dashboards, "posthog.dashboards"],
] as const;

/** The names of the remembered choices. */
const ORGANIZATION = "organization";
const PROJECT = "project";

const idOf = ({ id }: Named) => id;
const nameOf = ({ name }: Named) => name;

/**
 * Selects a project. A key that cannot list the projects opens the one that the
 * user entered last.
 */
export function useProject(connection: Connection, routedId?: string) {
  const organizations = useServicePages(
    connection.id,
    "posthog_organizations_list",
    {},
    numberedPages<Named>(),
  );
  const { selected: organization, select: selectOrganization } = useChoice(
    connection.id,
    ORGANIZATION,
    organizations,
    idOf,
  );
  const projects = useServicePages(
    connection.id,
    "posthog_projects_list",
    { organizationId: organization?.id },
    numberedPages<Named>(),
    organization !== undefined,
  );
  const {
    selected: project,
    searching,
    storedId,
    select: selectProject,
  } = useChoice(connection.id, PROJECT, projects, idOf, routedId);
  const cannotList =
    organizations.failure !== null && organizations.data === undefined;
  const projectId =
    routedId ??
    project?.id ??
    (cannotList ? (storedId ?? undefined) : undefined);
  return {
    organizations,
    organization,
    selectOrganization,
    projects,
    project,
    selectProject,
    /** A key that is limited to one project cannot list the organizations. */
    cannotList,
    projectId,
    /** The project is in no list, because the user entered its ID. */
    entered:
      projectId !== undefined &&
      project === undefined &&
      !organizations.loading &&
      !searching,
  };
}

export function ProjectPicker({
  connection,
  state,
  onChange,
  children,
}: {
  connection: Connection;
  state: ReturnType<typeof useProject>;
  /** Gets the ID of the project, or `undefined` for another organization. */
  onChange?: (projectId: string | undefined) => void;
  /** The content after the lists loaded. */
  children?: React.ReactNode;
}) {
  const { t } = useI18n();
  return (
    <ServiceList
      view={state.organizations}
      connection={connection}
      empty={t("posthog.noOrganization")}
    >
      {() => (
        <>
          <Picker
            label={t("issues.organization")}
            view={state.organizations}
            selected={state.organization}
            idOf={idOf}
            nameOf={nameOf}
            onSelect={(id) => {
              state.selectOrganization(id);
              onChange?.(undefined);
            }}
          />
          <ServiceContent view={state.projects} connection={connection}>
            {(projects) =>
              projects.length === 0 ? (
                <Empty>{t("posthog.noProject")}</Empty>
              ) : (
                <>
                  <Picker
                    label={t("issues.project")}
                    view={state.projects}
                    selected={state.project}
                    idOf={idOf}
                    nameOf={nameOf}
                    onSelect={(id) => {
                      state.selectProject(id);
                      onChange?.(id);
                    }}
                  />
                  {children}
                </>
              )
            }
          </ServiceContent>
        </>
      )}
    </ServiceList>
  );
}

/** Routes: `<view>/<project ID>` and `<view>/<project ID>/<item ID>`. */
export function PosthogScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const view =
    route[0] === PosthogView.Dashboards
      ? PosthogView.Dashboards
      : PosthogView.Insights;
  const state = useProject(connection, route[1]);
  const { projectId } = state;
  const itemId = route[2];
  const content = (
    <>
      <Segments
        label={t("common.view")}
        value={view}
        options={views}
        onSelect={(value) =>
          navigate(
            anyDashHref(
              "c",
              connection.id,
              value,
              // A project that the user entered is only in the route.
              ...(route[1] === undefined ? [] : [route[1]]),
            ),
          )
        }
      />
      {projectId === undefined ? null : view === PosthogView.Insights ? (
        <Insights
          connection={connection}
          projectId={projectId}
          selected={itemId}
        />
      ) : (
        <Dashboards
          connection={connection}
          projectId={projectId}
          selected={itemId}
        />
      )}
    </>
  );
  return (
    <ListDetail
      detailLabel={
        view === PosthogView.Insights
          ? t("posthog.insight")
          : t("posthog.dashboard")
      }
      list={
        state.entered ? (
          <>
            <p className="muted">
              {t("posthog.enteredProject", { id: projectId ?? "" })}{" "}
              <Link
                className="text-link"
                to={anyDashHref("c", connection.id, view)}
                onClick={() => state.selectProject(null)}
              >
                {t("posthog.otherProject")}
              </Link>
            </p>
            {content}
          </>
        ) : (
          <>
            <ProjectPicker
              connection={connection}
              state={state}
              onChange={(id) =>
                navigate(
                  anyDashHref("c", connection.id, view, ...(id ? [id] : [])),
                )
              }
            >
              {content}
            </ProjectPicker>
            {state.cannotList ? (
              <ProjectForm
                onOpen={(id) => {
                  state.selectProject(id);
                  navigate(anyDashHref("c", connection.id, view, id));
                }}
              />
            ) : null}
          </>
        )
      }
      detail={
        projectId === undefined || itemId === undefined ? null : view ===
          PosthogView.Insights ? (
          <InsightDetail
            connection={connection}
            projectId={projectId}
            insightId={itemId}
          />
        ) : (
          <DashboardDetail
            connection={connection}
            projectId={projectId}
            dashboardId={itemId}
          />
        )
      }
    />
  );
}

export function ProjectForm({ onOpen }: { onOpen: (id: string) => void }) {
  const { t } = useI18n();
  const [id, setId] = useState("");
  return (
    <form
      className="form"
      onSubmit={(event: FormEvent) => {
        event.preventDefault();
        if (id.trim()) onOpen(id.trim());
      }}
    >
      <TextField
        label={t("posthog.projectId")}
        description={t("posthog.projectIdHint")}
        inputMode="numeric"
        value={id}
        onValueChange={setId}
      />
      <Button type="submit" variant={ButtonVariant.Secondary}>
        {t("posthog.openProject")}
      </Button>
    </form>
  );
}

function Insights({
  connection,
  projectId,
  selected,
}: {
  connection: Connection;
  projectId: string;
  selected: string | undefined;
}) {
  const { t } = useI18n();
  const view = useServicePages(
    connection.id,
    "posthog_insights_list",
    { projectId },
    numberedPages<InsightSummary>(),
  );
  return (
    <ServiceList
      view={view}
      connection={connection}
      empty={t("posthog.noInsights")}
    >
      {(insights) => (
        <List label={t("posthog.insights")}>
          {insights.map((insight) => (
            <InsightRow
              key={insight.id}
              connection={connection}
              projectId={projectId}
              insight={insight}
              selected={insight.id === selected}
            />
          ))}
        </List>
      )}
    </ServiceList>
  );
}

function InsightRow({
  connection,
  projectId,
  insight,
  selected = false,
}: {
  connection: Connection;
  projectId: string;
  insight: InsightSummary;
  selected?: boolean;
}) {
  const { lang, t } = useI18n();
  const updated = dateMs(insight.updatedAt);
  return (
    <Row
      title={insight.name || t("posthog.untitled")}
      detail={insight.description}
      end={updated === null ? null : formatAgo(updated, lang)}
      selected={selected}
      to={anyDashHref(
        "c",
        connection.id,
        PosthogView.Insights,
        projectId,
        insight.id,
      )}
    />
  );
}

function InsightDetail({
  connection,
  projectId,
  insightId,
}: {
  connection: Connection;
  projectId: string;
  insightId: string;
}) {
  const { lang, t } = useI18n();
  const view = useServiceData<Insight>(connection.id, "posthog_insight_read", {
    projectId,
    insightId,
  });
  return (
    <ServiceContent view={view} connection={connection}>
      {(insight) => {
        const calculated = dateMs(insight.calculatedAt);
        const title = insight.name || t("posthog.untitled");
        return (
          <article className="card">
            <h2>{title}</h2>
            {insight.description ? <p>{insight.description}</p> : null}
            <Result title={title} result={insight.result} />
            {calculated === null ? null : (
              <p className="muted">
                {t("posthog.calculated", { time: formatAgo(calculated, lang) })}
              </p>
            )}
            <div className="buttons">
              <OpenLink url={insight.webUrl}>
                {t("common.openInBrowser")}
              </OpenLink>
            </div>
          </article>
        );
      }}
    </ServiceContent>
  );
}

function Result({ title, result }: { title: string; result: InsightResult }) {
  const { lang, t } = useI18n();
  switch (result.type) {
    case "series":
      return result.series.length === 0 ? (
        <Empty>{t("posthog.noData")}</Empty>
      ) : (
        <LineChart title={title} series={result.series} />
      );
    case "funnel":
      return result.groups.map((group, index) => {
        const first = group.steps[0]?.count ?? 0;
        return (
          <div key={index} className="stack">
            {group.breakdown ? <h3>{group.breakdown}</h3> : null}
            <ol className="funnel">
              {group.steps.map((step, at) => {
                const share = first > 0 ? step.count / first : 0;
                return (
                  <li key={at}>
                    <span className="funnel-text">
                      <span>{step.name}</span>
                      <span>
                        <strong>{formatNumber(step.count, lang)}</strong>{" "}
                        {formatPercent(share, lang)}
                      </span>
                    </span>
                    <span className="funnel-track" aria-hidden="true">
                      <span
                        className="funnel-bar"
                        style={{ width: `${Math.min(1, share) * 100}%` }}
                      />
                    </span>
                  </li>
                );
              })}
            </ol>
          </div>
        );
      });
    case "table":
      return result.rows.length === 0 ? (
        <Empty>{t("posthog.noData")}</Empty>
      ) : (
        <DataTable
          label={title}
          columns={result.columns}
          rows={result.rows.map((row) =>
            row.map((cell) => formatCell(cell, lang)),
          )}
        />
      );
    default:
      return <p>{t("posthog.unsupported")}</p>;
  }
}

function formatCell(cell: unknown, lang: string): string {
  if (cell === null || cell === undefined) return "–";
  if (typeof cell === "number") return formatNumber(cell, lang, 4);
  return typeof cell === "string" ? cell : JSON.stringify(cell);
}

function Dashboards({
  connection,
  projectId,
  selected,
}: {
  connection: Connection;
  projectId: string;
  selected: string | undefined;
}) {
  const { t } = useI18n();
  const view = useServicePages(
    connection.id,
    "posthog_dashboards_list",
    { projectId },
    numberedPages<DashboardSummary>(),
  );
  return (
    <ServiceList
      view={view}
      connection={connection}
      empty={t("posthog.noDashboards")}
    >
      {(dashboards) => (
        <List label={t("posthog.dashboards")}>
          {dashboards.map(({ id, name, description, pinned }) => (
            <Row
              key={id}
              title={name || t("posthog.untitled")}
              detail={description}
              end={pinned ? t("posthog.pinned") : null}
              selected={id === selected}
              to={anyDashHref(
                "c",
                connection.id,
                PosthogView.Dashboards,
                projectId,
                id,
              )}
            />
          ))}
        </List>
      )}
    </ServiceList>
  );
}

function DashboardDetail({
  connection,
  projectId,
  dashboardId,
}: {
  connection: Connection;
  projectId: string;
  dashboardId: string;
}) {
  const { t } = useI18n();
  const view = useServiceData<Dashboard>(
    connection.id,
    "posthog_dashboard_read",
    { projectId, dashboardId },
  );
  return (
    <ServiceContent view={view} connection={connection}>
      {(dashboard) => {
        const insights = dashboard.tiles.flatMap((tile) =>
          tile.type === "insight" ? [tile.insight] : [],
        );
        const texts = dashboard.tiles.flatMap((tile) =>
          tile.type === "text" ? [tile.text] : [],
        );
        const hidden = dashboard.tiles.length - insights.length - texts.length;
        return (
          <article className="card">
            <h2>{dashboard.name || t("posthog.untitled")}</h2>
            {dashboard.description ? <p>{dashboard.description}</p> : null}
            {texts.map((text, index) => (
              <p key={index}>{text}</p>
            ))}
            <h3>{t("posthog.insights")}</h3>
            {insights.length === 0 ? (
              <p className="muted">{t("posthog.noInsights")}</p>
            ) : (
              <List label={t("posthog.insights")}>
                {insights.map((insight) => (
                  <InsightRow
                    key={insight.id}
                    connection={connection}
                    projectId={projectId}
                    insight={insight}
                  />
                ))}
              </List>
            )}
            {hidden > 0 ? (
              <p className="muted">{t("posthog.hiddenTiles")}</p>
            ) : null}
            <div className="buttons">
              <OpenLink url={dashboard.webUrl}>
                {t("common.openInBrowser")}
              </OpenLink>
            </div>
          </article>
        );
      }}
    </ServiceContent>
  );
}

/**
 * PostHog reports no problems, so the summary only checks the access. A key for
 * one project has no access to the organizations, but to its project.
 */
export const readPosthogSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  let result = await call<ServiceData<unknown>>("posthog_organizations_list", {
    connectionId,
  });
  if (result.failure?.code === ErrorCode.PermissionDenied) {
    const projectId = readChoice(connectionId, PROJECT);
    // PostHog rejects an invalid key in another way. Without a project, the
    // screen asks for one.
    result =
      projectId === null
        ? { data: null, fetchedAtMs: null, failure: null }
        : await call<ServiceData<unknown>>("posthog_insights_list", {
            connectionId,
            projectId,
          });
  }
  return {
    status: null,
    tone: Tone.Neutral,
    attention: [],
    ...oldest([result]),
  };
};
