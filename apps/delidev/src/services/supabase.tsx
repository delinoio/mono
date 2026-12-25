// SPDX-License-Identifier: Apache-2.0
import { dateMs, formatAgo } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { readService, useServiceData } from "../queries.ts";
import { anyDashHref } from "../tools.ts";
import type { Connection } from "../types.ts";
import { OpenLink } from "../ui/actions.tsx";
import { Empty, ServiceContent } from "../ui/data.tsx";
import { Facts, List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import type { ServiceScreenProps } from "./screens.ts";
import type { SummaryReader } from "./summary.ts";

export interface SupabaseProject {
  id: string;
  name: string;
  organization: string | null;
  region: string | null;
  status: string;
  createdAt: string | null;
  webUrl: string | null;
}

interface Component {
  name: string;
  status: string;
  error: string | null;
}

const projectStatus: Record<string, readonly [MessageKey, Tone]> = {
  healthy: ["supabase.healthy", Tone.Good],
  unhealthy: ["supabase.unhealthy", Tone.Bad],
  inactive: ["supabase.paused", Tone.Neutral],
  changing: ["supabase.changing", Tone.Neutral],
  starting: ["supabase.starting", Tone.Neutral],
  failed: ["supabase.failed", Tone.Bad],
  removed: ["supabase.removed", Tone.Neutral],
};

const unknown = ["common.unknown", Tone.Neutral] as const;
const statusOf = (status: string) => projectStatus[status] ?? unknown;

/** Routes: the project list, and `project/<project ref>`. */
export function SupabaseScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const view = useServiceData<SupabaseProject[]>(
    connection.id,
    "supabase_projects_list",
  );
  const project = view.data?.find(({ id }) => id === route[1]);
  return (
    <ListDetail
      detailLabel={t("supabase.project")}
      list={
        <ServiceContent view={view} connection={connection}>
          {(projects) =>
            projects.length === 0 ? (
              <Empty>{t("supabase.noProjects")}</Empty>
            ) : (
              <List label={t("supabase.projects")}>
                {projects.map(({ id, name, region, status }) => (
                  <Row
                    key={id}
                    title={name}
                    detail={region}
                    end={t(statusOf(status)[0])}
                    tone={statusOf(status)[1]}
                    selected={id === route[1]}
                    to={anyDashHref("c", connection.id, "project", id)}
                  />
                ))}
              </List>
            )
          }
        </ServiceContent>
      }
      detail={
        route[1] === undefined ? null : (
          <ServiceContent view={view} connection={connection} repeated>
            {() =>
              project ? (
                <ProjectDetail connection={connection} project={project} />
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
  project: SupabaseProject;
}) {
  const { lang, t } = useI18n();
  // A paused project has no services that answer.
  const paused = project.status === "inactive" || project.status === "removed";
  const health = useServiceData<Component[]>(
    connection.id,
    "supabase_project_health_read",
    { projectId: project.id },
    !paused,
  );
  const created = dateMs(project.createdAt);
  return (
    <article className="card">
      <h2>{project.name}</h2>
      <Facts
        items={[
          [t("common.status"), t(statusOf(project.status)[0])],
          [t("supabase.organization"), project.organization],
          [t("supabase.region"), project.region],
          [
            t("supabase.created"),
            created === null ? null : formatAgo(created, lang),
          ],
        ]}
      />
      {paused ? null : (
        <>
          <h3>{t("supabase.services")}</h3>
          <ServiceContent view={health} connection={connection}>
            {(components) => (
              <List label={t("supabase.services")}>
                {components.map(({ name, status, error }) => (
                  <Row
                    key={name}
                    title={name}
                    detail={error}
                    end={t(statusOf(status)[0])}
                    tone={statusOf(status)[1]}
                  />
                ))}
              </List>
            )}
          </ServiceContent>
        </>
      )}
      <div className="buttons">
        <OpenLink url={project.webUrl}>{t("common.openInBrowser")}</OpenLink>
      </div>
    </article>
  );
}

export const readSupabaseSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  const { data, failure, fetchedAtMs } = await readService<SupabaseProject[]>(
    "supabase_projects_list",
    { connectionId },
  );
  const broken = data.filter(({ status }) => statusOf(status)[1] === Tone.Bad);
  return {
    status: {
      kind: "count",
      text: broken.length > 0 ? "status.problems" : "status.projects",
      count: broken.length || data.length,
      more: false,
    },
    tone: broken.length > 0 ? Tone.Bad : Tone.Neutral,
    attention: broken.map((project) => ({
      id: project.id,
      title: project.name,
      status: { kind: "text", text: statusOf(project.status)[0] },
      // Supabase does not say when the status changed.
      atMs: null,
      route: ["project", project.id],
    })),
    failure,
    fetchedAtMs,
  };
};
