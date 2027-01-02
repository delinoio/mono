// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";
import { type MessageKey, t } from "./i18n";

/** A hosted service that embeds the console and supplies its own sign-in. */
export interface Host {
  organizationId?: string;
  organizationName?: string;
  organizationPath?: string;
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
export let host: Host | undefined;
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
  if (!team) return teamID;
  const name = team.Name || teamID;
  const shared = teams.filter(
    (item) => item.ID !== teamID && (item.Name || item.ID) === name,
  );
  if (shared.length === 0) return name;
  const organizationLabel = (item: Scope) => {
    const organization = directory.Organizations?.find(
      (candidate) => candidate.ID === item.Organization,
    );
    return organization?.Name || item.Organization || item.ID;
  };
  const label = `${name} · ${organizationLabel(team)}`;
  return shared.some((item) => `${name} · ${organizationLabel(item)}` === label)
    ? `${label} · ${teamID}`
    : label;
}

/**
 * The shortest trailing part of a team ID, at least 4 characters, that no
 * other listed team shares. A leading ellipsis marks the omitted prefix.
 */
export function teamIdSuffix(directory: Directory, teamID = "") {
  if (!teamID) return "";
  const otherIDs = (directory.Teams ?? [])
    .map((team) => team.ID)
    .filter((id) => id !== teamID);
  const minimum = Math.min(4, teamID.length);
  for (let length = minimum; length < teamID.length; length += 1) {
    const suffix = teamID.slice(-length);
    if (otherIDs.every((id) => !id.endsWith(suffix))) return `…${suffix}`;
  }
  return teamID;
}

/** Names a target team with enough of its ID to distinguish it from the others. */
export function teamTargetLabel(directory: Directory, teamID = "") {
  const label = teamLabel(directory, teamID);
  if (!teamID || !label || label.includes(teamID)) return label;
  return `${label} · ${teamIdSuffix(directory, teamID)}`;
}

/** The text that HTML renders for a label: NFC, collapsed spaces and trimmed edges. */
function renderedLabel(label: string): string {
  return label.normalize("NFC").replace(/\s+/g, " ").trim();
}

/**
 * The picker label of each workspace. Workspaces whose names render the same,
 * such as the `Default` workspace of every team or names that differ only in
 * whitespace, also name their team, and their ID if the team does not tell
 * them apart. A label that still repeats after its ID is added, such as a
 * workspace or team name that matches it, or a workspace that matches a
 * reserved option label such as the unselected prompt, gets a further
 * disambiguator until every option has its own rendered label.
 */
export function workspaceLabels(
  directory: Directory,
  reservedLabels: readonly string[] = [],
) {
  const workspaces = directory.Workspaces ?? [];
  const count = (values: string[]) =>
    values.reduce(
      (counts, value) => counts.set(value, (counts.get(value) ?? 0) + 1),
      new Map<string, number>(),
    );
  const names = count(workspaces.map((item) => renderedLabel(item.Name)));
  const labeled = workspaces.map((item) => ({
    ID: item.ID,
    label:
      names.get(renderedLabel(item.Name))! > 1
        ? `${item.Name} · ${teamLabel(directory, item.Team)}`
        : item.Name,
    // Whether the label already names the ID, so a further collision does not
    // repeat it after the same separator.
    named: false,
  }));
  for (;;) {
    const labels = count([
      ...labeled.map((item) => renderedLabel(item.label)),
      ...reservedLabels.map(renderedLabel),
    ]);
    const repeated = labeled.filter(
      (item) => labels.get(renderedLabel(item.label))! > 1,
    );
    if (repeated.length === 0) break;
    // Add the ID to each repeated label that does not name it yet, so an
    // existing ID suffix stays when a literal name matches it.
    const plain = repeated.filter((item) => !item.named);
    for (const item of plain.length > 0 ? plain : repeated) {
      item.label += item.named ? ` (${item.ID})` : ` · ${item.ID}`;
      item.named = true;
    }
  }
  return new Map(labeled.map(({ ID, label }) => [ID, label]));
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
/**
 * Builds the input of a routing simulation or cost estimate. A blank model
 * alias previews the workspace default alias through a native request body
 * that omits the model.
 */
export function previewInput({
  Key,
  Model,
  Text,
  Task,
  MaxTokens,
}: Values): Values {
  const key = String(Key ?? "").trim();
  const text = typeof Text === "string" ? Text : "";
  const model = typeof Model === "string" ? Model.trim() : "";
  const task = typeof Task === "string" ? Task.trim() : "";
  const maxTokens = typeof MaxTokens === "number" ? MaxTokens : undefined;
  const input: Values = model
    ? { Key: key, Model: model, Text: text }
    : {
        Key: key,
        Path: "/v1/chat/completions",
        Body: {
          messages: [{ role: "user", content: text }],
          ...(maxTokens && maxTokens > 0 ? { max_tokens: maxTokens } : {}),
        },
      };
  if (task) input.Task = task;
  if (model && maxTokens !== undefined) input.MaxTokens = maxTokens;
  return input;
}

/** A field of an operation form. `max` limits a number field to 0 through `max`. */
export type Field = [
  key: string,
  label: MessageKey,
  kind?: Kind,
  preset?: string,
  max?: number,
];
interface Operation {
  title: MessageKey;
  fields: Field[];
  help?: MessageKey;
  action?: "provider.set";
  permission?: "manage" | "manage_keys" | "use" | "view" | "manage_roles";
  build?: (data: Values) => Values;
  // List fields accept the text [] as an explicit empty list. A blank field
  // still omits the list.
  explicitEmptyLists?: boolean;
}

// Only form definitions can set action names or input paths. User-provided
// JSON is a value, never a property path or a template.
const name: Field = ["Name", "common.name"];
const key: Field = ["KeyID", "field.virtualKeyId"];
const previewFields: Field[] = [
  ["Key", "field.virtualKeyId"],
  ["Model?", "field.modelAlias"],
  ["Text", "common.input", "area"],
  ["Task?", "field.task"],
  ["MaxTokens?", "field.outputTokenCap", "number"],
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
  ["Team?", "field.teamId"],
  ["User?", "field.userId"],
  ["ProviderKey?", "field.providerKeyName"],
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
    explicitEmptyLists: true,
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
    ["Days", "field.daysAhead03650", "number", "30", 3650],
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
    fields: previewFields,
    permission: "use",
    help: "action.simulateHelp",
    build: previewInput,
  },
  estimate: {
    title: "action.estimate",
    fields: previewFields,
    permission: "use",
    help: "action.estimateHelp",
    build: previewInput,
  },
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
    fields: [
      ["Key?", "field.virtualKeyId"],
      ["Customer?", "field.customerId"],
    ],
    permission: "view",
  },
  "policy.set": {
    title: "action.policySet",
    help: "action.policySetHelp",
    fields: [
      ["Key?", "field.virtualKeyId"],
      ["Customer?", "field.customerId"],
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
    explicitEmptyLists: true,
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
    explicitEmptyLists: true,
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
    fields: [name, ["Organization", "field.organizationId"]],
    permission: "manage_roles",
  },
  "workspace.create": {
    title: "action.workspaceCreate",
    fields: [name, ["Team", "field.teamId"]],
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

/** A local input failure that identifies the form field it came from. */
export class FormInputError extends Error {
  constructor(
    message: string,
    readonly field: string,
  ) {
    super(message);
  }
}

// A datetime-local value has no time zone offset. Date resolves a local time
// skipped by a forward clock change to another existing time, so compare the
// local parts with the entered text to identify a time that does not exist.
// When a backward clock change repeats a local hour, keep the offset of the
// field's original instant so an edit keeps the occurrence the operator saw,
// and reject the repeated time when no original offset identifies one.
function parseDateTime(
  value: string,
  reference?: string,
): { time: number; exists: boolean; ambiguous?: boolean } | undefined {
  const time = new Date(value).getTime();
  if (Number.isNaN(time)) return undefined;
  const match =
    /^(\d{4,})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?$/.exec(
      value,
    );
  if (!match) return { time, exists: true };
  const [, year, month, day, hour, minute, second = "0", fraction = "0"] =
    match;
  const milliseconds = Number(fraction.padEnd(3, "0").slice(0, 3));
  const localParts = (instant: number) => {
    const date = new Date(instant);
    return [
      date.getFullYear(),
      date.getMonth() + 1,
      date.getDate(),
      date.getHours(),
      date.getMinutes(),
      date.getSeconds(),
      date.getMilliseconds(),
    ];
  };
  const target = [
    Number(year),
    Number(month),
    Number(day),
    Number(hour),
    Number(minute),
    Number(second),
    milliseconds,
  ];
  const same = (parts: number[]) =>
    parts.every((part, index) => part === target[index]);
  if (!same(localParts(time))) return { time, exists: false };
  const offset = new Date(time).getTimezoneOffset();
  const offsets = new Set([
    new Date(time - 86_400_000).getTimezoneOffset(),
    offset,
    new Date(time + 86_400_000).getTimezoneOffset(),
  ]);
  const candidates = new Set<number>();
  for (const each of offsets) {
    const candidate = time + (each - offset) * 60_000;
    if (
      same(localParts(candidate)) &&
      new Date(candidate).getTimezoneOffset() === each
    )
      candidates.add(candidate);
  }
  if (candidates.size <= 1) return { time, exists: true };
  if (reference) {
    const referenceTime = Date.parse(reference);
    if (!Number.isNaN(referenceTime)) {
      const wanted = new Date(referenceTime).getTimezoneOffset();
      const candidate = time + (wanted - offset) * 60_000;
      if (
        candidates.has(candidate) &&
        new Date(candidate).getTimezoneOffset() === wanted
      )
        return { time: candidate, exists: true };
    }
  }
  return { time, exists: true, ambiguous: true };
}

export function inputFor(
  op: Operation,
  form: FormData,
  initial?: Record<string, string>,
  dateReferences?: Record<string, string>,
): Values {
  const data: Values = {};
  for (const [field, label, type, , max] of op.fields) {
    const raw = form.get(field);
    if (typeof raw !== "string" && raw !== null)
      throw new FormInputError(t("form.check", { label: t(label) }), field);
    const value =
      type === "password" || (op === operations.estimate && field === "Text")
        ? raw
        : raw?.trim();
    if (!value && field.endsWith("?")) continue;
    // A prefilled optional field that keeps its text is not sent, so an
    // unchanged comma-separated list is not parsed even when a stored item
    // contains a comma.
    if (
      initial &&
      field.endsWith("?") &&
      typeof value === "string" &&
      value === initial[field]?.trim()
    )
      continue;
    if (!value)
      throw new FormInputError(t("form.check", { label: t(label) }), field);
    const key = field.replace(/\?$/, "");
    switch (type) {
      case "date": {
        const parsed = parseDateTime(value, dateReferences?.[field]);
        if (!parsed)
          throw new FormInputError(t("form.check", { label: t(label) }), field);
        if (!parsed.exists)
          throw new FormInputError(
            t("form.nonexistentLocalTime", { label: t(label) }),
            field,
          );
        if (parsed.ambiguous)
          throw new FormInputError(
            t("form.ambiguousLocalTime", { label: t(label) }),
            field,
          );
        data[key] = new Date(parsed.time).toISOString();
        break;
      }
      case "number": {
        const n = Number(value);
        if (!Number.isSafeInteger(n) || n < 0 || (key === "Context" && n === 0))
          throw new FormInputError(
            t("form.enterAWholeNumberFor", { label: t(label) }),
            field,
          );
        if (max !== undefined && n > max)
          throw new FormInputError(
            t("form.enterAWholeNumberInRange", { label: t(label), max }),
            field,
          );
        data[key] = n;
        break;
      }
      case "list": {
        if (op.explicitEmptyLists && value === "[]") {
          data[key] = [];
          break;
        }
        const parts = value.split(",").map((part) => part.trim());
        if (parts.includes(""))
          throw new FormInputError(
            t("form.removeEmptyEntriesIn", { label: t(label) }),
            field,
          );
        data[key] = parts;
        break;
      }
      case "json":
        try {
          data[key] = JSON.parse(value);
        } catch {
          throw new FormInputError(
            t("form.checkTheJsonIn", { label: t(label) }),
            field,
          );
        }
        break;
      case "check":
        data[key] = true;
        break;
      default:
        data[key] = value;
    }
  }
  if (op === operations["model.set"] && data.Replacement === data.ID)
    throw new FormInputError(
      t("form.replacementMustBeDifferentModel"),
      "Replacement?",
    );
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

type JsonReplacer = (key: string, value: unknown) => unknown;

const maxSafeInteger = BigInt(Number.MAX_SAFE_INTEGER);
const minSafeInteger = -maxSafeInteger;

/**
 * Parses JSON and keeps integers outside the JavaScript safe range as BigInt,
 * so that a 64-bit value from the gateway reaches the console without rounding.
 */
function parseExactJson(text: string): unknown {
  let at = 0;
  const invalid = (): never => {
    throw new SyntaxError("Invalid JSON");
  };
  const skipSpace = () => {
    while (at < text.length) {
      const char = text[at];
      if (char === " " || char === "\t" || char === "\n" || char === "\r") at++;
      else break;
    }
  };
  const parseString = (): string => {
    if (text[at] !== '"') return invalid();
    const start = at;
    at++;
    while (at < text.length) {
      const char = text[at];
      if (char === "\\") {
        at += 2;
        continue;
      }
      if (char === '"') {
        at++;
        return JSON.parse(text.slice(start, at)) as string;
      }
      if (char !== undefined && char < " ") invalid();
      at++;
    }
    return invalid();
  };
  const numberPattern = /-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/y;
  const parseNumber = (): number | bigint => {
    numberPattern.lastIndex = at;
    const match = numberPattern.exec(text);
    if (!match) return invalid();
    at = numberPattern.lastIndex;
    const token = match[0];
    if (!token.includes(".") && !token.includes("e") && !token.includes("E")) {
      const exact = BigInt(token);
      if (exact > maxSafeInteger || exact < minSafeInteger) return exact;
    }
    return Number(token);
  };
  const parseArray = (): unknown[] => {
    at++;
    skipSpace();
    const items: unknown[] = [];
    if (text[at] === "]") {
      at++;
      return items;
    }
    for (;;) {
      items.push(parseValue());
      skipSpace();
      if (text[at] === ",") {
        at++;
        skipSpace();
        continue;
      }
      if (text[at] === "]") {
        at++;
        return items;
      }
      return invalid();
    }
  };
  const parseObject = (): Record<string, unknown> => {
    at++;
    skipSpace();
    const record: Record<string, unknown> = {};
    if (text[at] === "}") {
      at++;
      return record;
    }
    for (;;) {
      const key = parseString();
      skipSpace();
      if (text[at] !== ":") invalid();
      at++;
      skipSpace();
      const item = parseValue();
      Object.defineProperty(record, key, {
        value: item,
        enumerable: true,
        configurable: true,
        writable: true,
      });
      skipSpace();
      if (text[at] === ",") {
        at++;
        skipSpace();
        continue;
      }
      if (text[at] === "}") {
        at++;
        return record;
      }
      return invalid();
    }
  };
  const parseValue = (): unknown => {
    skipSpace();
    const char = text[at];
    if (char === "{") return parseObject();
    if (char === "[") return parseArray();
    if (char === '"') return parseString();
    if (char === "t" && text.startsWith("true", at)) {
      at += 4;
      return true;
    }
    if (char === "f" && text.startsWith("false", at)) {
      at += 5;
      return false;
    }
    if (char === "n" && text.startsWith("null", at)) {
      at += 4;
      return null;
    }
    return parseNumber();
  };
  const value = parseValue();
  skipSpace();
  if (at !== text.length) invalid();
  return value;
}

/**
 * Serializes JSON and writes BigInt values as exact integer numbers, so that a
 * replacement keeps the 64-bit fields of the stored policy unchanged.
 */
export function stringifyExactJson(
  value: unknown,
  replacer?: JsonReplacer,
  space?: number,
): string | undefined {
  const gap =
    typeof space === "number" && space > 0
      ? " ".repeat(Math.min(10, Math.floor(space)))
      : "";
  const stack: object[] = [];
  const serialize = (key: string, holder: object): string | undefined => {
    let item = (holder as Record<string, unknown>)[key];
    if (item !== null && item !== undefined) {
      const json = item as { toJSON?: (key: string) => unknown };
      if (typeof item === "object" && typeof json.toJSON === "function")
        item = json.toJSON(key);
    }
    if (replacer) item = replacer(key, item);
    switch (typeof item) {
      case "bigint":
        return item.toString();
      case "number":
        return Number.isFinite(item) ? String(item) : "null";
      case "boolean":
        return item ? "true" : "false";
      case "string":
        return JSON.stringify(item);
      case "undefined":
      case "function":
      case "symbol":
        return undefined;
      case "object": {
        if (item === null) return "null";
        if (stack.includes(item))
          throw new TypeError("Converting circular structure to JSON");
        stack.push(item);
        const stepback = gap ? "\n" + gap.repeat(stack.length - 1) : "";
        const indent = gap ? "\n" + gap.repeat(stack.length) : "";
        let text: string;
        if (Array.isArray(item)) {
          const parts: string[] = [];
          for (let i = 0; i < item.length; i++)
            parts.push(serialize(String(i), item) ?? "null");
          text =
            parts.length === 0
              ? "[]"
              : `[${indent}${parts.join("," + indent)}${stepback}]`;
        } else {
          const parts: string[] = [];
          const record = item as Record<string, unknown>;
          for (const name of Object.keys(record)) {
            const part = serialize(name, record);
            if (part !== undefined)
              parts.push(`${JSON.stringify(name)}:${gap ? " " : ""}${part}`);
          }
          text =
            parts.length === 0
              ? "{}"
              : `{${indent}${parts.join("," + indent)}${stepback}}`;
        }
        stack.pop();
        return text;
      }
    }
    return undefined;
  };
  return serialize("", { "": value });
}

export function display(value: unknown, oneTime = false): string {
  return stringifyExactJson(
    value,
    (key, item) => (isMasked(key, item, oneTime) ? secretMask : item),
    2,
  ) as string;
}

// A guard pattern can contain the text that it matches, such as a leaked token,
// so the Policies page and its result dialogs never render patterns, not even in
// the raw JSON. This is for display only: requests keep the stored patterns.
export function maskGuardPatterns<T>(policy: T): T {
  if (Array.isArray(policy)) return policy.map(maskGuardPatterns) as T;
  if (policy && typeof policy === "object") {
    const masked: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(policy as Values))
      Object.defineProperty(masked, key, {
        value: key === "Pattern" ? secretMask : maskGuardPatterns(item),
        enumerable: true,
        configurable: true,
        writable: true,
      });
    return masked as T;
  }
  return policy;
}

function maskSecrets<T>(value: T, oneTime: boolean): T {
  if (Array.isArray(value))
    return value.map((item) => maskSecrets(item, oneTime)) as T;
  if (value && typeof value === "object") {
    const masked: Record<string, unknown> = {};
    for (const [key, item] of Object.entries(value as Values))
      Object.defineProperty(masked, key, {
        value: isMasked(key, item, oneTime)
          ? secretMask
          : maskSecrets(item, oneTime),
        enumerable: true,
        configurable: true,
        writable: true,
      });
    return masked as T;
  }
  return value;
}

/** A copy with masked fields replaced, keeping exact integer types. */
export function redactValue<T>(value: T): T {
  return maskSecrets(value, false);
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
const workspaceLostKey = "delinoGatewayWorkspaceLost";

/**
 * Keeps the selected workspace in the current history entry, so that a reload
 * and Back or Forward restore it. The ID stays out of the route and out of tab
 * storage, and other state of the entry stays. An empty ID clears the selection
 * and the lost-selection state.
 */
export function rememberWorkspace(
  browser: Pick<Window, "history">,
  ID: string,
) {
  const state = browser.history.state;
  if (
    (state?.[workspaceStateKey] ?? "") === ID &&
    state?.[workspaceLostKey] !== true
  )
    return;
  const next: Record<string, unknown> = {
    ...state,
    [workspaceStateKey]: ID,
  };
  delete next[workspaceLostKey];
  browser.history.replaceState(next, "");
}

/**
 * Keeps the lost-selection state in the current history entry. A reload or
 * history navigation then waits for an explicit choice instead of selecting the
 * sign-in workspace or the first listed one.
 */
export function rememberLostWorkspace(browser: Pick<Window, "history">) {
  const state = browser.history.state;
  if (
    state?.[workspaceLostKey] === true &&
    state?.[workspaceStateKey] === undefined
  )
    return;
  const next: Record<string, unknown> = {
    ...state,
    [workspaceLostKey]: true,
  };
  delete next[workspaceStateKey];
  browser.history.replaceState(next, "");
}

export interface RestoredWorkspace {
  /** The selected workspace ID, or an empty string when none is stored. */
  ID: string;
  /** The selected workspace disappeared and the person must choose again. */
  lost: boolean;
}

/** The workspace selection state that the current history entry keeps. */
export function restoreWorkspace(
  browser: Pick<Window, "history">,
): RestoredWorkspace {
  const state = browser.history.state;
  const ID = state?.[workspaceStateKey];
  return {
    ID: typeof ID === "string" ? ID : "",
    lost: state?.[workspaceLostKey] === true,
  };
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
    readonly requestId?: string,
    readonly field?: string,
  ) {
    super(formatManagementError(reason, requestId));
  }

  localizedMessage() {
    return formatManagementError(this.reason, this.requestId);
  }

  get resultUnverified() {
    return this.reason === "form.couldNotVerifyTheResult";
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
        inputJson: stringifyExactJson(input) ?? "null",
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
  } = {};
  let parsed = false;
  try {
    const payload: unknown = await response.json();
    if (payload && typeof payload === "object") {
      Object.assign(body, payload);
      parsed = true;
    }
  } catch {
    // A failure without a JSON body keeps the header request ID below.
  }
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
      !parsed || body.code === "unavailable" || response.status === 503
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
            ? located || "form.thatProviderAlreadyExistsChoose"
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
  if (!parsed) {
    throw new ManagementError("failed", "form.couldNotVerifyTheResult", id);
  }
  const text = body.resultJson || "null";
  // policy.set replaces the whole record, so preserve 64-bit limits that the
  // form does not edit instead of rounding them through a JavaScript number.
  const exact = action === "policy.get" || action === "policy.set";
  try {
    return { id, data: exact ? parseExactJson(text) : JSON.parse(text) };
  } catch {
    throw new ManagementError("failed", "form.couldNotVerifyTheResult", id);
  }
}
