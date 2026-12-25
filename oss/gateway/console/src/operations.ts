// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from "react";

/** A hosted service that embeds the console and supplies its own sign-in. */
export interface Host {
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
  /** The Installations page. The value changes on each refresh. */
  installations: (refreshed: unknown) => ReactNode;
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
export type Field = [key: string, label: string, kind?: Kind, preset?: string];
interface Operation {
  title: string;
  fields: Field[];
  help?: string;
  action?: "provider.set";
  permission?: "manage" | "manage_keys" | "use" | "view" | "manage_roles";
  build?: (data: Values) => Values;
}

// Only form definitions can set action names or input paths. User-provided
// JSON is a value, never a property path or a template.
const name: Field = ["Name", "Name"];
const key: Field = ["KeyID", "Virtual key ID"];
const model: Field[] = [
  ["Key", "Virtual key ID"],
  ["Model", "Model alias"],
  ["Text", "Input", "area"],
];
const limits: Field[] = [
  ["Requests?", "Request cap", "number"],
  ["Tokens?", "Token cap", "number"],
  ["MicroUSD?", "Budget in micro-USD", "number"],
];
const grants: Field[] = [
  ["Models?", "Models, comma-separated", "list"],
  ["Providers?", "Providers, comma-separated", "list"],
];
const role: Field[] = [
  ["Scope", "Team or organization ID"],
  ["Role", "Role", ["viewer", "member", "admin", "owner"]],
];
const overlap: Field = ["OverlapSeconds?", "Overlap in seconds", "number"];
const run: Field = ["RunID", "Run ID"];
const route: Field[] = [
  ["Provider", "Provider name"],
  ["Key?", "Provider key name"],
  ["Model", "Upstream model"],
  ["Context", "Context limit in tokens", "number", "8192"],
  ["Features?", "Features, comma-separated", "list"],
  ["InputUSD?", "Input USD per token"],
  ["OutputUSD?", "Output USD per token"],
  ["Free?", "This model is free", "check"],
];
const provider: Field = ["Provider", "Provider name"];
const period: Field[] = [
  ["From?", "From", "date"],
  ["To?", "Until (exclusive)", "date"],
];
const statement: Field[] = [
  ["Account", "Account as shown in usage records"],
  ["Provider?", "Provider name"],
  ["From", "From", "date"],
  ["To", "Until (exclusive)", "date"],
  ["Currency", "Currency", ["USD"]],
];
const usage: Field[] = [
  ...period,
  ["Provider?", "Provider name"],
  ["Account?", "Account"],
  ["Key?", "Virtual key ID"],
  ["Customer?", "Customer ID"],
  ["Model?", "Model"],
  ["Alias?", "Alias"],
  ["Run?", "Run ID"],
  ["Tags?", "Cost tags (JSON object)", "json"],
];
function confirmed(
  title: string,
  fields: Field[],
  confirmation: string,
  permission: Operation["permission"] = "manage",
): Operation {
  return {
    title,
    permission,
    fields: [...fields, ["Confirm", confirmation, "check"]],
    build: ({ Confirm, ...data }) => data,
  };
}
function read(title: string, fields: Field[] = []): Operation {
  return { title, permission: "view", fields };
}

const definitions = {
  "provider.delete": confirmed(
    "Delete provider",
    [name],
    "Remove this provider",
    "manage_keys",
  ),
  "credential.revoke": confirmed(
    "Revoke provider key",
    [name],
    "Revoke the key and remove its routes",
    "manage_keys",
  ),
  "account.connect": {
    title: "Connect account",
    permission: "manage_keys",
    // The dialog has its own form, because the inputs depend on the service.
    fields: [],
  },
  "pool.list": read("Account pools"),
  "pool.set": { title: "Edit pool", permission: "manage_keys", fields: [] },
  "pool.delete": confirmed(
    "Delete pool",
    [name],
    "Remove this pool and keep its accounts",
    "manage_keys",
  ),
  "alias.delete": confirmed(
    "Delete alias",
    [name],
    "Remove this alias from the workspace",
  ),
  "key.cancel": confirmed(
    "Cancel rotation",
    [key],
    "Cancel the pending replacement",
  ),
  "key.update": {
    title: "Change key limits",
    fields: [key, ["ExpiresAt?", "Expiration", "date"], ...grants, ...limits],
    help: "Blank fields keep the current value. Zero removes a numeric cap.",
  },
  "cache.invalidate": confirmed(
    "Clear cache",
    [],
    "Discard all cached workspace results",
  ),
  "audit.list": { title: "Audit log", fields: [] },
  "model.sync": {
    title: "Sync models",
    permission: "manage_keys",
    fields: [provider, ["Key?", "Provider key name"]],
  },
  "model.status": read("Sync status", [provider]),
  "model.compare": read("Compare models", [
    ["Models", "Models (JSON array of Provider and ID pairs)", "json"],
  ]),
  "model.retirements": read("Upcoming retirements", [
    ["Days", "Days ahead (0–3650)", "number", "30"],
    ["Provider?", "Provider name"],
  ]),
  "model.review": read("Price changes to review", [
    ["Provider?", "Provider name"],
    ["All?", "Include kept prices", "check"],
  ]),
  "model.resolve": {
    title: "Decide a price change",
    fields: [
      provider,
      ["ID", "Upstream model ID"],
      ["Proposal", "Proposal ID"],
      ["Decision", "Decision", ["accept", "keep"]],
    ],
  },
  "model.set": {
    title: "Update model",
    fields: [
      provider,
      ["ID", "Upstream model ID"],
      ["InputUSD?", "Input USD per token"],
      ["OutputUSD?", "Output USD per token"],
      ["Context?", "Context limit", "number"],
      ["Features?", "Features, comma-separated", "list"],
      ["RetiresAt?", "Retirement", "date"],
      ["Replacement?", "Recommended replacement"],
    ],
  },
  "usage.get": read("Group usage", [
    ["GroupBy?", "Group by (for example, model or tag:project)"],
    ...usage,
  ]),
  "usage.list": read("Filter usage", usage),
  "billing.get": read("Compare statement", statement),
  "billing.set": confirmed(
    "Enter statement",
    [...statement, ["MicroUSD", "Statement amount in micro-USD", "number"]],
    "Save this amount for the selected period",
  ),
  "usage.reconcile": confirmed(
    "Settle a request",
    [
      ["ID", "Request ID"],
      ["ChargeUSD", "Verified charge in USD"],
      ["Input?", "Input tokens", "number"],
      ["Output?", "Output tokens", "number"],
    ],
    "I verified the final charge with the provider",
  ),
  "budget.alerts": read("Budget alerts"),
  "shadow.compare": read("Compare shadow traffic", period),
  "video.cancel": confirmed(
    "Request video cancellation",
    [
      ["ID", "Proxy video ID"],
      ["Key", "Virtual key ID"],
      ["RunID?", "Run ID"],
    ],
    "I understand that cancellation is unconfirmed and charges may apply",
  ),
  "tool.record": {
    title: "Report tool call",
    permission: "use",
    fields: [
      run,
      ["RequestID", "Request ID"],
      ["CallID", "Call ID"],
      name,
      ["Outcome", "Outcome", ["success", "failed", "blocked"]],
      ["DurationMS", "Duration in milliseconds", "number"],
      ["Rule?", "Rule (required if blocked)"],
    ],
  },
  "run.confirm": confirmed(
    "Confirm termination",
    [run],
    "I verified that the external runtime stopped",
  ),
  "monitor.configure": confirmed(
    "Replace monitoring rules",
    [
      ["Rules", "Alert rules (JSON array)", "json"],
      ["Publish", "Public status fields (JSON array)", "json"],
    ],
    "Replace alerts and public status settings",
  ),
  "monitor.replay": confirmed(
    "Retry webhook",
    [["ID", "Held event ID"]],
    "Resend with the original event ID",
  ),
  "hybrid.status": { title: "Hybrid status", fields: [] },
  "hybrid.replay": confirmed(
    "Retry Hybrid delivery",
    [["ID", "Held event ID"]],
    "Resend with the original event ID",
  ),
  "config.history": read("Revision history"),
  "config.rollback": {
    title: "Preview rollback",
    permission: "manage_keys",
    fields: [["Version", "Revision number", "number"]],
  },
  "config.import": {
    title: "Inspect LiteLLM import",
    help: "Remove embedded secrets first. Review conflicts and use Preview YAML to check the corrected workspace configuration.",
    fields: [["YAML", "LiteLLM configuration", "area"]],
  },
  mock: {
    permission: "manage_keys",
    title: "Add mock provider",
    action: "provider.set",
    fields: [
      name,
      [
        "Steps?",
        "Scripted steps (JSON array)",
        "json",
        '[{"Status":200,"Body":"{\\"choices\\":[{\\"message\\":{\\"role\\":\\"assistant\\",\\"content\\":\\"Hello!\\"}}]}"}]',
      ],
    ],
    build: (data) => ({ ...data, Mock: true, CreateOnly: true }),
  },
  "provider.set": {
    permission: "manage_keys",
    title: "Add provider",
    help: "Choose a new name. To replace an existing provider, use the CLI with the full configuration.",
    build: (data) => ({ ...data, CreateOnly: true }),
    fields: [
      name,
      ["BaseURL", "Base URL", "url"],
      ["Local?", "Self-hosted provider", "check"],
      ["RequiresKey?", "Require a provider key", "check"],
      ["Operations?", "Allowed API paths, comma-separated", "list"],
    ],
  },
  "provider.list": read("Providers"),
  "catalog.search": {
    title: "Find presets",
    fields: [["Query?", "Search provider names"]],
    permission: "view",
  },
  "credential.set": {
    title: "Save provider key",
    permission: "manage_keys",
    fields: [
      ["Provider", "Provider name"],
      name,
      ["Secret?", "New secret", "password"],
      ["Ref?", "Secret reference"],
      ["Account?", "Upstream account"],
      ["QuotaGroup?", "Shared quota group"],
      ["Users?", "Allowed user IDs, comma-separated", "list"],
      ["Keys?", "Allowed virtual key IDs, comma-separated", "list"],
      ["Models?", "Allowed models, comma-separated", "list"],
    ],
    help: "Enter either a new secret or a registered reference. Use the same name to rotate a key.",
    build: (data) => {
      if (Boolean(data.Secret) === Boolean(data.Ref))
        throw Error("Provide exactly one credential source.");
      return data;
    },
  },
  "alias.set": {
    title: "Bind alias",
    fields: [
      name,
      ...route,
      ["Fallbacks?", "Additional routes (JSON array)", "json"],
    ],
    build: ({ Name, Fallbacks = [], ...primary }) => {
      if (!Array.isArray(Fallbacks))
        throw Error("Enter fallbacks as a JSON array.");
      return { Name, Routes: [primary, ...Fallbacks] };
    },
  },
  simulate: {
    title: "Simulate routing",
    fields: model,
    permission: "use",
    help: "Inspect route selection without sending an inference request.",
  },
  estimate: { title: "Estimate cost", fields: model, permission: "use" },
  playground: {
    title: "Compare models",
    fields: [
      ["Token", "Virtual API key", "password"],
      ["Models", "Model aliases, comma-separated", "list"],
      ["Text", "Input", "area"],
      ["Confirm", "I authorize these calls and charges", "check"],
    ],
    permission: "use",
    help: "Each selected model receives this input. Real calls incur charges.",
  },
  "policy.get": {
    title: "Inspect policy",
    fields: [["Key?", "Virtual key ID"]],
    permission: "view",
  },
  "policy.set": {
    title: "Replace policy",
    help: "Leave the key blank to change the workspace policy. Review existing settings before replacing them.",
    fields: [
      ["Key?", "Virtual key ID"],
      [
        "Limits",
        "Limits (JSON)",
        "json",
        '{"Budget":1000000,"RPM":60,"Concurrency":5}',
      ],
      ["Access", "Access rules (JSON)", "json", "{}"],
      ["Guard", "Content and tool rules (JSON)", "json", "{}"],
      ["Confirm", "Replace the selected policy", "check"],
    ],
    build: ({ Confirm, ...data }) => data,
  },
  "key.issue": {
    title: "Issue virtual key",
    fields: [
      name,
      ["Owner?", "Service account ID"],
      ["ExpiresAt?", "Expiration", "date"],
      ...grants,
      ...limits,
    ],
  },
  "key.derive": {
    title: "Issue ephemeral key",
    fields: [
      key,
      name,
      ["RunID?", "Run ID"],
      ["ExpiresAt", "Expiration", "date"],
      ...grants,
      ...limits,
    ],
  },
  "key.rotate": {
    title: "Rotate key",
    fields: [key, overlap],
    help: "Without overlap, existing clients lose access immediately.",
  },
  "key.schedule": {
    title: "Schedule rotation",
    fields: [
      key,
      ["At", "Rotation time", "date"],
      ["Destination", "Registered secret destination"],
      overlap,
    ],
  },
  "key.revoke": {
    title: "Revoke key",
    fields: [
      key,
      ["VersionID?", "Version ID"],
      ["Confirm", "Revoke access immediately", "check"],
    ],
    help: "Leave the version blank to revoke all versions and child keys.",
    build: ({ Confirm, ...data }) => data,
  },
  "request.get": {
    title: "Find request",
    fields: [["ID", "Request ID"]],
    permission: "view",
  },
  "run.start": {
    title: "Start run",
    fields: [
      key,
      ["ParentID?", "Parent run ID"],
      ["Runtime?", "Runtime ID"],
      ...limits,
    ],
    permission: "use",
  },
  "run.get": { title: "Inspect run", fields: [run], permission: "view" },
  "run.stop": {
    title: "Stop run",
    fields: [run],
    help: "Blocks new calls in this run and its descendants. The runtime must confirm termination separately.",
  },
  "organization.create": {
    title: "Create organization",
    fields: [name],
    permission: "manage_roles",
  },
  "team.create": {
    title: "Create team",
    fields: [name, ["Organization", "Organization ID"]],
    permission: "manage_roles",
  },
  "workspace.create": {
    title: "Create workspace",
    fields: [name, ["Team", "Team ID"]],
    permission: "manage_roles",
  },
  invite: {
    title: "Invite user",
    fields: [["Email", "Email", "email"], ...role],
    permission: "manage_roles",
  },
  "role.bind": {
    title: "Assign role",
    fields: [["User", "User ID"], ...role],
    permission: "manage_roles",
  },
  "role.remove": {
    title: "Remove role",
    fields: [
      ["User", "User ID"],
      ["Scope", "Team or organization ID"],
    ],
    permission: "manage_roles",
  },
  recover: {
    title: "Create recovery token",
    fields: [["User", "User ID"]],
    permission: "manage_roles",
  },
  "service.create": {
    title: "Create service account",
    fields: [
      name,
      ...role,
      ["Permissions", "Permissions, comma-separated", "list", "view"],
    ],
    permission: "manage_roles",
    help: "Choose permissions granted to this role from view, use, manage and manage_keys. Your account owns this service.",
  },
  "service.revoke": {
    title: "Revoke service account",
    fields: [["ID", "Service account ID"]],
    permission: "manage_roles",
  },
  "team.transfer": {
    title: "Transfer member",
    fields: [
      ["User", "User ID"],
      ["Team", "Destination team ID"],
      ["Scope", "Source team ID"],
      role[1],
    ],
    permission: "manage_roles",
  },
  "oidc.link": {
    title: "Link OIDC",
    fields: [["Token", "ID token", "password"]],
    permission: "view",
  },
  "monitor.get": {
    title: "Monitoring details",
    fields: [],
    permission: "view",
  },
  "session.list": { title: "My sessions", fields: [], permission: "view" },
  "session.revoke": {
    title: "Revoke session",
    fields: [["ID", "Session ID"]],
    permission: "view",
  },
  "config.preview": {
    title: "Preview YAML",
    fields: [["YAML", "Configuration", "area"]],
    help: "Use references for credentials. Check the diff before applying changes.",
  },
  "backup.create": {
    permission: "manage_keys",
    title: "Create backup",
    fields: [["Password", "Backup password", "password"]],
  },
  "backup.restore": {
    permission: "manage_keys",
    title: "Preview restore",
    fields: [
      ["Password", "Backup password", "password"],
      ["Archive", "Encrypted archive", "area"],
      ["SourceWorkspace?", "Source workspace ID for an empty destination"],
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
      hosted.help =
        "Choose a new name and an HTTPS address that this service approves. Every provider needs a provider key.";
      hosted.build = (data) => ({
        ...data,
        RequiresKey: true,
        CreateOnly: true,
      });
      break;
    case "credential.set":
      hosted.help = "Use the same name to rotate a key.";
  }
  return hosted;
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
      throw Error("Check " + label + ".");
    const value = type === "password" ? raw : raw?.trim();
    if (!value && field.endsWith("?")) continue;
    if (!value) throw Error("Check " + label + ".");
    const key = field.replace(/\?$/, "");
    switch (type) {
      case "date":
        data[key] = new Date(value).toISOString();
        break;
      case "number": {
        const n = Number(value);
        if (!Number.isSafeInteger(n) || n < 0)
          throw Error("Enter a whole number for " + label + ".");
        data[key] = n;
        break;
      }
      case "list": {
        const parts = value.split(",").map((part) => part.trim());
        if (parts.includes(""))
          throw Error("Remove empty entries in " + label + ".");
        data[key] = parts;
        break;
      }
      case "json":
        try {
          data[key] = JSON.parse(value);
        } catch {
          throw Error("Check the JSON in " + label + ".");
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

export function isSecretKey(key: string, oneTime = false) {
  return (
    /^(password|secret|ref|authorization|ciphertext|credential|hash|digest)$/i.test(
      key,
    ) ||
    (!oneTime && /token$/i.test(key))
  );
}

export function display(value: unknown, oneTime = false) {
  return JSON.stringify(
    value,
    (key, item) => (isSecretKey(key, oneTime) ? secretMask : item),
    2,
  );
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

export interface Result<T = unknown> {
  id?: string;
  data: T;
}

export class ManagementError extends Error {
  readonly code: string;
  constructor(code: string, message: string) {
    super(message);
    this.code = code;
  }
}

export function friendly(error: unknown) {
  return error instanceof ManagementError
    ? error.message
    : "Could not verify the result. Check your connection and the current state before retrying.";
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
      throw new ManagementError(
        "unauthenticated",
        "Your session ended. Sign in again.",
      );
    headers.Authorization = "Bearer " + token;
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
      debug?: { requestId?: string; message?: string; field?: string };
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
    const located =
      problem?.message &&
      problem.message + (problem.field ? ` (${problem.field})` : "");
    const denied = body.code === "permission_denied";
    const expired = body.code === "unauthenticated";
    const reason = denied
      ? located || "Access denied. Ask a workspace owner for permission."
      : expired
        ? "Authentication failed. Check your details and sign in again."
        : body.code === "already_exists" && action === "provider.set"
          ? "That provider already exists. Choose a new name."
          : body.code === "already_exists" && action === "model.resolve"
            ? "This price changed again. Review the new proposal before you decide."
            : body.code === "invalid_argument"
              ? located || "Check your input and try again."
              : (body.code === "already_exists" && located) ||
                "Request failed. Check its status before retrying.";
    throw new ManagementError(
      body.code || "failed",
      reason + (id ? " Request ID " + id : ""),
    );
  }
  return { id, data: JSON.parse(body.resultJson || "null") };
}

type PageDefinition = [
  method: string,
  description: string,
  icon: string,
  buttons?: Action[],
  columns?: string[],
];
const navigation = {
  Overview: [
    "usage.get",
    "Workspace totals and setup",
    "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  ],
  Providers: [
    "provider.list",
    "Choose a mock provider for testing or connect a real endpoint.",
    "M4 4h16v6H4zM4 14h16v6H4zM7 7h1M7 17h1",
    ["mock", "provider.set", "catalog.search", "provider.delete"],
    ["Name", "BaseURL", "Mock", "Local"],
  ],
  "Provider keys": [
    "credential.list",
    "Register upstream credentials separately from client access.",
    "M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3",
    ["credential.set", "credential.revoke"],
    ["Name", "Provider", "Status"],
  ],
  Accounts: [
    "account.usage",
    "Pool your own subscriptions and see what is left in each one.",
    "M3 6h18v13H3zM3 10h18M7 15h4",
    ["account.connect", "pool.list", "pool.set", "pool.delete"],
    ["Key", "Status", "Pools"],
  ],
  Models: [
    "model.list",
    "Check model prices, capabilities and retirement dates.",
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
    "Review charges and reconcile provider statements. Times use your local time zone.",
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
    "Change models and fallbacks without changing the name clients send.",
    "M3 12h5c4 0 4-7 8-7h5m-3-3 3 3-3 3M8 12c4 0 4 7 8 7h5m-3-3 3 3-3 3",
    ["alias.set", "simulate", "estimate", "alias.delete"],
    ["Name", "Routes"],
  ],
  Policies: [
    "policy.get",
    "Check workspace and key restrictions before granting access.",
    "M12 2 3 6v6c0 4 4 8 9 10 5-2 9-6 9-10V6zM8 12l3 3 5-6",
    ["policy.get", "policy.set", "cache.invalidate"],
  ],
  "Virtual keys": [
    "key.list",
    "Only the issuing dialog shows a client token. Store it securely.",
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
    "Inspect the route, attempts and cost behind a request ID.",
    "M2 12h5l3-8 4 16 3-8h5",
    ["request.get", "estimate", "playground", "shadow.compare", "video.cancel"],
    ["ID", "Alias", "Model", "Provider", "Status", "Tokens", "MicroUSD"],
  ],
  "Agent runs": [
    "run.list",
    "Trace nested work and investigate blocked calls.",
    "M9 2h6v6H9zM2 16h6v6H2zM16 16h6v6h-6zM12 8v4M5 16v-4h14v4",
    ["run.start", "run.get", "tool.record", "run.stop", "run.confirm"],
    ["ID", "ParentID", "KeyID", "StartedAt", "StoppedAt"],
  ],
  Health: [
    "status.get",
    "Check provider availability, recent incidents and freshness.",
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
    "Manage teams, workspaces, roles and personal sessions.",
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
    "Review revisions and encrypted recovery options.",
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

// Only a host can manage other installations. The directory request keeps the
// session and workspace list current. The host loads the page content.
const installations: PageDefinition = [
  "identity.list",
  "Manage policy for self-hosted Gateways that connect through Hybrid.",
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
