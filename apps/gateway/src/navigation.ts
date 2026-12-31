// SPDX-License-Identifier: Apache-2.0
import { type MessageKey, t } from "./i18n";
import { type Action, host, supports } from "./operations";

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
