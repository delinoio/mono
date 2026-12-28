// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { formatDateTime } from "./format";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const failure = () =>
  Response.json({ code: "internal", message: "internal" }, { status: 500 });

// Each list reply answers one request. A promise keeps the request pending
// until the test settles it.
type Reply = Values[] | Response | Promise<Response>;

function openBudgetAlerts(
  alerts: Reply,
  {
    route = "health/budgets",
    later = [] as Reply[],
    audit = failure() as Reply,
    auditLater = [] as Reply[],
    permissions = ["manage", "view"],
  } = {},
) {
  const requests: { action: string; signal?: AbortSignal | null }[] = [];
  const replies: Record<string, Reply[]> = {
    "budget.alerts": [alerts, ...later],
    "audit.list": [audit, ...auditLater],
  };
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: permissions },
    },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    requests.push({ action, signal: options?.signal });
    const result = replies[action] ? replies[action].shift() : results[action];
    if (result instanceof Promise) return result;
    if (result instanceof Response) return result.clone();
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + route);
  render(<Console />);
  return requests;
}

test("budget alert rows show their own kind, scope, threshold and spend", async () => {
  const at = "2026-12-21T09:30:00Z";
  const base = { Workspace: "w", At: at };
  openBudgetAlerts([
    {
      ...base,
      ID: "a1",
      ScopeID: "w/key/key-1",
      Kind: "threshold",
      Period: "daily",
      Percent: 80,
      Used: 8_000_000,
      Amount: 10_000_000,
    },
    {
      ...base,
      ID: "a2",
      ScopeID: "w/team/team-1",
      Kind: "overage",
      Period: "lifetime",
      Percent: 0,
      Used: 12_000_000,
      Amount: 10_000_000,
    },
    // The ledger serializes the unset fields of these alerts as zero values.
    ...["unknown_price", "unverified"].map((Kind, idx) => ({
      ...base,
      ID: `u${idx}`,
      ScopeID: "",
      Kind,
      Period: "",
      Percent: 0,
      Used: 0,
      Amount: 0,
    })),
  ]);
  await screen.findByText("threshold");

  const time = formatDateTime(at);
  const rows = Array.from(document.querySelectorAll(".inset-row"), (row) =>
    Array.from(row.querySelectorAll(".cell-strong, .caption"), (cell) =>
      String(cell.textContent),
    ),
  );
  expect(rows).toEqual([
    [
      "threshold w/key/key-1",
      "Threshold 80% · daily budget · used $8.00 of $10.00",
      time,
    ],
    ["overage w/team/team-1", "lifetime budget · used $12.00 of $10.00", time],
    ["unknown_price", time],
    ["unverified", time],
  ]);
});

test("the budget alerts tab keeps its empty state", async () => {
  openBudgetAlerts([]);
  await screen.findByText("No budget alerts triggered");
  expect(screen.queryByRole("alert")).toBeNull();
});

test("the budget alerts tab reports a failed request", async () => {
  openBudgetAlerts(
    Response.json({ code: "internal", message: "internal" }, { status: 500 }),
  );
  expect((await screen.findByRole("alert")).textContent).toBeTruthy();
});

const selectTab = (name: string) =>
  fireEvent.click(screen.getByRole("tab", { name }));

for (const route of ["health/budgets", "health/audit"]) {
  test(`a failed load on #!/${route} stays on its own sub-tab`, async () => {
    openBudgetAlerts(failure(), { route });
    const message = (await screen.findByRole("alert")).textContent;

    for (const name of ["Service health", "Alert rules & Webhooks"]) {
      selectTab(name);
      expect(screen.queryByText(String(message))).toBeNull();
      expect(screen.queryByRole("alert")).toBeNull();
    }
  });
}

test("a budget alerts retry clears the earlier error", async () => {
  openBudgetAlerts(failure(), { later: [[]] });
  await screen.findByRole("alert");

  selectTab("Service health");
  selectTab("Budget alerts");

  await waitFor(() =>
    expect(screen.getByText("No budget alerts triggered")).toBeTruthy(),
  );
  expect(screen.queryByRole("alert")).toBeNull();
});

const emptyReply = () =>
  Response.json({ requestId: "request-1", resultJson: "[]" });

const pendingReply = (response = emptyReply()) => {
  let settle = () => {};
  const reply = new Promise<Response>((resolve) => {
    settle = () => resolve(response);
  });
  return { reply, settle };
};

const subTabs = [
  {
    name: "Budget alerts",
    loading: "Loading budget alerts…",
    empty: "No budget alerts triggered",
  },
  {
    name: "Audit log",
    loading: "Loading audit log…",
    empty: "No audit entries",
  },
];

for (const [settled, pending] of [subTabs, [...subTabs].reverse()]) {
  test(`${pending.name} keeps loading after ${settled.name} settles`, async () => {
    const replies = {
      "Budget alerts": pendingReply(),
      "Audit log": pendingReply(),
    };
    openBudgetAlerts(replies["Budget alerts"].reply, {
      route: "health/services",
      audit: replies["Audit log"].reply,
    });
    await screen.findByRole("tab", { name: settled.name });
    selectTab(settled.name);
    selectTab(pending.name);
    expect(screen.getByText(pending.loading)).toBeTruthy();

    // Let the other tab's reply settle while this load is still pending.
    await act(async () => {
      replies[settled.name as keyof typeof replies].settle();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(screen.getByText(pending.loading)).toBeTruthy();
    expect(screen.queryByText(pending.empty)).toBeNull();

    replies[pending.name as keyof typeof replies].settle();
    await screen.findByText(pending.empty);
    expect(screen.queryByText(pending.loading)).toBeNull();

    selectTab(settled.name);
    expect(screen.getByText(settled.empty)).toBeTruthy();
  });
}

const refreshButton = () =>
  screen.getByRole<HTMLButtonElement>("button", { name: "Refresh" });

const refresh = () => fireEvent.click(refreshButton());

test("refresh reloads both opened Health lists and keeps unopened lists lazy", async () => {
  const requests = openBudgetAlerts([{ Kind: "threshold", ScopeID: "first" }], {
    route: "health/services",
    later: [[{ Kind: "overage", ScopeID: "second" }]],
    audit: [{ ID: "first-event", Actor: "operator" }],
    auditLater: [[{ ID: "second-event", Actor: "operator" }]],
  });
  const reads = (action: string) =>
    requests.filter((request) => request.action === action).length;
  await screen.findByRole("tab", { name: "Service health" });

  refresh();
  await waitFor(() => expect(refreshButton().disabled).toBe(false));
  expect(reads("status.get")).toBe(2);
  expect(reads("budget.alerts")).toBe(0);
  expect(reads("audit.list")).toBe(0);

  selectTab("Budget alerts");
  await screen.findByText("threshold");
  expect(reads("audit.list")).toBe(0);
  selectTab("Audit log");
  await screen.findByText("first-event");
  const filter = screen.getByRole<HTMLInputElement>("searchbox", {
    name: "Filter audit log",
  });
  fireEvent.change(filter, { target: { value: "operator" } });

  refresh();
  await screen.findByText("second-event");
  expect(filter.value).toBe("operator");
  expect(reads("budget.alerts")).toBe(2);
  selectTab("Budget alerts");
  await screen.findByText("overage");
  expect(reads("audit.list")).toBe(2);
});

test("Health keeps previous rows and isolates a failed reload from a superseded reply", async () => {
  const olderAudit = pendingReply(
    Response.json({ resultJson: JSON.stringify([{ ID: "older-event" }]) }),
  );
  const latestAudit = pendingReply(failure());
  const requests = openBudgetAlerts([{ Kind: "threshold" }], {
    later: [[], [{ Kind: "overage" }]],
    audit: [{ ID: "current-event" }],
    auditLater: [olderAudit.reply, latestAudit.reply],
  });
  await screen.findByText("threshold");
  selectTab("Audit log");
  await screen.findByText("current-event");

  refresh();
  await screen.findByText("Loading audit log…");
  expect(screen.getByText("current-event")).toBeTruthy();
  refresh();
  const auditReads = () =>
    requests.filter(({ action }) => action === "audit.list");
  await waitFor(() => expect(auditReads()).toHaveLength(3));
  expect(auditReads()[1].signal?.aborted).toBe(true);
  latestAudit.settle();
  await screen.findByRole("alert");

  await act(async () => olderAudit.settle());
  expect(screen.getByText("current-event")).toBeTruthy();
  expect(screen.queryByText("older-event")).toBeNull();
  expect(screen.getByRole("alert")).toBeTruthy();
  expect(screen.queryByText("Loading audit log…")).toBeNull();
  selectTab("Budget alerts");
  expect(await screen.findByText("overage")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a view-only Health refresh does not list audit entries", async () => {
  const requests = openBudgetAlerts([], {
    route: "health/audit",
    permissions: ["view"],
  });
  await screen.findByRole("tab", { name: "Service health" });
  selectTab("Budget alerts");
  await screen.findByText("No budget alerts triggered");
  refresh();
  await waitFor(() =>
    expect(
      requests.filter(({ action }) => action === "budget.alerts"),
    ).toHaveLength(2),
  );
  expect(screen.queryByRole("tab", { name: "Audit log" })).toBeNull();
  expect(requests.some(({ action }) => action === "audit.list")).toBe(false);
});
