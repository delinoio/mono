// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { type MessageKey, t } from "./i18n";

/** A hosted service that embeds the console and supplies its own sign-in. */
export interface Host {
  organizationId?: string;
  onDirectoryFailure?: () => void;
  /** Origin of the management and inference APIs. */
  origin: string;
  /** The current access token, or undefined after the session ended. */
  token: () => Promise<string | undefined>;
  /**
   * Every management action that this service offers in the console. It must
   * contain `identity.list` and `usage.get`, which every session needs to load
   * the directory and Overview.
   */
  actions: ReadonlySet<string>;
  /** Settings of the signed-in account. */
  accountUrl: string;
  /** The Installations page, with a callback to refresh the directory. */
  installations: (refreshDirectory: () => void) => ReactNode;
}

// One document shows one console, so the host never changes after startup.
// Without a host, the console belongs to the installation that serves it.
let host: Host | undefined;
export function setHost(next: Host | undefined) {
  host = next;
}
export function getHost() {
  return host;
}

export interface Session {
  ID: string;
  Token?: string;
  Workspace?: string;
}

interface Scope {
  ID: string;
  Name?: string;
  Email?: string;
  Organization?: string;
  Team?: string;
  Owner?: string;
  Scope?: string;
  Role?: string;
  Permissions?: string[];
}
export interface Binding {
  User: string;
  Scope: string;
  Role: string;
}
export interface Directory {
  Actor: string;
  Users?: Scope[];
  Services?: Scope[];
  Bindings?: Binding[];
  Workspaces?: (Scope & { Name: string })[];
  Organizations?: Scope[];
  Teams?: Scope[];
  Permissions?: Record<string, string[]>;
  InstallationOwner?: boolean;
}

/**
 * Names the team of a workspace, with its organization when another team has
 * the same name. The directory lists only teams that the person can view, so
 * an unlisted team shows its ID.
 */
export function teamLabel(directory: Directory, teamID = "") {
  const teams = directory.Teams ?? [];
  const team = teams.find((item) => item.ID === teamID);
  const name = team?.Name || teamID;
  if (!teams.some((item) => item.ID !== teamID && item.Name === name))
    return name;
  const organization = directory.Organizations?.find(
    (item) => item.ID === team?.Organization,
  );
  return `${name} · ${organization?.Name || team?.Organization || teamID}`;
}

/**
 * The picker label of each workspace. Workspaces that share a name, such as the
 * `Default` workspace of every team, also name their team, and their ID if the
 * team does not tell them apart.
 */
export function workspaceLabels(directory: Directory) {
  const workspaces = directory.Workspaces ?? [];
  const count = (values: string[]) =>
    values.reduce(
      (counts, value) => counts.set(value, (counts.get(value) ?? 0) + 1),
      new Map<string, number>(),
    );
  const names = count(workspaces.map((item) => item.Name));
  const named = workspaces.map((item) => ({
    ID: item.ID,
    label:
      names.get(item.Name)! > 1
        ? `${item.Name} · ${teamLabel(directory, item.Team)}`
        : item.Name,
  }));
  const labels = count(named.map((item) => item.label));
  return new Map(
    named.map(({ ID, label }) => [
      ID,
      labels.get(label)! > 1 ? `${label} · ${ID}` : label,
    ]),
  );
}

export type Values = Record<string, unknown>;
type Kind =
  | "text"
  | "area"
  | "check"
  | "date"
  | "email"
  | "json"
  | "list"
  | "number"
  | "password"
  | "url"
  | string[];
export type Field = [
  key: string,
  label: MessageKey,
  kind?: Kind,
  preset?: string,
];
interface Operation {
  title: MessageKey;
  fields: Field[];
  help?: MessageKey;
  action?: "provider.set";
  permission?: "manage" | "manage_keys" | "use" | "view" | "manage_roles";
  build?: (data: Values) => Values;
}

// Only form definitions can set action names or input paths. User-provided
// JSON is a value, never a property path or a template.
const name: Field = ["Name", "common.name"];
const key: Field = ["KeyID", "field.virtualKeyId"];
const model: Field[] = [
  ["Key", "field.virtualKeyId"],
  ["Model", "field.modelAlias"],
  ["Text", "common.input", "area"],
];
const limits: Field[] = [
  ["Requests?", "field.requestCap", "number"],
  ["Tokens?", "field.tokenCap", "number"],
  ["MicroUSD?", "field.budgetInMicroUsd", "number"],
];
const grants: Field[] = [
  ["Models?", "field.modelsCommaSeparated", "list"],
  ["Providers?", "field.providersCommaSeparated", "list"],
];
const role: Field[] = [
  ["Scope", "field.teamOrOrganizationId"],
  ["Role", "field.role", ["viewer", "member", "admin", "owner"]],
];
const overlap: Field = ["OverlapSeconds?", "field.overlapInSeconds", "number"];
const run: Field = ["RunID", "field.runId"];
const route: Field[] = [
  ["Provider", "field.providerName"],
  ["Key?", "field.providerKeyName"],
  ["Model", "field.upstreamModel"],
  ["Context", "field.contextLimitInTokens", "number", "8192"],
  ["Features?", "field.featuresCommaSeparated", "list"],
  ["InputUSD?", "field.inputUsdPerToken"],
  ["OutputUSD?", "field.outputUsdPerToken"],
  ["Free?", "field.thisModelIsFree", "check"],
];
const provider: Field = ["Provider", "field.providerName"];
const period: Field[] = [
  ["From?", "field.from", "date"],
  ["To?", "field.untilExclusive", "date"],
];
const statement: Field[] = [
  ["Account", "field.accountAsShownInUsage"],
  ["Provider?", "field.providerName"],
  ["From", "field.from", "date"],
  ["To", "field.untilExclusive", "date"],
  ["Currency", "field.currency", ["USD"]],
];
const usage: Field[] = [
  ...period,
  ["Provider?", "field.providerName"],
  ["Account?", "common.account"],
  ["Key?", "field.virtualKeyId"],
  ["Customer?", "field.customerId"],
  ["Model?", "common.model"],
  ["Alias?", "field.alias"],
  ["Run?", "field.runId"],
  ["Tags?", "field.costTagsJsonObject", "json"],
];
function confirmed(
  title: MessageKey,
  fields: Field[],
  confirmation: MessageKey,
  permission: Operation["permission"] = "manage",
): Operation {
  return {
    title,
    permission,
    fields: [...fields, ["Confirm", confirmation, "check"]],
    build: ({ Confirm, ...data }) => data,
  };
}
function read(title: MessageKey, fields: Field[] = []): Operation {
  return { title, permission: "view", fields };
}

const definitions = {
  "provider.delete": confirmed(
    "action.providerDelete",
    [name],
    "action.providerDeleteConfirm",
    "manage_keys",
  ),
  "credential.revoke": confirmed(
    "action.credentialRevoke",
    [name],
    "action.credentialRevokeConfirm",
    "manage_keys",
  ),
  "account.connect": {
    title: "action.accountConnect",
    permission: "manage_keys",
    // The dialog has its own form, because the inputs depend on the service.
    fields: [],
  },
  "pool.list": read("action.poolList"),
  "pool.set": {
    title: "action.poolSet",
    permission: "manage_keys",
    fields: [],
  },
  "pool.delete": confirmed(
    "action.poolDelete",
    [name],
    "action.poolDeleteConfirm",
    "manage_keys",
  ),
  "alias.delete": confirmed(
    "action.aliasDelete",
    [name],
    "action.aliasDeleteConfirm",
  ),
  "key.cancel": confirmed("action.keyCancel", [key], "action.keyCancelConfirm"),
  "key.update": {
    title: "action.keyUpdate",
    fields: [
      key,
      ["ExpiresAt?", "field.expiration", "date"],
      ...grants,
      ...limits,
    ],
    help: "action.keyUpdateHelp",
  },
  "cache.invalidate": confirmed(
    "action.cacheInvalidate",
    [],
    "action.cacheInvalidateConfirm",
  ),
  "audit.list": { title: "action.auditList", fields: [] },
  "model.sync": {
    title: "action.modelSync",
    permission: "manage_keys",
    fields: [provider, ["Key?", "field.providerKeyName"]],
  },
  "model.status": read("action.modelStatus", [provider]),
  "model.compare": read("action.modelCompare", [
    ["Models", "field.modelsJsonArrayOfProvider", "json"],
  ]),
  "model.retirements": read("action.modelRetirements", [
    ["Days", "field.daysAhead03650", "number", "30"],
    ["Provider?", "field.providerName"],
  ]),
  "model.review": read("action.modelReview", [
    ["Provider?", "field.providerName"],
    ["All?", "field.includeKeptPrices", "check"],
  ]),
  "model.resolve": {
    title: "action.modelResolve",
    fields: [
      provider,
      ["ID", "field.upstreamModelId"],
      ["Proposal", "field.proposalId"],
      ["Decision", "field.decision", ["accept", "keep"]],
    ],
  },
  "model.set": {
    title: "action.modelSet",
    fields: [
      provider,
      ["ID", "field.upstreamModelId"],
      ["InputUSD?", "field.inputUsdPerToken"],
      ["OutputUSD?", "field.outputUsdPerToken"],
      ["Context?", "field.contextLimit", "number"],
      ["Features?", "field.featuresCommaSeparated", "list"],
      ["RetiresAt?", "field.retirement", "date"],
      ["Replacement?", "field.recommendedReplacement"],
    ],
  },
  "usage.get": read("action.usageGet", [
    ["GroupBy?", "field.groupByForExampleModel"],
    ...usage,
  ]),
  "usage.list": read("action.usageList", usage),
  "billing.get": read("action.billingGet", statement),
  "billing.set": confirmed(
    "action.billingSet",
    [...statement, ["MicroUSD", "field.statementAmountInMicroUsd", "number"]],
    "action.billingSetConfirm",
  ),
  "usage.reconcile": confirmed(
    "action.usageReconcile",
    [
      ["ID", "field.requestId"],
      ["ChargeUSD", "field.verifiedChargeInUsd"],
      ["Input?", "field.inputTokens", "number"],
      ["Output?", "field.outputTokens", "number"],
    ],
    "action.usageReconcileConfirm",
  ),
  "budget.alerts": read("action.budgetAlerts"),
  "shadow.compare": read("action.shadowCompare", period),
  "video.cancel": confirmed(
    "action.videoCancel",
    [
      ["ID", "field.proxyVideoId"],
      ["Key", "field.virtualKeyId"],
      ["RunID?", "field.runId"],
    ],
    "action.videoCancelConfirm",
  ),
  "tool.record": {
    title: "action.toolRecord",
    permission: "use",
    fields: [
      run,
      ["RequestID", "field.requestId"],
      ["CallID", "field.callId"],
      name,
      ["Outcome", "field.outcome", ["success", "failed", "blocked"]],
      ["DurationMS", "field.durationInMilliseconds", "number"],
      ["Rule?", "field.ruleRequiredIfBlocked"],
    ],
  },
  "run.confirm": confirmed(
    "action.runConfirm",
    [run],
    "action.runConfirmConfirm",
  ),
  "monitor.configure": confirmed(
    "action.monitorConfigure",
    [
      ["Rules", "field.alertRulesJsonArray", "json"],
      ["Publish", "field.publicStatusFieldsJsonArray", "json"],
    ],
    "action.monitorConfigureConfirm",
  ),
  "monitor.replay": confirmed(
    "action.monitorReplay",
    [["ID", "field.heldEventId"]],
    "action.monitorReplayConfirm",
  ),
  "hybrid.status": { title: "action.hybridStatus", fields: [] },
  "hybrid.replay": confirmed(
    "action.hybridReplay",
    [["ID", "field.heldEventId"]],
    "action.hybridReplayConfirm",
  ),
  "config.history": read("action.configHistory"),
  "config.rollback": {
    title: "action.configRollback",
    permission: "manage_keys",
    fields: [["Version", "field.revisionNumber", "number"]],
  },
  "config.import": {
    title: "action.configImport",
    help: "action.configImportHelp",
    fields: [["YAML", "field.litellmConfiguration", "area"]],
  },
  mock: {
    permission: "manage_keys",
    title: "action.mock",
    action: "provider.set",
    fields: [
      name,
      [
        "Steps?",
        "field.scriptedStepsJsonArray",
        "json",
        '[{"Status":200,"Body":"{\\"choices\\":[{\\"message\\":{\\"role\\":\\"assistant\\",\\"content\\":\\"Hello!\\"}}]}"}]',
      ],
    ],
    build: (data) => ({ ...data, Mock: true, CreateOnly: true }),
  },
  "provider.set": {
    permission: "manage_keys",
    title: "action.providerSet",
    help: "action.providerSetHelp",
    build: (data) => ({ ...data, CreateOnly: true }),
    fields: [
      name,
      ["BaseURL", "field.baseUrl", "url"],
      ["Local?", "field.selfHostedProvider", "check"],
      ["RequiresKey?", "field.requireAProviderKey", "check"],
      ["Operations?", "field.allowedApiPathsCommaSeparated", "list"],
    ],
  },
  "provider.list": read("action.providerList"),
  "catalog.search": {
    title: "action.catalogSearch",
    fields: [["Query?", "field.searchProviderNames"]],
    permission: "view",
  },
  "credential.set": {
    title: "action.credentialSet",
    permission: "manage_keys",
    fields: [
      ["Provider", "field.providerName"],
      name,
      ["Secret?", "field.newSecret", "password"],
      ["Ref?", "field.secretReference"],
      ["Account?", "field.upstreamAccount"],
      ["QuotaGroup?", "field.sharedQuotaGroup"],
      ["Users?", "field.allowedUserIdsCommaSeparated", "list"],
      ["Keys?", "field.allowedVirtualKeyIdsComma", "list"],
      ["Models?", "field.allowedModelsCommaSeparated", "list"],
    ],
    help: "action.credentialSetHelp",
    build: (data) => {
      if (Boolean(data.Secret) === Boolean(data.Ref))
        throw Error(t("form.provideExactlyOneCredentialSource"));
      return data;
    },
  },
  "alias.set": {
    title: "action.aliasSet",
    fields: [
      name,
      ...route,
      ["Fallbacks?", "field.additionalRoutesJsonArray", "json"],
    ],
    build: ({ Name, Fallbacks = [], ...primary }) => {
      if (!Array.isArray(Fallbacks))
        throw Error(t("form.enterFallbacksAsAJson"));
      return { Name, Routes: [primary, ...Fallbacks] };
    },
  },
  simulate: {
    title: "action.simulate",
    fields: model,
    permission: "use",
    help: "action.simulateHelp",
  },
  estimate: { title: "action.estimate", fields: model, permission: "use" },
  playground: {
    title: "action.playground",
    fields: [
      ["Token", "field.virtualApiKey", "password"],
      ["Models", "field.modelAliasesCommaSeparated", "list"],
      ["Text", "common.input", "area"],
      ["Confirm", "field.iAuthorizeTheseCallsAnd", "check"],
    ],
    permission: "use",
    help: "action.playgroundHelp",
  },
  "policy.get": {
    title: "action.policyGet",
    fields: [["Key?", "field.virtualKeyId"]],
    permission: "view",
  },
  "policy.set": {
    title: "action.policySet",
    help: "action.policySetHelp",
    fields: [
      ["Key?", "field.virtualKeyId"],
      [
        "Limits",
        "field.limitsJson",
        "json",
        '{"Budget":1000000,"RPM":60,"Concurrency":5}',
      ],
      ["Access", "field.accessRulesJson", "json", "{}"],
      ["Guard", "field.contentAndToolRulesJson", "json", "{}"],
      ["Confirm", "field.replaceTheSelectedPolicy", "check"],
    ],
    build: ({ Confirm, ...data }) => data,
  },
  "key.issue": {
    title: "action.keyIssue",
    fields: [
      name,
      ["Owner?", "field.serviceAccountId"],
      ["ExpiresAt?", "field.expiration", "date"],
      ...grants,
      ...limits,
    ],
  },
  "key.derive": {
    title: "action.keyDerive",
    fields: [
      key,
      name,
      ["RunID?", "field.runId"],
      ["ExpiresAt", "field.expiration", "date"],
      ...grants,
      ...limits,
    ],
  },
  "key.rotate": {
    title: "action.keyRotate",
    fields: [key, overlap],
    help: "action.keyRotateHelp",
  },
  "key.schedule": {
    title: "action.keySchedule",
    fields: [
      key,
      ["At", "field.rotationTime", "date"],
      ["Destination", "field.registeredSecretDestination"],
      overlap,
    ],
  },
  "key.revoke": {
    title: "action.keyRevoke",
    fields: [
      key,
      ["VersionID?", "field.versionId"],
      ["Confirm", "field.revokeAccessImmediately", "check"],
    ],
    help: "action.keyRevokeHelp",
    build: ({ Confirm, ...data }) => data,
  },
  "request.get": {
    title: "action.requestGet",
    fields: [["ID", "field.requestId"]],
    permission: "view",
  },
  "run.start": {
    title: "action.runStart",
    fields: [
      key,
      ["ParentID?", "field.parentRunId"],
      ["Runtime?", "field.runtimeId"],
      ...limits,
    ],
    permission: "use",
  },
  "run.get": { title: "action.runGet", fields: [run], permission: "view" },
  "run.stop": {
    title: "action.runStop",
    fields: [run],
    help: "action.runStopHelp",
  },
  "organization.create": {
    title: "action.organizationCreate",
    fields: [name],
    permission: "manage_roles",
  },
  "team.create": {
    title: "action.teamCreate",
    fields: [
      ["ID", "field.id"],
      name,
      ["Organization", "field.organizationId"],
    ],
    permission: "manage_roles",
  },
  "workspace.create": {
    title: "action.workspaceCreate",
    fields: [["ID", "field.id"], name, ["Team", "field.teamId"]],
    permission: "manage_roles",
  },
  invite: {
    title: "action.invite",
    fields: [["Email", "field.email", "email"], ...role],
    permission: "manage_roles",
  },
  "role.bind": {
    title: "action.roleBind",
    fields: [["User", "field.userId"], ...role],
    permission: "manage_roles",
  },
  "role.remove": {
    title: "action.roleRemove",
    fields: [
      ["User", "field.userId"],
      ["Scope", "field.teamOrOrganizationId"],
    ],
    permission: "manage_roles",
  },
  recover: {
    title: "action.recover",
    fields: [["User", "field.userId"]],
    permission: "manage_roles",
  },
  "service.create": {
    title: "action.serviceCreate",
    fields: [
      name,
      ...role,
      ["Permissions", "field.permissionsCommaSeparated", "list", "view"],
    ],
    permission: "manage_roles",
    help: "action.serviceCreateHelp",
  },
  "service.revoke": {
    title: "action.serviceRevoke",
    fields: [["ID", "field.serviceAccountId"]],
    permission: "manage_roles",
  },
  "team.transfer": {
    title: "action.teamTransfer",
    fields: [
      ["User", "field.userId"],
      ["Team", "field.destinationTeamId"],
      ["Scope", "field.sourceTeamId"],
      role[1],
    ],
    permission: "manage_roles",
  },
  "oidc.link": {
    title: "action.oidcLink",
    fields: [["Token", "field.idToken", "password"]],
    permission: "view",
  },
  "monitor.get": {
    title: "action.monitorGet",
    fields: [],
    permission: "view",
  },
  "session.list": {
    title: "action.sessionList",
    fields: [],
    permission: "view",
  },
  "session.revoke": {
    title: "action.sessionRevoke",
    fields: [["ID", "field.sessionId"]],
    permission: "view",
  },
  "config.preview": {
    title: "action.configPreview",
    fields: [["YAML", "field.configuration", "area"]],
    help: "action.configPreviewHelp",
  },
  "backup.create": {
    permission: "manage_keys",
    title: "action.backupCreate",
    fields: [["Password", "field.backupPassword", "password"]],
  },
  "backup.restore": {
    permission: "manage_keys",
    title: "action.backupRestore",
    fields: [
      ["Password", "field.backupPassword", "password"],
      ["Archive", "field.encryptedArchive", "area"],
      ["SourceWorkspace?", "field.sourceWorkspaceIdForAn"],
    ],
  },
} satisfies Record<string, Operation>;

export type Action = keyof typeof definitions;
export const operations: Record<Action, Operation> = definitions;

/** Reports whether the service behind this console offers an action. */
export function supports(action: Action) {
  return !host || host.actions.has(operations[action].action ?? action);
}

// Inputs that only a self-hosted installation accepts.
const installationInputs: Partial<Record<Action, string[]>> = {
  "provider.set": ["Local?", "RequiresKey?"],
  "credential.set": ["Ref?"],
  "key.issue": ["Owner?"],
};

/** The form of an action, without the inputs that the service rejects. */
export function operationFor(action: Action): Operation {
  const op = operations[action];
  const hidden = host && installationInputs[action];
  if (!hidden) return op;
  const hosted = {
    ...op,
    fields: op.fields.filter(([key]) => !hidden.includes(key)),
  };
  switch (action) {
    case "provider.set":
      hosted.help = "action.providerSetHostedHelp";
      hosted.build = (data) => ({
        ...data,
        RequiresKey: true,
        CreateOnly: true,
      });
      break;
    case "credential.set":
      hosted.help = "action.credentialSetHostedHelp";
  }
  return hosted;
}

export function helpOf(action: Action) {
  const { help } = operationFor(action);
  return help && t(help);
}

export function canOperate(action: Action, permissions: string[]) {
  if (!supports(action)) return false;
  const required = operations[action].permission || "manage";
  if (!permissions.includes(required)) return false;
  if (["backup.restore", "config.rollback"].includes(action))
    return permissions.includes("manage");
  if (
    ["key.issue", "key.rotate", "key.derive", "key.schedule"].includes(action)
  )
    return permissions.includes("use");
  return true;
}
export function confirmationAction(method: string, params: Values) {
  if (params.Confirmation) return null;
  if (method === "config.preview") return "config.apply";
  return method === "backup.restore" || method === "config.rollback"
    ? method
    : null;
}

export function canAccess(action: Action, directory: Directory) {
  if (!supports(action)) return false;
  if (!directory.Users?.some((user) => user.ID === directory.Actor))
    return false;
  const has = (scopes: Scope[] | undefined, permission: string) =>
    scopes?.some(({ ID }) =>
      directory.Permissions?.[ID]?.includes(permission),
    ) ?? false;
  switch (action) {
    case "session.list":
    case "session.revoke":
    case "oidc.link":
      return true;
    case "hybrid.status":
    case "hybrid.replay":
    case "organization.create":
    case "recover":
      return directory.InstallationOwner === true;
    case "team.create":
      return has(directory.Organizations, "manage");
    case "workspace.create":
      return has(directory.Teams, "manage");
    case "team.transfer":
      return (
        (directory.Teams || []).filter((team) => has([team], "manage_roles"))
          .length >= 2
      );
    default:
      return (
        has(directory.Teams, "manage_roles") ||
        has(directory.Organizations, "manage_roles")
      );
  }
}

export function inputFor(op: Operation, form: FormData): Values {
  const data: Values = {};
  for (const [field, label, type] of op.fields) {
    const raw = form.get(field);
    if (typeof raw !== "string" && raw !== null)
      throw Error(t("form.check", { label: t(label) }));
    const value =
      type === "password" || (op === operations.estimate && field === "Text")
        ? raw
        : raw?.trim();
    if (!value && field.endsWith("?")) continue;
    if (!value) throw Error(t("form.check", { label: t(label) }));
    const key = field.replace(/\?$/, "");
    switch (type) {
      case "date":
        data[key] = new Date(value).toISOString();
        break;
      case "number": {
        const n = Number(value);
        if (!Number.isSafeInteger(n) || n < 0 || (key === "Context" && n === 0))
          throw Error(t("form.enterAWholeNumberFor", { label: t(label) }));
        data[key] = n;
        break;
      }
      case "list": {
        const parts = value.split(",").map((part) => part.trim());
        if (parts.includes(""))
          throw Error(t("form.removeEmptyEntriesIn", { label: t(label) }));
        data[key] = parts;
        break;
      }
      case "json":
        try {
          data[key] = JSON.parse(value);
        } catch {
          throw Error(t("form.checkTheJsonIn", { label: t(label) }));
        }
        break;
      case "check":
        data[key] = true;
        break;
      default:
        data[key] = value;
    }
  }
  return op.build ? op.build(data) : data;
}

// model.set identifies a model by Provider and ID and cannot rename it. The
// prefilled edit form keeps them fixed, because other values create a second
// model that lacks the unchanged values, which changedModel does not send.
export const modelIdentity: readonly string[] = ["Provider", "ID"];

// model.set turns every supplied value into a manual value that a later provider
// sync cannot replace. Send only what the person changed in a prefilled form,
// and clear the manual value of a field that the person emptied.
export function changedModel(
  params: Values,
  initial: Record<string, string>,
  form: FormData,
): Values {
  const changed = { ...params };
  const clear: string[] = [];
  for (const [field, before] of Object.entries(initial)) {
    if (!field.endsWith("?")) continue;
    const key = field.slice(0, -1);
    const value = form.get(field);
    if (typeof value !== "string") continue;
    if (value.trim() === before.trim()) delete changed[key];
    else if (!value.trim()) clear.push(key);
  }
  if (clear.length) changed.Clear = clear;
  return changed;
}

// Some vendors require a documented header that the form does not show. Keep the
// preset's requirement only while the person keeps the preset's endpoint.
export function presetProvider(
  params: Values,
  initial: Record<string, string>,
): Values {
  if (params.BaseURL !== initial.BaseURL) return params;
  return { ...JSON.parse(initial.Connection), ...params };
}

export const secretMask = "••••••";

const secretName =
  /^(password|secret|ref|authorization|ciphertext|credential|hash|digest)$/i;

export function isSecretKey(key: string, oneTime = false) {
  return secretName.test(key) || (!oneTime && /token$/i.test(key));
}

// A secret name hides its whole value. A name that only ends in "token" can also
// be a numeric setting such as BytesPerToken, or a provider or alias that the
// user named, such as "my-token". Under such a name, hide only text and lists.
// JSON.stringify still visits the fields of an object, so secrets in it stay
// hidden.
function isMasked(key: string, item: unknown, oneTime: boolean) {
  if (!isSecretKey(key, oneTime)) return false;
  return (
    secretName.test(key) || typeof item === "string" || Array.isArray(item)
  );
}

export function display(value: unknown, oneTime = false) {
  return JSON.stringify(
    value,
    (key, item) => (isMasked(key, item, oneTime) ? secretMask : item),
    2,
  );
}

// A guard pattern can contain the text that it matches, such as a leaked token,
// so the Policies page and its result dialogs never render patterns, not even in
// the raw JSON. This is for display only: requests keep the stored patterns.
export function maskGuardPatterns<T>(policy: T): T {
  return JSON.parse(
    JSON.stringify(policy, (key, item) =>
      key === "Pattern" ? secretMask : item,
    ),
  ) as T;
}

const sessionKey = "delino.gateway.session";

// The ID only selects an HttpOnly cookie. Bearer sessions stay in memory.
export function rememberSession(
  browser: Pick<Window, "sessionStorage">,
  session: Session | null,
) {
  try {
    if (session?.ID && !session.Token)
      browser.sessionStorage.setItem(sessionKey, session.ID);
    else browser.sessionStorage.removeItem(sessionKey);
  } catch {
    // Storage can be unavailable in a restricted browser context.
  }
}

export function restoreSession(
  browser: Pick<Window, "sessionStorage">,
): Session | null {
  try {
    const ID = browser.sessionStorage.getItem(sessionKey);
    return ID ? { ID } : null;
  } catch {
    return null;
  }
}

const workspaceStateKey = "delinoGatewayWorkspace";

/**
 * Keeps the selected workspace in the current history entry, so that a reload
 * and Back or Forward restore it. The ID stays out of the route and out of tab
 * storage, and other state of the entry stays.
 */
export function rememberWorkspace(
  browser: Pick<Window, "history">,
  ID: string,
) {
  const state = browser.history.state;
  if ((state?.[workspaceStateKey] ?? "") === ID) return;
  browser.history.replaceState({ ...state, [workspaceStateKey]: ID }, "");
}

/** The workspace that the current history entry keeps, or an empty string. */
export function restoreWorkspace(browser: Pick<Window, "history">): string {
  const ID = browser.history.state?.[workspaceStateKey];
  return typeof ID === "string" ? ID : "";
}

export interface Result<T = unknown> {
  id?: string;
  data: T;
}

type ManagementErrorReason = MessageKey | { text: string };

function formatManagementError(reason: ManagementErrorReason, id?: string) {
  const text = typeof reason === "string" ? t(reason) : reason.text;
  return id ? t("form.reasonWithRequestId", { reason: text, id }) : text;
}

export class ManagementError extends Error {
  constructor(
    readonly code: string,
    private readonly reason: ManagementErrorReason,
    private readonly requestId?: string,
    readonly field?: string,
  ) {
    super(formatManagementError(reason, requestId));
  }

  localizedMessage() {
    return formatManagementError(this.reason, this.requestId);
  }
}

type ExpiryListener = (session: Partial<Session>, message: string) => void;
const expiryListeners = new Set<ExpiryListener>();

/**
 * Subscribes to a rejected session. Every request that carries a signed-in
 * session reports an `unauthenticated` answer here, so a request of any page
 * ends the session the same way as the page loader does. A sign-in request
 * carries no session and reports nothing.
 */
export function onSessionExpired(listener: ExpiryListener) {
  expiryListeners.add(listener);
  return () => void expiryListeners.delete(listener);
}

export function friendly(error: unknown) {
  return error instanceof ManagementError
    ? error.localizedMessage()
    : t("form.couldNotVerifyTheResult");
}

export async function execute<T = unknown>(
  session: Partial<Session>,
  action: string,
  input: Values = {},
  signal?: AbortSignal,
): Promise<Result<T>> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "Connect-Protocol-Version": "1",
  };
  const selector = action === "login" ? "login" : session.ID;
  if (host) {
    const token = await host.token();
    if (!token)
      throw new ManagementError("unauthenticated", "form.sessionEnded");
    headers.Authorization = "Bearer " + token;
    if (host.organizationId)
      headers["Delino-Organization-Id"] = host.organizationId;
  } else if (session.Token) headers.Authorization = "Bearer " + session.Token;
  else if (selector) headers["X-Delino-Gateway-Console"] = selector;
  const response = await fetch(
    (host?.origin ?? "") + "/delino.gateway.v1.ManagementService/Execute",
    {
      method: "POST",
      headers,
      body: JSON.stringify({
        action,
        workspace: session.Workspace || "",
        inputJson: JSON.stringify(input),
      }),
      cache: "no-store",
      credentials: headers["X-Delino-Gateway-Console"] ? "same-origin" : "omit",
      redirect: "error",
      signal,
    },
  );
  const body: {
    code?: string;
    requestId?: string;
    details?: {
      debug?: {
        code?: string;
        requestId?: string;
        message?: string;
        field?: string;
      };
    }[];
    resultJson?: string;
  } = await response.json();
  const id =
    response.headers.get("X-Request-ID") ||
    body.requestId ||
    body.details?.[0]?.debug?.requestId;
  if (!response.ok) {
    // The gateway describes an input problem, or a limit of the deployment,
    // with fixed text. Never show the untyped message of the response, because
    // it can repeat private content.
    const problem = body.details?.[0]?.debug;
    const located = problem?.message && {
      text: problem.message + (problem.field ? ` (${problem.field})` : ""),
    };
    const denied = body.code === "permission_denied";
    if (denied && action === "identity.list") host?.onDirectoryFailure?.();
    const expired = body.code === "unauthenticated";
    const fallback: MessageKey =
      body.code === "unavailable"
        ? "form.couldNotVerifyTheResult"
        : "form.requestFailedCheckItsStatus";
    const rateLimited =
      body.code === "resource_exhausted" && problem?.code === "rate_limited";
    const reason: ManagementErrorReason = rateLimited
      ? "form.tooManyPasswordAttempts"
      : denied
        ? located || "form.accessDeniedAskAWorkspace"
        : expired
          ? "form.authenticationFailedCheckYourDetails"
          : body.code === "already_exists" && action === "provider.set"
            ? "form.thatProviderAlreadyExistsChoose"
            : body.code === "already_exists" && action === "model.resolve"
              ? "form.thisPriceChangedAgainReview"
              : body.code === "invalid_argument"
                ? located || "form.checkYourInputAndTry"
                : (body.code === "already_exists" && located) || fallback;
    const error = new ManagementError(
      body.code || "failed",
      reason,
      id,
      body.code === "invalid_argument" && located ? problem?.field : undefined,
    );
    if (expired && (host || session.ID || session.Token)) {
      for (const listener of expiryListeners) listener(session, error.message);
    }
    throw error;
  }
  return { id, data: JSON.parse(body.resultJson || "null") };
}

type PageDefinition = [
  method: string,
  description: MessageKey,
  icon: string,
  buttons?: Action[],
  columns?: string[],
];
const navigation = {
  Overview: [
    "usage.get",
    "page.overviewDescription",
    "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  ],
  Providers: [
    "provider.list",
    "page.providersDescription",
    "M4 4h16v6H4zM4 14h16v6H4zM7 7h1M7 17h1",
    ["mock", "provider.set", "catalog.search", "provider.delete"],
    ["Name", "BaseURL", "Mock", "Local"],
  ],
  "Provider keys": [
    "credential.list",
    "page.providerKeysDescription",
    "M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3",
    ["credential.set", "credential.revoke"],
    ["Name", "Provider", "Status"],
  ],
  Accounts: [
    "account.usage",
    "page.accountsDescription",
    "M3 6h18v13H3zM3 10h18M7 15h4",
    ["account.connect", "pool.list", "pool.set", "pool.delete"],
    ["Key", "Status", "Pools"],
  ],
  Models: [
    "model.list",
    "page.modelsDescription",
    "M3 6l9-4 9 4-9 4zM3 12l9 4 9-4M3 18l9 4 9-4",
    [
      "model.sync",
      "model.status",
      "model.set",
      "model.compare",
      "model.retirements",
      "model.review",
      "model.resolve",
    ],
    ["Provider", "ID", "Context", "InputUSD", "OutputUSD", "Stale"],
  ],
  Usage: [
    "usage.list",
    "page.usageDescription",
    "M3 3v18h18M7 16v-4m5 4V6m5 10V9",
    [
      "usage.get",
      "usage.list",
      "billing.get",
      "billing.set",
      "usage.reconcile",
    ],
    ["At", "Provider", "Account", "Model", "Basis", "MicroUSD"],
  ],
  Aliases: [
    "alias.list",
    "page.aliasesDescription",
    "M3 12h5c4 0 4-7 8-7h5m-3-3 3 3-3 3M8 12c4 0 4 7 8 7h5m-3-3 3 3-3 3",
    ["alias.set", "simulate", "estimate", "alias.delete"],
    ["Name", "Routes"],
  ],
  Policies: [
    "policy.get",
    "page.policiesDescription",
    "M12 2 3 6v6c0 4 4 8 9 10 5-2 9-6 9-10V6zM8 12l3 3 5-6",
    ["policy.get", "policy.set", "cache.invalidate"],
  ],
  "Virtual keys": [
    "key.list",
    "page.virtualKeysDescription",
    "M10 14a6 6 0 1 1 3 3l-4 4H4v-5zM15 8h1",
    [
      "key.issue",
      "key.derive",
      "key.rotate",
      "key.schedule",
      "key.cancel",
      "key.update",
      "key.revoke",
    ],
    ["Name", "ID", "Owner", "ExpiresAt", "RevokedAt"],
  ],
  Requests: [
    "request.list",
    "page.requestsDescription",
    "M2 12h5l3-8 4 16 3-8h5",
    ["request.get", "estimate", "playground", "shadow.compare", "video.cancel"],
    ["ID", "Alias", "Model", "Provider", "Status", "Tokens", "MicroUSD"],
  ],
  "Agent runs": [
    "run.list",
    "page.agentRunsDescription",
    "M9 2h6v6H9zM2 16h6v6H2zM16 16h6v6h-6zM12 8v4M5 16v-4h14v4",
    ["run.start", "run.get", "tool.record", "run.stop", "run.confirm"],
    ["ID", "ParentID", "KeyID", "StartedAt", "StoppedAt"],
  ],
  Health: [
    "status.get",
    "page.healthDescription",
    "M3 19V5m0 14h18M7 15l5-6 4 3 5-7",
    [
      "monitor.get",
      "monitor.configure",
      "monitor.replay",
      "budget.alerts",
      "audit.list",
    ],
  ],
  Access: [
    "identity.list",
    "page.accessDescription",
    "M4 21v-2a6 6 0 0112 0v2M6 7a4 4 0 1 0 8 0 4 4 0 1 0-8 0M17 4a4 4 0 010 7m1 3q4 2 3 7",
    [
      "invite",
      "role.bind",
      "role.remove",
      "organization.create",
      "team.create",
      "workspace.create",
      "team.transfer",
      "service.create",
      "service.revoke",
      "recover",
      "oidc.link",
      "session.list",
      "session.revoke",
      "hybrid.status",
      "hybrid.replay",
    ],
  ],
  Configuration: [
    "config.get",
    "page.configurationDescription",
    "M4 6h5m5 0h6M4 18h6m5 0h5M4 12h11m4 0h1M9 4v4h4V4zM15 10v4h4v-4zM10 16v4h4v-4z",
    [
      "config.preview",
      "config.history",
      "config.rollback",
      "config.import",
      "backup.create",
      "backup.restore",
    ],
  ],
} satisfies Record<string, PageDefinition>;
type SharedPage = keyof typeof navigation;
export type Page = SharedPage | "Installations";
export const pages: Record<SharedPage, PageDefinition> = navigation;

const pageLabels = {
  Overview: "page.overview",
  Providers: "page.providers",
  "Provider keys": "page.providerKeys",
  Accounts: "page.accounts",
  Models: "page.models",
  Usage: "page.usage",
  Aliases: "page.aliases",
  Policies: "page.policies",
  "Virtual keys": "page.virtualKeys",
  Requests: "page.requests",
  "Agent runs": "page.agentRuns",
  Health: "page.health",
  Access: "page.access",
  Configuration: "page.configuration",
  Installations: "page.installations",
} as const satisfies Record<Page, MessageKey>;

/** The name of a page in the selected language. A page keeps its English ID. */
export function pageLabel(page: Page): string {
  return t(pageLabels[page]);
}

// Only a host can manage other installations. The directory request keeps the
// session and workspace list current. The host loads the page content.
const installations: PageDefinition = [
  "identity.list",
  "page.installationsDescription",
  "M4 4h16v6H4zM4 14h16v6H4zM7 7h1M7 17h1",
];

// The actions behind the tabs and forms that a page always shows, in addition
// to its own request. Other buttons check their action on their own.
const pageNeeds: Record<SharedPage, Action[]> = {
  Overview: [],
  Providers: ["catalog.search"],
  "Provider keys": [],
  Accounts: ["pool.list", "provider.list", "catalog.search"],
  Models: ["model.compare", "model.retirements", "model.status"],
  Aliases: ["simulate", "estimate"],
  "Virtual keys": [],
  Policies: ["policy.get"],
  Usage: ["usage.get", "usage.list"],
  Requests: ["request.get", "playground", "estimate", "shadow.compare"],
  "Agent runs": ["run.get"],
  Health: ["monitor.get", "budget.alerts", "audit.list"],
  Access: [],
  Configuration: [
    "config.history",
    "config.preview",
    "config.import",
    "backup.create",
    "backup.restore",
  ],
};

/** The definition of a page, or undefined if this console does not offer it. */
export function pageDefinition(page: Page): PageDefinition | undefined {
  if (page === "Installations") return host && installations;
  const definition = pages[page];
  return !host ||
    (host.actions.has(definition[0]) && pageNeeds[page].every(supports))
    ? definition
    : undefined;
}
