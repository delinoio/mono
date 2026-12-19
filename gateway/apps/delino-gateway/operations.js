// SPDX-License-Identifier: Apache-2.0
// Only form definitions can set action names or input paths. User-provided
// JSON is a value, never a property path or a template.
const name = ["Name", "Name"];
const key = ["KeyID", "Virtual key ID"];
const model = [
  ["Key", "Virtual key ID"],
  ["Model", "Model alias"],
  ["Text", "Input", "area"],
];
const limits = [
  ["Requests?", "Request cap", "number"],
  ["Tokens?", "Token cap", "number"],
  ["MicroUSD?", "Budget in micro-USD", "number"],
];
const grants = [
  ["Models?", "Models, comma-separated", "list"],
  ["Providers?", "Providers, comma-separated", "list"],
];
const role = [
  ["Scope", "Team or organization ID"],
  ["Role", "Role", ["viewer", "member", "admin", "owner"]],
];
const overlap = ["OverlapSeconds?", "Overlap in seconds", "number"];
const run = ["RunID", "Run ID"];
const route = [
  ["Provider", "Provider name"],
  ["Key?", "Provider key name"],
  ["Model", "Upstream model"],
  ["Context", "Context limit in tokens", "number", "8192"],
  ["Features?", "Features, comma-separated", "list"],
  ["InputUSD?", "Input USD per token"],
  ["OutputUSD?", "Output USD per token"],
  ["Free?", "This model is free", "check"],
];
export const operations = {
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
    ],
  },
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
    build: ({ Name, Fallbacks = [], ...primary }) => ({
      Name,
      Routes: [primary, ...Fallbacks],
    }),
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
    ],
  },
};

export function canAccess(action, directory) {
  if (!directory.Users?.some((user) => user.ID === directory.Actor))
    return false;
  const has = (scopes, permission) =>
    scopes?.some(({ ID }) =>
      directory.Permissions?.[ID]?.includes(permission),
    ) ?? false;
  switch (action) {
    case "session.list":
    case "session.revoke":
    case "oidc.link":
      return true;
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

export function inputFor(op, form) {
  const data = {};
  for (const [field, label, type] of op.fields) {
    const raw = form.get(field);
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
      case "list":
        data[key] = value.split(",").map((part) => part.trim());
        if (data[key].includes(""))
          throw Error("Remove empty entries in " + label + ".");
        break;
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

export function display(value, oneTime = false) {
  return JSON.stringify(
    value,
    (key, item) => {
      if (
        /^(password|secret|ref|authorization|ciphertext|credential|hash|digest)$/i.test(
          key,
        )
      )
        return "••••••";
      if (!oneTime && /token$/i.test(key)) return "••••••";
      return item;
    },
    2,
  );
}

export async function execute(session, action, input = {}, signal) {
  const headers = {
    "Content-Type": "application/json",
    "Connect-Protocol-Version": "1",
  };
  if (session.Token) headers.Authorization = "Bearer " + session.Token;
  const response = await fetch("/delino.gateway.v1.ManagementService/Execute", {
    method: "POST",
    headers,
    body: JSON.stringify({
      action,
      workspace: session.Workspace || "",
      inputJson: JSON.stringify(input),
    }),
    cache: "no-store",
    credentials: "omit",
    redirect: "error",
    signal,
  });
  const body = await response.json();
  const id =
    response.headers.get("X-Request-ID") ||
    body.requestId ||
    body.details?.[0]?.debug?.requestId;
  if (!response.ok) {
    const denied = body.code === "permission_denied";
    const expired = body.code === "unauthenticated";
    const reason = denied
      ? "Access denied. Ask a workspace owner for permission."
      : expired
        ? "Authentication failed. Check your details and sign in again."
        : body.code === "already_exists" && action === "provider.set"
          ? "That provider already exists. Choose a new name."
          : body.code === "invalid_argument"
            ? "Check your input and try again."
            : "Request failed. Check its status before retrying.";
    throw Object.assign(Error(reason + (id ? " Request ID " + id : "")), {
      code: body.code || "failed",
    });
  }
  return { id, data: JSON.parse(body.resultJson || "null") };
}
