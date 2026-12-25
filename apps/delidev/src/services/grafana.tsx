// SPDX-License-Identifier: Apache-2.0
import { Button } from "delino-ui/button";
import {
  Dialog,
  DialogActions,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "delino-ui/dialog";
import { Select, SelectOption } from "delino-ui/select";
import { TextField } from "delino-ui/text-field";
import { toast } from "delino-ui/toast";
import { type FormEvent, useState } from "react";
import { errorText } from "../errors.ts";
import { dateMs, formatAgo } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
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
import type { Connection } from "../types.ts";
import { isUncertain, OpenLink, Segments } from "../ui/actions.tsx";
import { Empty, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Facts, List, ListDetail, Row, Tone } from "../ui/screen.tsx";
import type { ServiceScreenProps } from "./screens.ts";
import type { SummaryReader } from "./summary.ts";
import { serviceName } from "./catalog.ts";

export interface Alert {
  fingerprint: string;
  name: string;
  labels: Record<string, string>;
  annotations: Record<string, string>;
  startedAt: string | null;
  updatedAt: string | null;
  webUrl: string | null;
}

interface DashboardEntry {
  uid: string;
  title: string;
  folder: string | null;
  tags: string[];
  webUrl: string | null;
}

interface DashboardPage {
  dashboards: DashboardEntry[];
  nextPage: number | null;
}

interface Dashboard extends DashboardEntry {
  description: string | null;
  updatedAt: string | null;
  panels: {
    id: number | null;
    title: string;
    description: string | null;
    kind: string | null;
  }[];
}

enum GrafanaView {
  Alerts = "alerts",
  Dashboards = "dashboards",
}

const views = [
  [GrafanaView.Alerts, "grafana.alerts"],
  [GrafanaView.Dashboards, "grafana.dashboards"],
] as const;

const dashboardPaging: Paging<DashboardPage, DashboardEntry> = {
  argument: "page",
  items: (page) => page.dashboards,
  next: (page) => page.nextPage,
};

/** Routes: `<view>` and `<view>/<fingerprint or dashboard UID>`. */
export function GrafanaScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const view =
    route[0] === GrafanaView.Dashboards
      ? GrafanaView.Dashboards
      : GrafanaView.Alerts;
  const itemId = route[1];
  const alerts = useServiceData<Alert[]>(
    connection.id,
    "grafana_alerts_list",
    {},
    view === GrafanaView.Alerts,
  );
  const segments = (
    <Segments
      label={t("common.view")}
      value={view}
      options={views}
      onSelect={(value) => navigate(anyDashHref("c", connection.id, value))}
    />
  );
  if (view === GrafanaView.Dashboards) {
    return (
      <ListDetail
        detailLabel={t("grafana.dashboard")}
        list={
          <>
            {segments}
            <Dashboards connection={connection} selected={itemId} />
          </>
        }
        detail={
          itemId === undefined ? null : (
            <DashboardDetail connection={connection} uid={itemId} />
          )
        }
      />
    );
  }
  const alert = alerts.data?.find(({ fingerprint }) => fingerprint === itemId);
  return (
    <ListDetail
      detailLabel={t("grafana.alert")}
      list={
        <>
          {segments}
          <ServiceContent view={alerts} connection={connection}>
            {(items) =>
              items.length === 0 ? (
                <Empty>{t("grafana.noAlerts")}</Empty>
              ) : (
                <Alerts
                  connection={connection}
                  alerts={items}
                  selected={itemId}
                />
              )
            }
          </ServiceContent>
        </>
      }
      detail={
        itemId === undefined ? null : (
          <ServiceContent view={alerts} connection={connection} repeated>
            {() =>
              alert ? (
                <AlertDetail connection={connection} alert={alert} />
              ) : (
                <Empty>{t("grafana.alertEnded")}</Empty>
              )
            }
          </ServiceContent>
        )
      }
    />
  );
}

function Alerts({
  connection,
  alerts,
  selected,
}: {
  connection: Connection;
  alerts: Alert[];
  selected: string | undefined;
}) {
  const { lang, t } = useI18n();
  return (
    <List label={t("grafana.alerts")}>
      {alerts.map((alert) => {
        const started = dateMs(alert.startedAt);
        return (
          <Row
            key={alert.fingerprint}
            title={alert.name}
            detail={alert.annotations.summary}
            end={started === null ? null : formatAgo(started, lang)}
            selected={alert.fingerprint === selected}
            to={anyDashHref(
              "c",
              connection.id,
              GrafanaView.Alerts,
              alert.fingerprint,
            )}
          />
        );
      })}
    </List>
  );
}

function AlertDetail({
  connection,
  alert,
}: {
  connection: Connection;
  alert: Alert;
}) {
  const { lang, t } = useI18n();
  const started = dateMs(alert.startedAt);
  const { summary, ...annotations } = alert.annotations;
  return (
    <article className="card">
      <h2>{alert.name}</h2>
      {summary ? <p>{summary}</p> : null}
      <Facts
        items={[
          [
            t("grafana.firingSince"),
            started === null ? null : formatAgo(started, lang),
          ],
          ...Object.entries(annotations)
            // Grafana adds values for its own screens.
            .filter(([name]) => !name.startsWith("__"))
            .map(([name, value]) => [name, value] as const),
        ]}
      />
      <h3>{t("grafana.labels")}</h3>
      <Labels labels={alert.labels} />
      <div className="buttons">
        <SilenceButton connection={connection} alert={alert} />
        <OpenLink url={alert.webUrl}>{t("common.openInBrowser")}</OpenLink>
      </div>
    </article>
  );
}

function Labels({ labels }: { labels: Record<string, string> }) {
  return (
    <ul className="labels">
      {Object.entries(labels).map(([name, value]) => (
        <li key={name}>
          <code>{`${name}=${value}`}</code>
        </li>
      ))}
    </ul>
  );
}

const HOUR_MS = 3_600_000;

const durations: readonly (readonly [string, MessageKey])[] = [
  [String(HOUR_MS), "duration.hour1"],
  [String(4 * HOUR_MS), "duration.hours4"],
  [String(24 * HOUR_MS), "duration.day1"],
  [String(7 * 24 * HOUR_MS), "duration.week1"],
];

/** Silences exactly this alert. The dialog shows all labels that select it. */
function SilenceButton({
  connection,
  alert,
}: {
  connection: Connection;
  alert: Alert;
}) {
  const { t } = useI18n();
  const changed = useServiceChanged(connection.id);
  const [open, setOpen] = useState(false);
  const [duration, setDuration] = useState(durations[0]?.[0] ?? "");
  const [comment, setComment] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const service = serviceName(connection.serviceId);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    // Every request would create another silence.
    if (pending) return;
    setError(null);
    setPending(true);
    try {
      await call("grafana_silence_create", {
        connectionId: connection.id,
        matchers: Object.entries(alert.labels).map(([name, value]) => ({
          name,
          value,
        })),
        durationMs: Number(duration),
        comment: comment.trim() || t("grafana.defaultComment"),
      });
      setOpen(false);
      toast.success(t("grafana.silenced", { name: alert.name }));
      navigate(anyDashHref("c", connection.id, GrafanaView.Alerts));
      await changed();
    } catch (failure) {
      setError(failure);
    } finally {
      setPending(false);
    }
  };
  const close = () => {
    setOpen(false);
    // Grafana can have the silence although its answer did not arrive.
    if (isUncertain(error)) void changed();
  };

  return (
    <>
      <Button
        onClick={() => {
          setError(null);
          setOpen(true);
        }}
      >
        {t("grafana.silence")}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(next) => {
          if (!next && !pending) close();
        }}
      >
        <DialogContent>
          <DialogTitle>
            {t("grafana.silenceTitle", { name: alert.name })}
          </DialogTitle>
          <DialogDescription>{t("grafana.silenceText")}</DialogDescription>
          <form
            className="form dialog-form"
            onSubmit={(event) => void submit(event)}
          >
            <Labels labels={alert.labels} />
            <Select
              label={t("grafana.duration")}
              value={duration}
              onValueChange={(value) => {
                if (value !== null) setDuration(value);
              }}
            >
              {durations.map(([value, text]) => (
                <SelectOption key={value} value={value} label={t(text)}>
                  {t(text)}
                </SelectOption>
              ))}
            </Select>
            <TextField
              label={t("grafana.comment")}
              placeholder={t("grafana.defaultComment")}
              maxLength={1000}
              value={comment}
              onValueChange={setComment}
            />
            {error ? (
              <p className="form-error" role="alert">
                {errorText(error, t, service)}{" "}
                {isUncertain(error) ? t("confirm.uncertain") : null}
              </p>
            ) : null}
            <DialogActions>
              <DialogClose disabled={pending}>{t("common.cancel")}</DialogClose>
              <Button type="submit" disabled={pending}>
                {pending ? t("common.loading") : t("grafana.silence")}
              </Button>
            </DialogActions>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

function Dashboards({
  connection,
  selected,
}: {
  connection: Connection;
  selected: string | undefined;
}) {
  const { t } = useI18n();
  const view = useServicePages(
    connection.id,
    "grafana_dashboards_list",
    {},
    dashboardPaging,
  );
  return (
    <ServiceList
      view={view}
      connection={connection}
      empty={t("grafana.noDashboards")}
    >
      {(items) => (
        <List label={t("grafana.dashboards")}>
          {items.map((dashboard) => (
            <Row
              key={dashboard.uid}
              title={dashboard.title}
              detail={[dashboard.folder, ...dashboard.tags]
                .filter(Boolean)
                .join(", ")}
              selected={dashboard.uid === selected}
              to={anyDashHref(
                "c",
                connection.id,
                GrafanaView.Dashboards,
                dashboard.uid,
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
  uid,
}: {
  connection: Connection;
  uid: string;
}) {
  const { lang, t } = useI18n();
  const view = useServiceData<Dashboard>(
    connection.id,
    "grafana_dashboard_read",
    { uid },
  );
  return (
    <ServiceContent view={view} connection={connection}>
      {(dashboard) => {
        const updated = dateMs(dashboard.updatedAt);
        return (
          <article className="card">
            <h2>{dashboard.title}</h2>
            {dashboard.description ? <p>{dashboard.description}</p> : null}
            <Facts
              items={[
                [t("grafana.folder"), dashboard.folder],
                [t("grafana.tags"), dashboard.tags.join(", ") || null],
                [
                  t("common.updated"),
                  updated === null ? null : formatAgo(updated, lang),
                ],
              ]}
            />
            <h3>{t("grafana.panels")}</h3>
            <ul className="plain-list">
              {dashboard.panels.map((panel, index) => (
                <li key={panel.id ?? index}>
                  {panel.title || t("grafana.untitledPanel")}
                  {panel.description ? (
                    <span className="muted"> {panel.description}</span>
                  ) : null}
                </li>
              ))}
            </ul>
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

export const readGrafanaSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  const { data, failure, fetchedAtMs } = await readService<Alert[]>(
    "grafana_alerts_list",
    { connectionId },
  );
  return {
    status: {
      kind: "count",
      text: "status.firing",
      count: data.length,
      more: false,
    },
    tone: data.length > 0 ? Tone.Bad : Tone.Good,
    attention: data.map((alert) => ({
      id: alert.fingerprint,
      title: alert.name,
      status: { kind: "text", text: "grafana.firing" },
      atMs: dateMs(alert.startedAt),
      route: [GrafanaView.Alerts, alert.fingerprint],
    })),
    failure,
    fetchedAtMs,
  };
};
