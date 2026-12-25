// SPDX-License-Identifier: Apache-2.0
import { type MessageKey, useI18n } from "../i18n.ts";
import {
  type Paging,
  readService,
  usePageSearch,
  useServicePages,
} from "../queries.ts";
import { anyDashHref } from "../tools.ts";
import type { Connection } from "../types.ts";
import { OpenLink } from "../ui/actions.tsx";
import { Empty, Loading, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Facts, List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import type { ServiceScreenProps } from "./screens.ts";
import type { SummaryReader } from "./summary.ts";

interface TokenPage<T> {
  items: T[];
  nextPageToken: string | null;
}

interface FirebaseProject {
  id: string;
  name: string | null;
  webUrl: string | null;
}

interface FirebaseApp {
  id: string;
  name: string | null;
  platform: string;
  namespace: string | null;
}

function tokenPages<T>(): Paging<TokenPage<T>, T> {
  return {
    argument: "pageToken",
    items: (page) => page.items,
    next: (page) => page.nextPageToken,
  };
}

const platforms: Partial<Record<string, MessageKey>> = {
  ios: "firebase.ios",
  android: "firebase.android",
  web: "firebase.web",
};

/** Routes: the project list, and `project/<project ID>`. */
export function FirebaseScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const view = useServicePages(
    connection.id,
    "firebase_projects_list",
    {},
    tokenPages<FirebaseProject>(),
  );
  const project = view.data?.find(({ id }) => id === route[1]);
  const searching = usePageSearch(view, route[1] !== undefined && !project);
  return (
    <ListDetail
      detailLabel={t("firebase.project")}
      list={
        <ServiceList
          view={view}
          connection={connection}
          empty={t("firebase.noProjects")}
        >
          {(projects) => (
            <List label={t("firebase.projects")}>
              {projects.map(({ id, name }) => (
                <Row
                  key={id}
                  title={name || id}
                  detail={name ? id : null}
                  selected={id === route[1]}
                  to={anyDashHref("c", connection.id, "project", id)}
                />
              ))}
            </List>
          )}
        </ServiceList>
      }
      detail={
        route[1] === undefined ? null : (
          <ServiceContent view={view} connection={connection} repeated>
            {() =>
              project ? (
                <ProjectDetail
                  key={project.id}
                  connection={connection}
                  project={project}
                />
              ) : searching ? (
                <Loading />
              ) : (
                <Empty>{t("common.notFoundText")}</Empty>
              )
            }
          </ServiceContent>
        )
      }
    />
  );
}

function ProjectDetail({
  connection,
  project,
}: {
  connection: Connection;
  project: FirebaseProject;
}) {
  const { t } = useI18n();
  const apps = useServicePages(
    connection.id,
    "firebase_apps_list",
    { projectId: project.id },
    tokenPages<FirebaseApp>(),
  );
  return (
    <article className="card">
      <h2>{project.name || project.id}</h2>
      <Facts items={[[t("common.id"), project.id]]} />
      <h3>{t("firebase.apps")}</h3>
      <ServiceList
        view={apps}
        connection={connection}
        empty={t("firebase.noApps")}
      >
        {(items) => (
          <List label={t("firebase.apps")}>
            {items.map((app) => (
              <Row
                key={app.id}
                title={app.name || app.namespace || app.id}
                detail={app.name ? app.namespace : null}
                end={t(platforms[app.platform] ?? "common.unknown")}
              />
            ))}
          </List>
        )}
      </ServiceList>
      <div className="buttons">
        <OpenLink url={project.webUrl}>{t("common.openInBrowser")}</OpenLink>
      </div>
    </article>
  );
}

export const readFirebaseSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  const { data, failure, fetchedAtMs } = await readService<
    TokenPage<FirebaseProject>
  >("firebase_projects_list", { connectionId });
  return {
    status: {
      kind: "count",
      text: "status.projects",
      count: data.items.length,
      more: data.nextPageToken !== null,
    },
    tone: Tone.Neutral,
    attention: [],
    failure,
    fetchedAtMs,
  };
};
