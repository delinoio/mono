// SPDX-License-Identifier: Apache-2.0
import { Button, ButtonVariant } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { Switch } from "delino-ui/switch";
import { TextField } from "delino-ui/text-field";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import { type FormEvent, useState } from "react";
import { dateMs, formatAgo, formatPercent } from "../format.ts";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import {
  numberedPages,
  readService,
  usePageSearch,
  useServiceChanged,
  useServicePages,
} from "../queries.ts";
import { navigate } from "../router.tsx";
import { anyDashHref } from "../tools.ts";
import type { Connection, Page, ServiceData } from "../types.ts";
import {
  ConfirmDialog,
  type Confirmation,
  OpenLink,
  Segments,
} from "../ui/actions.tsx";
import {
  ChangeButton,
  needsWriteAccess,
  WriteAccess,
} from "../ui/change-button.tsx";
import { useChoice } from "../ui/choice.ts";
import { Empty, Loading, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Picker } from "../ui/picker.tsx";
import { Facts, List, ListDetail, Row, Section, Tone } from "../ui/screen.tsx";
import { serviceName } from "./catalog.ts";
import type { ServiceScreenProps } from "./screens.ts";
import { type AttentionItem, oldest, type SummaryReader } from "./summary.ts";

export interface Account {
  id: string;
  name: string;
}

interface Zone {
  id: string;
  name: string;
  status: string;
  paused: boolean;
  account: Account;
}

interface PagesDeployment {
  id: string;
  shortId: string;
  environment: string;
  status: string;
  stage: string;
  branch: string | null;
  commitHash: string | null;
  commitMessage: string | null;
  createdAt: string | null;
  webUrl: string | null;
}

interface PagesProject {
  name: string;
  productionBranch: string | null;
  latestDeployment: PagesDeployment | null;
}

interface Worker {
  id: string;
  name: string;
  updatedAt: string | null;
  deployedAt: string | null;
}

interface WorkerDeployment {
  id: string;
  source: string | null;
  message: string | null;
  author: string | null;
  createdAt: string | null;
  versions: { id: string; percentage: number }[];
}

export interface DnsRecord {
  id: string;
  name: string;
  type: string;
  content: string;
  ttl: number;
  proxied: boolean;
  proxiable: boolean;
  priority: number | null;
  comment: string | null;
  editable: boolean;
}

enum CloudflareView {
  Deployments = "deployments",
  Dns = "dns",
  Cache = "cache",
}

const views = [
  [CloudflareView.Deployments, "cloudflare.deployments"],
  [CloudflareView.Dns, "cloudflare.dns"],
  [CloudflareView.Cache, "cloudflare.cache"],
] as const;

enum DeploymentKind {
  Pages = "pages",
  Worker = "worker",
}

/** The route segment of the form for a new record. */
const NEW_RECORD = "new";

const deploymentStatus: Record<string, readonly [MessageKey, Tone]> = {
  queued: ["cloudflare.queued", Tone.Neutral],
  running: ["cloudflare.running", Tone.Neutral],
  succeeded: ["cloudflare.succeeded", Tone.Good],
  failed: ["cloudflare.failed", Tone.Bad],
  canceled: ["cloudflare.canceled", Tone.Neutral],
  skipped: ["cloudflare.skipped", Tone.Neutral],
};

const statusOf = (status: string) =>
  deploymentStatus[status] ?? (["common.unknown", Tone.Neutral] as const);

const idOf = ({ id }: Account) => id;
const nameOf = ({ name }: Account) => name;

export function useAccounts(connection: Connection, enabled = true) {
  return useServicePages(
    connection.id,
    "cloudflare_accounts_list",
    {},
    numberedPages<Account>(),
    enabled,
  );
}

/** The list of an open deployment or record keeps its account or zone. */
export function cloudflareList(route: string[]): string[] | null {
  const itemAt = route[0] === CloudflareView.Deployments ? 3 : 2;
  return route.length > itemAt ? route.slice(0, 2) : null;
}

/**
 * Routes: `deployments/<account ID>/<kind>/<name>`, `dns/<zone ID>/<record ID>`
 * and `cache/<zone ID>`. A link without the later segments shows the list.
 */
export function CloudflareScreen({ connection, route }: ServiceScreenProps) {
  const { t } = useI18n();
  const view =
    views.find(([value]) => value === route[0])?.[0] ??
    CloudflareView.Deployments;
  const segments = (
    <Segments
      label={t("common.view")}
      value={view}
      options={views}
      onSelect={(value) => navigate(anyDashHref("c", connection.id, value))}
    />
  );
  return view === CloudflareView.Deployments ? (
    <Deployments
      connection={connection}
      route={route.slice(1)}
      segments={segments}
    />
  ) : (
    <ZoneView
      connection={connection}
      route={route.slice(1)}
      view={view}
      segments={segments}
    />
  );
}

function Deployments({
  connection,
  route: [accountInRoute, kind, name],
  segments,
}: {
  connection: Connection;
  route: string[];
  segments: React.ReactNode;
}) {
  const { t } = useI18n();
  const accounts = useAccounts(connection);
  const {
    selected: account,
    searching,
    select,
  } = useChoice(connection.id, "account", accounts, idOf, accountInRoute);
  return (
    <ListDetail
      detailLabel={t("cloudflare.deployments")}
      list={
        <>
          {segments}
          <ServiceList
            view={accounts}
            connection={connection}
            empty={t("cloudflare.noAccounts")}
          >
            {() => (
              <Picker
                label={t("cloudflare.account")}
                view={accounts}
                selected={account}
                idOf={idOf}
                nameOf={nameOf}
                onSelect={(id) => {
                  select(id);
                  navigate(
                    anyDashHref(
                      "c",
                      connection.id,
                      CloudflareView.Deployments,
                      id,
                    ),
                  );
                }}
              />
            )}
          </ServiceList>
          {account ? (
            <>
              <PagesProjects
                connection={connection}
                accountId={account.id}
                selected={kind === DeploymentKind.Pages ? name : undefined}
              />
              <Workers
                connection={connection}
                accountId={account.id}
                selected={kind === DeploymentKind.Worker ? name : undefined}
              />
            </>
          ) : searching ? (
            <Loading />
          ) : null}
        </>
      }
      detail={
        accountInRoute === undefined || name === undefined ? null : kind ===
          DeploymentKind.Worker ? (
          <WorkerDetail
            connection={connection}
            accountId={accountInRoute}
            workerName={name}
          />
        ) : (
          <PagesDetail
            connection={connection}
            accountId={accountInRoute}
            projectName={name}
          />
        )
      }
    />
  );
}

function PagesProjects({
  connection,
  accountId,
  selected,
}: {
  connection: Connection;
  accountId: string;
  selected: string | undefined;
}) {
  const { lang, t } = useI18n();
  const view = useServicePages(
    connection.id,
    "cloudflare_pages_projects_list",
    { accountId },
    numberedPages<PagesProject>(),
  );
  return (
    <Section title={t("cloudflare.pages")}>
      <ServiceList
        view={view}
        connection={connection}
        empty={t("cloudflare.noPages")}
      >
        {(projects) => (
          <List label={t("cloudflare.pages")}>
            {projects.map(({ name, latestDeployment: latest }) => {
              const created = dateMs(latest?.createdAt);
              return (
                <Row
                  key={name}
                  title={name}
                  detail={latest?.commitMessage}
                  end={
                    latest === null
                      ? t("cloudflare.neverDeployed")
                      : [
                          t(statusOf(latest.status)[0]),
                          created === null ? null : formatAgo(created, lang),
                        ]
                          .filter(Boolean)
                          .join(", ")
                  }
                  tone={latest ? statusOf(latest.status)[1] : Tone.Neutral}
                  selected={name === selected}
                  to={anyDashHref(
                    "c",
                    connection.id,
                    CloudflareView.Deployments,
                    accountId,
                    DeploymentKind.Pages,
                    name,
                  )}
                />
              );
            })}
          </List>
        )}
      </ServiceList>
    </Section>
  );
}

function Workers({
  connection,
  accountId,
  selected,
}: {
  connection: Connection;
  accountId: string;
  selected: string | undefined;
}) {
  const { lang, t } = useI18n();
  const view = useServicePages(
    connection.id,
    "cloudflare_workers_list",
    { accountId },
    numberedPages<Worker>(),
  );
  return (
    <Section title={t("cloudflare.workers")}>
      <ServiceList
        view={view}
        connection={connection}
        empty={t("cloudflare.noWorkers")}
      >
        {(workers) => (
          <List label={t("cloudflare.workers")}>
            {workers.map(({ id, name, deployedAt }) => {
              const deployed = dateMs(deployedAt);
              return (
                <Row
                  key={id}
                  title={name}
                  end={
                    deployed === null
                      ? null
                      : t("status.deployed", {
                          time: formatAgo(deployed, lang),
                        })
                  }
                  selected={name === selected}
                  to={anyDashHref(
                    "c",
                    connection.id,
                    CloudflareView.Deployments,
                    accountId,
                    DeploymentKind.Worker,
                    name,
                  )}
                />
              );
            })}
          </List>
        )}
      </ServiceList>
    </Section>
  );
}

function PagesDetail({
  connection,
  accountId,
  projectName,
}: {
  connection: Connection;
  accountId: string;
  projectName: string;
}) {
  const { lang, t } = useI18n();
  const view = useServicePages(
    connection.id,
    "cloudflare_pages_deployments_list",
    { accountId, projectName },
    numberedPages<PagesDeployment>(),
  );
  return (
    <div className="stack">
      <h2 className="pane-title">{projectName}</h2>
      <ServiceList
        view={view}
        connection={connection}
        empty={t("cloudflare.neverDeployed")}
      >
        {(deployments) => (
          <List label={t("cloudflare.deployments")}>
            {deployments.map((deployment) => {
              const created = dateMs(deployment.createdAt);
              return (
                <Row
                  key={deployment.id}
                  title={deployment.commitMessage ?? deployment.shortId}
                  detail={[
                    deployment.environment === "production"
                      ? t("cloudflare.production")
                      : deployment.environment === "preview"
                        ? t("cloudflare.preview")
                        : null,
                    deployment.branch,
                    deployment.commitHash?.slice(0, 7),
                    created === null ? null : formatAgo(created, lang),
                  ]
                    .filter(Boolean)
                    .join(", ")}
                  end={t(statusOf(deployment.status)[0])}
                  tone={statusOf(deployment.status)[1]}
                >
                  {deployment.webUrl ? (
                    <OpenLink url={deployment.webUrl}>
                      {t("cloudflare.openDeployment")}
                    </OpenLink>
                  ) : null}
                </Row>
              );
            })}
          </List>
        )}
      </ServiceList>
    </div>
  );
}

function WorkerDetail({
  connection,
  accountId,
  workerName,
}: {
  connection: Connection;
  accountId: string;
  workerName: string;
}) {
  const { lang, t } = useI18n();
  const view = useServicePages(
    connection.id,
    "cloudflare_worker_deployments_list",
    { accountId, workerName },
    numberedPages<WorkerDeployment>(),
  );
  return (
    <div className="stack">
      <h2 className="pane-title">{workerName}</h2>
      <ServiceList
        view={view}
        connection={connection}
        empty={t("cloudflare.neverDeployed")}
      >
        {(deployments) => (
          <List label={t("cloudflare.deployments")}>
            {deployments.map((deployment, index) => {
              const created = dateMs(deployment.createdAt);
              const [version] = deployment.versions;
              return (
                <Row
                  key={deployment.id}
                  title={
                    deployment.message ?? version?.id.slice(0, 8) ?? workerName
                  }
                  detail={[
                    deployment.author,
                    // A gradual deployment sends requests to more versions.
                    ...(deployment.versions.length > 1
                      ? deployment.versions.map(
                          ({ id, percentage }) =>
                            `${id.slice(0, 8)} ${formatPercent(percentage / 100, lang)}`,
                        )
                      : []),
                    created === null ? null : formatAgo(created, lang),
                  ]
                    .filter(Boolean)
                    .join(", ")}
                  end={index === 0 ? t("cloudflare.active") : null}
                  tone={Tone.Good}
                />
              );
            })}
          </List>
        )}
      </ServiceList>
    </div>
  );
}

function ZoneView({
  connection,
  route: [zoneInRoute, recordId],
  view,
  segments,
}: {
  connection: Connection;
  route: string[];
  view: CloudflareView.Dns | CloudflareView.Cache;
  segments: React.ReactNode;
}) {
  const { t } = useI18n();
  const zones = useServicePages(
    connection.id,
    "cloudflare_zones_list",
    {},
    numberedPages<Zone>(),
  );
  const {
    selected: zone,
    searching: searchingZone,
    select,
  } = useChoice(connection.id, "zone", zones, idOf, zoneInRoute);
  const records = useServicePages(
    connection.id,
    "cloudflare_dns_records_list",
    { zoneId: zone?.id },
    numberedPages<DnsRecord>(),
    zone !== undefined && view === CloudflareView.Dns,
  );
  const record = records.data?.find(({ id }) => id === recordId);
  const searching = usePageSearch(
    records,
    recordId !== undefined && recordId !== NEW_RECORD && !record,
  );
  // Another zone in its place could receive a change that the link does not
  // name.
  const missingZone = searchingZone ? (
    <Loading />
  ) : (
    <Empty>{t("common.notFoundText")}</Empty>
  );
  const list = (
    <>
      {segments}
      <ServiceList
        view={zones}
        connection={connection}
        empty={t("cloudflare.noZones")}
      >
        {() => (
          <>
            <Picker
              label={t("cloudflare.zone")}
              view={zones}
              selected={zone}
              idOf={idOf}
              nameOf={nameOf}
              onSelect={(id) => {
                select(id);
                navigate(anyDashHref("c", connection.id, view, id));
              }}
            />
            {zone === undefined ? (
              missingZone
            ) : view === CloudflareView.Cache ? (
              <Cache key={zone.id} connection={connection} zone={zone} />
            ) : (
              <Records
                connection={connection}
                zone={zone}
                view={records}
                selected={recordId}
              />
            )}
          </>
        )}
      </ServiceList>
    </>
  );
  // The cache has no items.
  if (view === CloudflareView.Cache) return <div className="stack">{list}</div>;
  return (
    <ListDetail
      detailLabel={t("cloudflare.record")}
      list={list}
      detail={
        recordId === undefined ? null : zone === undefined ? (
          <ServiceContent view={zones} connection={connection} repeated>
            {() => missingZone}
          </ServiceContent>
        ) : recordId === NEW_RECORD ? (
          <RecordForm key={zone.id} connection={connection} zone={zone} />
        ) : (
          <ServiceContent view={records} connection={connection} repeated>
            {() =>
              record ? (
                <RecordForm
                  // A record that changed at the service needs a new form.
                  key={JSON.stringify(record)}
                  connection={connection}
                  zone={zone}
                  record={record}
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

function Records({
  connection,
  zone,
  view,
  selected,
}: {
  connection: Connection;
  zone: Zone;
  view: ReturnType<typeof useServicePages<Page<DnsRecord>, DnsRecord>>;
  selected: string | undefined;
}) {
  const { t } = useI18n();
  return (
    <>
      <WriteAccess connection={connection} />
      {needsWriteAccess(connection) ? null : (
        <Button
          variant={ButtonVariant.Secondary}
          className="show-more"
          onClick={() =>
            navigate(
              anyDashHref(
                "c",
                connection.id,
                CloudflareView.Dns,
                zone.id,
                NEW_RECORD,
              ),
            )
          }
        >
          {t("cloudflare.addRecord")}
        </Button>
      )}
      <ServiceList
        view={view}
        connection={connection}
        empty={t("cloudflare.noRecords")}
      >
        {(records) => (
          <List label={t("cloudflare.dns")}>
            {records.map((record) => (
              <Row
                key={record.id}
                title={shortName(record.name, zone.name)}
                detail={`${record.type}, ${record.content}`}
                end={
                  record.proxiable
                    ? record.proxied
                      ? t("cloudflare.proxied")
                      : t("cloudflare.dnsOnly")
                    : null
                }
                selected={record.id === selected}
                to={anyDashHref(
                  "c",
                  connection.id,
                  CloudflareView.Dns,
                  zone.id,
                  record.id,
                )}
              />
            ))}
          </List>
        )}
      </ServiceList>
    </>
  );
}

const shortName = (name: string, zone: string) =>
  name.endsWith(`.${zone}`) ? name.slice(0, -zone.length - 1) : name;

/** Cloudflare needs the complete name of a record. Names have no case. */
export function completeName(input: string, zone: string): string {
  const name = input.trim().replace(/\.$/, "").toLowerCase();
  if (name === "" || name === "@") return zone;
  return name === zone || name.endsWith(`.${zone}`) ? name : `${name}.${zone}`;
}

const recordTypes = ["A", "AAAA", "CNAME", "MX", "NS", "PTR", "TXT"];
const proxiedTypes = ["A", "AAAA", "CNAME"];
/** Cloudflare selects the time itself. */
const AUTOMATIC_TTL = 1;

const ttls: readonly (readonly [number, MessageKey])[] = [
  [AUTOMATIC_TTL, "cloudflare.ttlAutomatic"],
  [300, "duration.minutes5"],
  [3600, "duration.hour1"],
  [86_400, "duration.day1"],
];

function RecordForm({
  connection,
  zone,
  record,
}: {
  connection: Connection;
  zone: Zone;
  /** The record to change, or none for a new one. */
  record?: DnsRecord;
}) {
  const { t } = useI18n();
  const changed = useServiceChanged(connection.id);
  const [type, setType] = useState(record?.type ?? "A");
  const [name, setName] = useState(
    record ? shortName(record.name, zone.name) : "",
  );
  const [content, setContent] = useState(record?.content ?? "");
  const [ttl, setTtl] = useState(record?.ttl ?? AUTOMATIC_TTL);
  const [proxied, setProxied] = useState(record?.proxied ?? false);
  const [priority, setPriority] = useState(String(record?.priority ?? 10));
  const [comment, setComment] = useState(record?.comment ?? "");
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
  const service = serviceName(connection.serviceId);
  const listHref = anyDashHref("c", connection.id, CloudflareView.Dns, zone.id);
  const readOnly = needsWriteAccess(connection);
  const canProxy = proxiedTypes.includes(type);

  const expected = record
    ? {
        id: record.id,
        name: record.name,
        type: record.type,
        content: record.content,
      }
    : null;
  const finish = async () => {
    navigate(listHref);
    toast.success(t("cloudflare.saved"));
    await changed();
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const fullName = completeName(name, zone.name);
    const next = {
      type,
      name: fullName,
      content: content.trim(),
      ttl,
      ...(canProxy ? { proxied } : {}),
      ...(type === "MX" ? { priority: Number(priority) } : {}),
      ...(comment.trim() ? { comment: comment.trim() } : {}),
    };
    const values = { type, name: fullName, content: next.content };
    setConfirmation(
      expected
        ? {
            title: t("cloudflare.updateTitle", { name: expected.name }),
            description: t("cloudflare.updateText", values),
            confirmLabel: t("common.save"),
            service,
            onConfirm: async () => {
              await call("cloudflare_dns_record_update", {
                connectionId: connection.id,
                zoneId: zone.id,
                expected,
                record: next,
              });
              await finish();
            },
          }
        : {
            title: t("cloudflare.createTitle", { name: fullName }),
            description: t("cloudflare.createText", values),
            confirmLabel: t("cloudflare.create"),
            service,
            onConfirm: async () => {
              await call("cloudflare_dns_record_create", {
                connectionId: connection.id,
                zoneId: zone.id,
                zoneName: zone.name,
                record: next,
              });
              await finish();
            },
          },
    );
  };

  return (
    <article className="card">
      <h2>{record ? record.name : t("cloudflare.newRecord")}</h2>
      {record && !record.editable ? (
        <>
          <Facts
            items={[
              [t("cloudflare.type"), record.type],
              [t("cloudflare.content"), record.content],
            ]}
          />
          <p className="muted">{t("cloudflare.notEditable")}</p>
        </>
      ) : (
        <form className="form" onSubmit={submit}>
          {record ? null : (
            <Select
              label={t("cloudflare.type")}
              value={type}
              onValueChange={(value) => {
                if (value !== null) setType(value);
              }}
            >
              {recordTypes.map((value) => (
                <SelectOption key={value} value={value}>
                  {value}
                </SelectOption>
              ))}
            </Select>
          )}
          <TextField
            label={t("cloudflare.name")}
            description={t("cloudflare.nameHint", { zone: zone.name })}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            value={name}
            onValueChange={setName}
          />
          <TextField
            label={t("cloudflare.contentOf", { type })}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            required
            value={content}
            onValueChange={setContent}
          />
          {type === "MX" ? (
            <TextField
              label={t("cloudflare.priority")}
              type="number"
              min={0}
              max={65_535}
              required
              value={priority}
              onValueChange={setPriority}
            />
          ) : null}
          <Select
            label={t("cloudflare.ttl")}
            value={String(ttl)}
            onValueChange={(value) => {
              if (value !== null) setTtl(Number(value));
            }}
          >
            {ttls.map(([value, text]) => (
              <SelectOption key={value} value={String(value)} label={t(text)}>
                {t(text)}
              </SelectOption>
            ))}
            {/* Keep a time that the user set in the dashboard. */}
            {record && !ttls.some(([value]) => value === record.ttl) ? (
              <SelectOption value={String(record.ttl)}>
                {t("cloudflare.ttlSeconds", { count: record.ttl })}
              </SelectOption>
            ) : null}
          </Select>
          {canProxy ? (
            <Switch
              label={t("cloudflare.proxy")}
              description={t("cloudflare.proxyHint")}
              checked={proxied}
              onCheckedChange={setProxied}
            />
          ) : null}
          <TextField
            label={t("cloudflare.comment")}
            value={comment}
            onValueChange={setComment}
          />
          <Button type="submit" disabled={readOnly}>
            {record ? t("common.save") : t("cloudflare.create")}
          </Button>
        </form>
      )}
      {expected ? (
        <div className="buttons">
          <ChangeButton
            connection={connection}
            label={t("cloudflare.deleteRecord")}
            title={t("cloudflare.deleteTitle", { name: expected.name })}
            description={t("cloudflare.deleteText", {
              type: expected.type,
              content: expected.content,
            })}
            confirmLabel={t("common.delete")}
            danger
            onConfirm={async () => {
              await call("cloudflare_dns_record_delete", {
                connectionId: connection.id,
                zoneId: zone.id,
                expected,
              });
              await finish();
            }}
          />
        </div>
      ) : null}
      <WriteAccess connection={connection} />
      {confirmation ? (
        <ConfirmDialog
          {...confirmation}
          onUncertain={changed}
          open
          onClose={() => setConfirmation(null)}
        />
      ) : null}
    </article>
  );
}

function Cache({ connection, zone }: { connection: Connection; zone: Zone }) {
  const { plural, t } = useI18n();
  const [text, setText] = useState("");
  const urls = text
    .split(/\s+/)
    .map((url) => url.trim())
    .filter(Boolean);
  const purge = async (scope: object) => {
    await call("cloudflare_cache_purge", {
      connectionId: connection.id,
      zoneId: zone.id,
      zoneName: zone.name,
      scope,
    });
    toast.success(t("cloudflare.purged", { zone: zone.name }));
  };
  return (
    <>
      <WriteAccess connection={connection} />
      <article className="card form">
        <h2>{t("cloudflare.purgeUrls")}</h2>
        <Textarea
          label={t("cloudflare.urls")}
          description={t("cloudflare.urlsHint")}
          rows={4}
          placeholder={`https://${zone.name}/`}
          spellCheck={false}
          value={text}
          onValueChange={setText}
        />
        <div className="buttons">
          {urls.length === 0 ? (
            <Button disabled>{t("cloudflare.purge")}</Button>
          ) : (
            <ChangeButton
              connection={connection}
              label={t("cloudflare.purge")}
              variant={ButtonVariant.Primary}
              title={plural("cloudflare.purgeUrlsTitle", urls.length, {
                zone: zone.name,
              })}
              description={
                <ul className="plain-list">
                  {urls.map((url, index) => (
                    <li key={index}>{url}</li>
                  ))}
                </ul>
              }
              confirmLabel={t("cloudflare.purge")}
              onConfirm={async () => {
                await purge({ type: "urls", urls });
                setText("");
              }}
            />
          )}
        </div>
      </article>
      <article className="card form">
        <h2>{t("cloudflare.purgeEverything")}</h2>
        <p>{t("cloudflare.purgeEverythingText")}</p>
        <div className="buttons">
          <ChangeButton
            connection={connection}
            label={t("cloudflare.purgeEverything")}
            title={t("cloudflare.purgeEverythingTitle", { zone: zone.name })}
            description={t("cloudflare.purgeEverythingText")}
            confirmLabel={t("cloudflare.purgeEverything")}
            danger
            onConfirm={() => purge({ type: "everything" })}
          />
        </div>
      </article>
    </>
  );
}

/** The home screen reads the first accounts only. */
const MAX_SUMMARY_ACCOUNTS = 5;

export const readCloudflareSummary: SummaryReader = async ({
  id: connectionId,
}) => {
  const accounts = await readService<Page<Account>>(
    "cloudflare_accounts_list",
    { connectionId },
  );
  const lists = await Promise.all(
    accounts.data.items
      .slice(0, MAX_SUMMARY_ACCOUNTS)
      .map(async ({ id: accountId }) => ({
        accountId,
        result: await call<ServiceData<Page<PagesProject>>>(
          "cloudflare_pages_projects_list",
          { connectionId, accountId },
        ),
      })),
  );
  const latest = lists.flatMap(({ accountId, result }) =>
    (result.data?.items ?? []).flatMap(({ name, latestDeployment }) =>
      latestDeployment
        ? [
            {
              accountId,
              name,
              status: latestDeployment.status,
              atMs: dateMs(latestDeployment.createdAt),
            },
          ]
        : [],
    ),
  );
  const newest = Math.max(
    0,
    ...latest
      .filter(({ status }) => status === "succeeded")
      .map(({ atMs }) => atMs ?? 0),
  );
  const failed = latest.filter(({ status }) => status === "failed");
  return {
    status:
      newest > 0
        ? { kind: "ago", text: "status.deployed", atMs: newest }
        : null,
    tone: failed.length > 0 ? Tone.Neutral : Tone.Good,
    attention: failed.map(({ accountId, name, atMs }): AttentionItem => ({
      id: `${accountId}/${name}`,
      title: name,
      status: { kind: "text", text: "cloudflare.deploymentFailed" },
      atMs,
      route: [
        CloudflareView.Deployments,
        accountId,
        DeploymentKind.Pages,
        name,
      ],
    })),
    ...oldest([accounts, ...lists.map(({ result }) => result)]),
  };
};
