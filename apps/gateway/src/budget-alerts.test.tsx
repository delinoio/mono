// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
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
// Each entry of `alerts` after the first answers one later request.
function openBudgetAlerts(
  alerts: Values[] | Response,
  { route = "health/budgets", later = [] as (Values[] | Response)[] } = {},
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
    "audit.list": failure(),
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const result =
      action === "budget.alerts" ? budgetReplies.shift() : results[action];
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
