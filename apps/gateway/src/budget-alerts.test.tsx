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

// Signs in as an owner and opens a Health sub-tab, Budget alerts by default.
// Each entry of `alerts` after the first answers one later request. A promise
// keeps its request pending until the test settles it.
type Reply = Values[] | Response | Promise<Response>;

function openBudgetAlerts(
  alerts: Reply,
  {
    route = "health/budgets",
    later = [] as Reply[],
    audit = failure() as Reply,
  } = {},
) {
  const budgetReplies = [alerts, ...later];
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
      Permissions: { w: ["manage", "view"] },
    },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    "audit.list": audit,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const result =
      action === "budget.alerts" ? budgetReplies.shift() : results[action];
    if (result instanceof Promise) return result;
    if (result instanceof Response) return result.clone();
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/" + route);
  return render(<Console />);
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

const pendingReply = () => {
  let settle = () => {};
  const reply = new Promise<Response>((resolve) => {
    settle = () => resolve(emptyReply());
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

    // Nothing on this sub-tab changes when the other reply arrives, and a tab
    // switch would start the pending load again, so wait for the reply here.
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
