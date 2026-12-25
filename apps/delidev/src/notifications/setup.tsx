// SPDX-License-Identifier: Apache-2.0
import { Button, ButtonVariant } from "delino-ui/button";
import { Checkbox, CheckboxGroup } from "delino-ui/checkbox";
import { RadioGroup, RadioGroupItem } from "delino-ui/radio-group";
import { TextField } from "delino-ui/text-field";
import { useState } from "react";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import {
  numberedPages,
  type Paging,
  useConnectionsChanged,
  useServiceData,
  useServicePages,
} from "../queries.ts";
import { serviceName } from "../services/catalog.ts";
import { type Account, useAccounts } from "../services/cloudflare.tsx";
import { type Organization, organizationPaging } from "../services/issues.tsx";
import {
  type Named,
  ProjectForm,
  ProjectPicker,
  useProject,
} from "../services/posthog.tsx";
import type { SupabaseProject } from "../services/supabase.tsx";
import { Access, type Connection, ServiceId, type SignIn } from "../types.ts";
import { ConfirmButton } from "../ui/actions.tsx";
import { useChoice } from "../ui/choice.ts";
import { Empty, ServiceContent, ServiceList } from "../ui/data.tsx";
import { Picker } from "../ui/picker.tsx";
import { SignInButton } from "../ui/sign-in.tsx";
import type { ConnectionNotifications } from "./model.ts";

interface SetupProps {
  connection: Connection;
  onDone: (notifications: ConnectionNotifications) => void;
}

/** Selects what the service sends, and registers the webhook there. */
export function AutomaticSetup(props: SetupProps) {
  const { connection } = props;
  // A sign-in asks for the access that registers a webhook only now.
  if (connection.notificationAccess === false) {
    return connection.serviceId === ServiceId.Sentry ? (
      <NotificationAccess connection={connection} />
    ) : (
      <NeedsToken connection={connection} />
    );
  }
  switch (connection.serviceId) {
    case ServiceId.Sentry:
    case ServiceId.Glitchtip:
      return <IssueProjectSetup {...props} />;
    case ServiceId.Grafana:
      return <GrafanaSetup {...props} />;
    case ServiceId.Cloudflare:
      return <CloudflareSetup {...props} />;
    case ServiceId.Posthog:
      return <PosthogSetup {...props} />;
    case ServiceId.Supabase:
      return <SupabaseSetup {...props} />;
    default:
      return null;
  }
}

function NotificationAccess({ connection }: { connection: Connection }) {
  const { t } = useI18n();
  const changed = useConnectionsChanged();
  const service = serviceName(connection.serviceId);
  return (
    <div className="stack">
      <p>{t("notify.needsAccess", { service })}</p>
      <SignInButton<Connection>
        service={service}
        start={() =>
          call<SignIn>("sign_in_start", {
            input: {
              connectionId: connection.id,
              access: connection.access ?? Access.Read,
              notifications: true,
            },
          })
        }
        onDone={(result) => void changed(result.id)}
      >
        {t("access.allowChanges")}
      </SignInButton>
    </div>
  );
}

/** Cloudflare does not document the scope that a sign-in needs. */
function NeedsToken({ connection }: { connection: Connection }) {
  const { t } = useI18n();
  return (
    <p>
      {t("notify.needsToken", { service: serviceName(connection.serviceId) })}
    </p>
  );
}

/** Asks before the app creates the webhook at the service. */
function RegisterButton({
  connection,
  target,
  resourceName,
  title,
  onDone,
  disabled = false,
}: SetupProps & {
  target: object;
  resourceName: string;
  title: string;
  disabled?: boolean;
}) {
  const { t } = useI18n();
  const service = serviceName(connection.serviceId);
  return (
    <ConfirmButton
      label={t("notify.addWebhook")}
      variant={ButtonVariant.Primary}
      disabled={disabled}
      title={title}
      description={t("notify.addWebhookText", { service })}
      confirmLabel={t("notify.addWebhook")}
      service={service}
      onConfirm={async () => {
        onDone(
          await call<ConnectionNotifications>("notification_register", {
            connectionId: connection.id,
            target,
            resourceName,
          }),
        );
      }}
    />
  );
}

interface IssueProject {
  id: string;
  slug: string;
  name: string;
}

const projectPaging: Paging<
  { projects: IssueProject[]; nextCursor: string | null },
  IssueProject
> = {
  argument: "cursor",
  items: (page) => page.projects,
  next: (page) => page.nextCursor,
};

function IssueProjectSetup({ connection, onDone }: SetupProps) {
  const { t } = useI18n();
  const organizations = useServicePages(
    connection.id,
    "issue_organizations_list",
    {},
    organizationPaging,
  );
  const { selected: organization, select: choose } = useChoice<Organization>(
    connection.id,
    "organization",
    organizations,
    ({ slug }) => slug,
  );
  const projects = useServicePages(
    connection.id,
    "issue_projects_list",
    { organization: organization?.slug },
    projectPaging,
    organization !== undefined,
  );
  const [slug, setSlug] = useState<string | null>(null);
  const project = projects.data?.find((entry) => entry.slug === slug);
  return (
    <ServiceList
      view={organizations}
      connection={connection}
      empty={t("issues.noOrganization")}
    >
      {() => (
        <>
          <Picker
            label={t("issues.organization")}
            view={organizations}
            selected={organization}
            idOf={(entry) => entry.slug}
            nameOf={(entry) => entry.name}
            onSelect={(value) => {
              setSlug(null);
              choose(value);
            }}
          />
          <ServiceList
            view={projects}
            connection={connection}
            empty={t("notify.noProjects")}
          >
            {(entries) => (
              <Choice
                label={t("issues.project")}
                entries={entries}
                idOf={(entry) => entry.slug}
                nameOf={(entry) => entry.name}
                value={slug}
                onSelect={setSlug}
              />
            )}
          </ServiceList>
          <RegisterButton
            connection={connection}
            onDone={onDone}
            disabled={project === undefined}
            target={{
              type: "issue-project",
              organization: organization?.slug,
              project: project?.slug,
            }}
            resourceName={project?.name ?? ""}
            title={t("notify.addWebhookTitle", { name: project?.name ?? "" })}
          />
        </>
      )}
    </ServiceList>
  );
}

function Choice<T>({
  label,
  entries,
  idOf,
  nameOf,
  value,
  onSelect,
}: {
  label: string;
  entries: T[];
  idOf: (entry: T) => string;
  nameOf: (entry: T) => string;
  value: string | null;
  onSelect: (id: string) => void;
}) {
  return (
    <RadioGroup
      label={label}
      className="choices"
      value={value}
      onValueChange={(next) => {
        if (next !== null) onSelect(next);
      }}
    >
      {entries.map((entry) => (
        <RadioGroupItem key={idOf(entry)} value={idOf(entry)}>
          {nameOf(entry)}
        </RadioGroupItem>
      ))}
    </RadioGroup>
  );
}

/** Grafana needs a title that no other contact point has. */
function uniqueTitle(): string {
  const [value = 0] = crypto.getRandomValues(new Uint16Array(1));
  return `DeliDev ${value.toString(16).padStart(4, "0")}`;
}

function GrafanaSetup({ connection, onDone }: SetupProps) {
  const { t } = useI18n();
  const [title, setTitle] = useState(uniqueTitle);
  return (
    <>
      <TextField
        label={t("notify.contactPoint")}
        description={t("notify.contactPointHint")}
        maxLength={100}
        value={title}
        onValueChange={setTitle}
      />
      <RegisterButton
        connection={connection}
        onDone={onDone}
        disabled={title.trim() === ""}
        target={{ type: "grafana-contact-point" }}
        resourceName={title.trim()}
        title={t("notify.contactPointTitle", { name: title.trim() })}
      />
    </>
  );
}

interface AlertType {
  id: string;
  name: string;
  description: string | null;
  category: string | null;
  filters: {
    key: string;
    isRequired: boolean;
    acceptsMany: boolean;
    values: { id: string; description: string | null }[];
  }[];
}

function CloudflareSetup({ connection, onDone }: SetupProps) {
  const { t } = useI18n();
  const accounts = useAccounts(connection);
  const { selected: account, select: choose } = useChoice<Account>(
    connection.id,
    "account",
    accounts,
    ({ id }) => id,
  );
  return (
    <ServiceList
      view={accounts}
      connection={connection}
      empty={t("cloudflare.noAccounts")}
    >
      {() => (
        <>
          <Picker
            label={t("cloudflare.account")}
            view={accounts}
            selected={account}
            idOf={({ id }) => id}
            nameOf={({ name }) => name}
            onSelect={choose}
          />
          {account ? (
            <AlertTypes
              key={account.id}
              connection={connection}
              account={account}
              onDone={onDone}
            />
          ) : null}
        </>
      )}
    </ServiceList>
  );
}

/** Selected values for each filter of each alert type. */
type Filters = Record<string, Record<string, string[]>>;

function AlertTypes({
  connection,
  account,
  onDone,
}: SetupProps & { account: Account }) {
  const { t } = useI18n();
  const view = useServiceData<AlertType[]>(
    connection.id,
    "cloudflare_alert_types_list",
    { accountId: account.id },
  );
  const [selected, setSelected] = useState<string[]>([]);
  const [filters, setFilters] = useState<Filters>({});
  const setFilter = (type: string, key: string, values: string[]) =>
    setFilters((current) => ({
      ...current,
      [type]: { ...current[type], [key]: values },
    }));
  const chosen = (view.data ?? []).filter(({ id }) => selected.includes(id));
  // Cloudflare rejects a policy without a required filter.
  const complete = chosen.every((type) =>
    type.filters.every(
      ({ key, isRequired }) =>
        !isRequired || (filters[type.id]?.[key] ?? []).length > 0,
    ),
  );
  return (
    <>
      <ServiceContent view={view} connection={connection}>
        {(types) => (
          <CheckboxGroup
            className="choices"
            aria-label={t("notify.alertTypes")}
            value={selected}
            onValueChange={(value) => setSelected([...value])}
          >
            {types.map((type) => (
              <div key={type.id} className="stack">
                <Checkbox
                  value={type.id}
                  label={type.name}
                  description={type.description}
                />
                {selected.includes(type.id)
                  ? type.filters
                      .filter(({ isRequired }) => isRequired)
                      .map((filter) => (
                        <RequiredFilter
                          key={filter.key}
                          filter={filter}
                          value={filters[type.id]?.[filter.key] ?? []}
                          onChange={(values) =>
                            setFilter(type.id, filter.key, values)
                          }
                        />
                      ))
                  : null}
              </div>
            ))}
          </CheckboxGroup>
        )}
      </ServiceContent>
      <RegisterButton
        connection={connection}
        onDone={onDone}
        disabled={chosen.length === 0 || !complete}
        target={{
          type: "cloudflare-account",
          accountId: account.id,
          alertTypes: chosen.map(({ id }) => ({
            type: id,
            ...(filters[id] ? { filters: filters[id] } : {}),
          })),
        }}
        resourceName={account.name}
        title={t("notify.addWebhookTitle", { name: account.name })}
      />
    </>
  );
}

function RequiredFilter({
  filter,
  value,
  onChange,
}: {
  filter: AlertType["filters"][number];
  value: string[];
  onChange: (values: string[]) => void;
}) {
  const { t } = useI18n();
  // The parent keeps the values when the user clears the alert type.
  const [text, setText] = useState(() => value.join(", "));
  // Cloudflare does not list the values of some filters, for example IDs.
  if (filter.values.length === 0) {
    return (
      <TextField
        label={filter.key}
        description={t("notify.filterHint")}
        value={text}
        spellCheck={false}
        onValueChange={(next) => {
          setText(next);
          onChange(
            next
              .split(",")
              .map((entry) => entry.trim())
              .filter(Boolean),
          );
        }}
      />
    );
  }
  return (
    <fieldset className="filter">
      <legend>{filter.key}</legend>
      {filter.values.map(({ id, description }) => (
        // These boxes are not alert types, so they are not in the group.
        <label key={id} className="filter-value">
          <input
            type={filter.acceptsMany ? "checkbox" : "radio"}
            checked={value.includes(id)}
            onChange={(event) => {
              const others = filter.acceptsMany
                ? value.filter((entry) => entry !== id)
                : [];
              onChange(event.target.checked ? [...others, id] : others);
            }}
          />
          {description ?? id}
        </label>
      ))}
    </fieldset>
  );
}

interface PosthogAlert extends Named {
  insightName: string | null;
  enabled: boolean;
}

function PosthogSetup({ connection, onDone }: SetupProps) {
  const { t } = useI18n();
  const state = useProject(connection);
  const { projectId } = state;
  const alerts = useServicePages(
    connection.id,
    "posthog_alerts_list",
    { projectId },
    numberedPages<PosthogAlert>(),
    projectId !== undefined,
  );
  const [alertId, setAlertId] = useState<string | null>(null);
  const alert = alerts.data?.find(({ id }) => id === alertId);
  const content = (
    <>
      <ServiceList
        view={alerts}
        connection={connection}
        empty={t("notify.noPosthogAlerts")}
      >
        {(entries) => (
          <Choice
            label={t("notify.posthogAlert")}
            entries={entries}
            idOf={({ id }) => id}
            nameOf={({ name, insightName }) =>
              insightName ? `${name} (${insightName})` : name
            }
            value={alertId}
            onSelect={setAlertId}
          />
        )}
      </ServiceList>
      <RegisterButton
        connection={connection}
        onDone={onDone}
        disabled={alert === undefined}
        target={{ type: "posthog-alert", projectId, alertId }}
        resourceName={alert?.name ?? ""}
        title={t("notify.addWebhookTitle", { name: alert?.name ?? "" })}
      />
    </>
  );
  if (state.cannotList) {
    return projectId === undefined ? (
      <>
        <ProjectPicker connection={connection} state={state} />
        <ProjectForm onOpen={state.selectProject} />
      </>
    ) : (
      <>
        <p>{t("posthog.enteredProject", { id: projectId })}</p>
        <Button
          variant={ButtonVariant.Secondary}
          onClick={() => {
            setAlertId(null);
            state.selectProject(null);
          }}
        >
          {t("posthog.otherProject")}
        </Button>
        {content}
      </>
    );
  }
  return (
    <ProjectPicker
      connection={connection}
      state={state}
      onChange={() => setAlertId(null)}
    >
      {content}
    </ProjectPicker>
  );
}

function SupabaseSetup({ connection, onDone }: SetupProps) {
  const { t } = useI18n();
  const projects = useServiceData<SupabaseProject[]>(
    connection.id,
    "supabase_projects_list",
  );
  const [id, setId] = useState<string | null>(null);
  const project = projects.data?.find((entry) => entry.id === id);
  return (
    <ServiceContent view={projects} connection={connection}>
      {(entries) =>
        entries.length === 0 ? (
          <Empty>{t("supabase.noProjects")}</Empty>
        ) : (
          <>
            <Choice
              label={t("supabase.project")}
              entries={entries}
              idOf={(entry) => entry.id}
              nameOf={(entry) => entry.name}
              value={id}
              onSelect={setId}
            />
            <RegisterButton
              connection={connection}
              onDone={onDone}
              disabled={project === undefined}
              target={{ type: "supabase-project", projectId: id }}
              resourceName={project?.name ?? ""}
              title={t("notify.addWebhookTitle", {
                name: project?.name ?? "",
              })}
            />
          </>
        )
      }
    </ServiceContent>
  );
}
