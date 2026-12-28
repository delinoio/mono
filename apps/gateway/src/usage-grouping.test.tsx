// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// Signs in as an owner and opens the Usage page with the loaded records only.
function openUsage(
  records: Values[],
  report: (input: Values) => Values = () => ({
    Requests: 3,
    Tokens: 12,
    MicroUSD: 812500,
  }),
) {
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
    "usage.list": records,
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const result =
      action === "usage.get" ? report(JSON.parse(inputJson)) : results[action];
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  return render(<Console />);
}

test("the Usage breakdown groups loaded records by the selected dimension", async () => {
  const record = (
    Model: string,
    Customer: string,
    Run: string,
    tokens: number,
    MicroUSD: number,
  ) => ({
    Model,
    Provider: "local",
    Account: "main",
    Customer,
    Run,
    Tokens: tokens,
    Usage: { Input: tokens, Output: 0 },
    MicroUSD,
  });
  openUsage([
    record("m1", "acme", "run-1", 10, 1000),
    record("m1", "globex", "run-2", 20, 2000),
    record("m2", "acme", "run-3", 30, 3000),
    record("m2", "", "", 5, 500),
  ]);
  const groupBy = await screen.findByLabelText("Group by");

  // Each row as [key, requests, tokens, cost]; the share column is omitted.
  const rows = () =>
    within(screen.getByRole("region", { name: "Usage breakdown table" }))
      .getAllByRole("row")
      .slice(1)
      .map((row) => {
        const [key, requests, tokens, , cost] = within(row)
          .getAllByRole("cell")
          .map((cell) => cell.textContent);
        return [key, requests, tokens, cost];
      });
  const expectGroups = (dimension: string, expected: string[][]) => {
    fireEvent.change(groupBy, { target: { value: dimension } });
    const name = dimension[0].toUpperCase() + dimension.slice(1);
    expect(rows()).toEqual(expected);
    expect(screen.getByRole("heading", { level: 2 }).textContent).toBe(
      `Spend by ${dimension}`,
    );
    expect(screen.getAllByRole("columnheader")[0].textContent).toBe(name);
    expect(
      screen.getByText(
        `${expected.length} ${expected.length === 1 ? "group" : "groups"}`,
      ),
    ).toBeTruthy();
  };

  await screen.findByRole("region", { name: "Usage breakdown table" });
  expectGroups("customer", [
    ["acme", "2", "40", "$0.004"],
    ["globex", "1", "20", "$0.002"],
    ["Not recorded", "1", "5", "$0.0005"],
  ]);
  expect(screen.getByText("Across 3 customers")).toBeTruthy();
  expectGroups("run", [
    ["run-3", "1", "30", "$0.003"],
    ["run-2", "1", "20", "$0.002"],
    ["run-1", "1", "10", "$0.001"],
    ["Not recorded", "1", "5", "$0.0005"],
  ]);
  expect(screen.getByText("Across 4 runs")).toBeTruthy();
  expectGroups("model", [
    ["m2", "2", "35", "$0.0035"],
    ["m1", "2", "30", "$0.003"],
  ]);
  expectGroups("provider", [["local", "4", "65", "$0.0065"]]);
  expectGroups("account", [["main", "4", "65", "$0.0065"]]);
});

test("the rows follow Group by after Apply", async () => {
  const record = (ID: string, Model: string, Provider: string) => ({
    ID,
    Model,
    Provider,
    Usage: { Input: 1, Output: 0 },
    MicroUSD: 1000,
  });
  const records = [
    record("r1", "m1", "openai"),
    record("r2", "m2", "anthropic"),
    record("r3", "m2", ""),
  ];
  const total = (requests: number) => ({
    Requests: requests,
    Tokens: requests,
    MicroUSD: requests * 1000,
  });
  // The reply is keyed by the requested dimension. A `Customer` group shows
  // that the rows come from the report and not from the loaded records.
  openUsage(records, (input) => ({
    ...total(3),
    Groups:
      input.GroupBy === "customer"
        ? { "from-report": total(3) }
        : { m1: total(1), m2: total(2) },
  }));
  // A tab switch renders a new select, so each change looks it up again.
  const select = (dimension: string) =>
    fireEvent.change(screen.getByLabelText("Group by"), {
      target: { value: dimension },
    });
  const keys = () =>
    within(screen.getByRole("region", { name: "Usage breakdown table" }))
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[0].textContent);
  const expectProviders = () => {
    expect(keys()).toEqual(["openai", "anthropic", "Not recorded"]);
    expect(screen.getByRole("heading", { level: 2 }).textContent).toBe(
      "Spend by provider",
    );
    expect(screen.getAllByRole("columnheader")[0].textContent).toBe("Provider");
    expect(screen.getByText("Across 3 providers")).toBeTruthy();
    expect(screen.getByText("3 groups")).toBeTruthy();
  };

  await screen.findByRole("region", { name: "Usage breakdown table" });
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  // The model groups of the reply sort m2 first.
  await waitFor(() => expect(keys()).toEqual(["m2", "m1"]));

  select("provider");
  expectProviders();
  fireEvent.click(screen.getByRole("tab", { name: /^Usage records/ }));
  fireEvent.click(screen.getByRole("tab", { name: "Breakdown" }));
  expectProviders();

  select("customer");
  expect(keys()).toEqual(["Not recorded"]);
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() => expect(keys()).toEqual(["from-report"]));
});

test("the Usage breakdown keeps missing values separate from a customer named unknown", async () => {
  const records = [
    { Model: "fixture", Usage: { Input: 2 }, MicroUSD: 300_000 },
    { Model: "fixture", Customer: "", Usage: { Input: 3 }, MicroUSD: 200_000 },
    {
      Model: "fixture",
      Customer: "unknown",
      Provider: "local",
      Usage: { Input: 1 },
      MicroUSD: 100_000,
    },
  ];
  const missing = { Requests: 2, Tokens: 5, MicroUSD: 500_000 };
  const named = { Requests: 1, Tokens: 1, MicroUSD: 100_000 };
  const report = rs.fn(() => ({
    Requests: 3,
    Tokens: 6,
    MicroUSD: 600_000,
    Groups: { "": missing, unknown: named },
  }));
  openUsage(records, report);

  const select = (dimension: string) =>
    fireEvent.change(screen.getByLabelText("Group by"), {
      target: { value: dimension },
    });
  const expectRow = (
    label: string,
    share: string,
    [requestCount, tokenCount, formattedCost]: [string, string, string],
  ) => {
    const row = screen.getByRole("cell", { name: label }).closest("tr")!;
    const [name, requests, tokens, percentage, cost] = within(row)
      .getAllByRole("cell")
      .map((cell) => cell.textContent);
    expect([name, requests, tokens, percentage, cost]).toEqual([
      label,
      requestCount,
      tokenCount,
      `${share}%`,
      formattedCost,
    ]);
    expect(
      within(row).getByRole("meter", { name: `${label} share ${share}%` }),
    ).toBeTruthy();
  };
  const expectCustomerGroups = () => {
    expectRow("Not recorded", "83.3", ["2", "5", "$0.50"]);
    expectRow("unknown", "16.7", ["1", "1", "$0.10"]);
  };

  await screen.findByRole("region", { name: "Usage breakdown table" });
  select("customer");
  expectCustomerGroups();

  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await screen.findByRole("button", { name: "Apply" });
  expect(report).toHaveBeenCalledWith({ GroupBy: "customer" });
  expectCustomerGroups();

  select("provider");
  expectRow("Not recorded", "83.3", ["2", "5", "$0.50"]);
  expectRow("local", "16.7", ["1", "1", "$0.10"]);
  select("customer");
  expectCustomerGroups();
});
