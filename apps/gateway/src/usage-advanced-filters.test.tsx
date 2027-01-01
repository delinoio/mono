// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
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

const records: Values[] = [
  {
    ID: "request-1",
    At: "2026-12-15T12:00:00Z",
    Provider: "alpha",
    Account: "main",
    Model: "alpha-model",
    Team: "team-one",
    User: "user-one",
    ProviderKey: "pk-one",
    Basis: "provider",
    Usage: { Input: 10, Output: 0 },
    MicroUSD: 1_000_000,
  },
  {
    ID: "request-2",
    At: "2026-12-15T12:00:00Z",
    Provider: "beta",
    Account: "main",
    Model: "beta-model",
    Team: "team-two",
    User: "user-two",
    ProviderKey: "pk-two",
    Basis: "provider",
    Usage: { Input: 20, Output: 0 },
    MicroUSD: 2_000_000,
  },
];

const groupFields: Record<string, string> = {
  model: "Model",
  provider: "Provider",
  team: "Team",
  user: "User",
  providerkey: "ProviderKey",
};

function total(rows: Values[]) {
  return {
    Requests: rows.length,
    Tokens: rows.reduce(
      (sum, record) => sum + Number((record.Usage as Values).Input ?? 0),
      0,
    ),
    MicroUSD: rows.reduce(
      (sum, record) => sum + Number(record.MicroUSD ?? 0),
      0,
    ),
  };
}

function openUsage() {
  const reads: { action: string; input: Values }[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      InstallationOwner: true,
      Users: [
        { ID: "user-one", Email: "one@example.org" },
        { ID: "user-two", Email: "two@example.org" },
      ],
      Organizations: [],
      Teams: [
        { ID: "team-one", Name: "Team one" },
        { ID: "team-two", Name: "Team two" },
      ],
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
    const input = JSON.parse(inputJson) as Values;
    let result = results[action];
    if (action === "usage.list" || action === "usage.get") {
      reads.push({ action, input });
      const matching = records.filter(
        (record) =>
          (!input.Team || record.Team === input.Team) &&
          (!input.User || record.User === input.User) &&
          (!input.ProviderKey || record.ProviderKey === input.ProviderKey),
      );
      if (action === "usage.list") {
        result = matching;
      } else {
        const groups: Values = {};
        const groupField = groupFields[String(input.GroupBy ?? "")];
        if (groupField) {
          for (const record of matching) {
            const key = String(record[groupField] ?? "");
            const rows = ((groups[key] as Values[] | undefined) ?? []).concat(
              record,
            );
            groups[key] = rows;
          }
        }
        result = {
          ...total(matching),
          Groups: Object.fromEntries(
            Object.entries(groups).map(([key, rows]) => [
              key,
              total(rows as Values[]),
            ]),
          ),
        };
      }
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);
  return reads;
}

function resultJson() {
  const code = screen.getByRole("dialog").querySelector("pre.code-block");
  return JSON.parse(code?.textContent ?? "");
}

function openDialog(label: string, name: string) {
  fireEvent.click(screen.getByRole("button", { name: label }));
  return within(screen.getByRole("dialog", { name }));
}

function closeDialog() {
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }),
  );
}

const groupByLabel = "Group by (for example, model or tag:project) (optional)";

test("the Advanced Usage report groups and filters by team, user and provider key independently", async () => {
  const reads = openUsage();
  await screen.findByRole("region", { name: "Usage breakdown table" });

  expect(screen.getByLabelText("From")).toBeTruthy();
  expect(screen.getByLabelText("Until")).toBeTruthy();
  expect(screen.getByLabelText("Provider")).toBeTruthy();
  expect(screen.getByLabelText("Group by")).toBeTruthy();

  let advanced = openDialog("Advanced", "Group usage");
  expect(advanced.getByLabelText("Team ID (optional)")).toBeTruthy();
  expect(advanced.getByLabelText("User ID (optional)")).toBeTruthy();
  expect(advanced.getByLabelText("Provider key name (optional)")).toBeTruthy();
  fireEvent.change(advanced.getByLabelText(groupByLabel), {
    target: { value: "team" },
  });
  fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
  await advanced.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.get",
    input: { GroupBy: "team" },
  });
  expect(resultJson()).toEqual({
    ...total(records),
    Groups: {
      "team-one": total([records[0]]),
      "team-two": total([records[1]]),
    },
  });
  closeDialog();

  advanced = openDialog("Advanced", "Group usage");
  fireEvent.change(advanced.getByLabelText(groupByLabel), {
    target: { value: "team" },
  });
  fireEvent.change(advanced.getByLabelText("Team ID (optional)"), {
    target: { value: "team-two" },
  });
  fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
  await advanced.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.get",
    input: { GroupBy: "team", Team: "team-two" },
  });
  expect(resultJson()).toEqual({
    ...total([records[1]]),
    Groups: { "team-two": total([records[1]]) },
  });
  closeDialog();

  advanced = openDialog("Advanced", "Group usage");
  fireEvent.change(advanced.getByLabelText(groupByLabel), {
    target: { value: "user" },
  });
  fireEvent.change(advanced.getByLabelText("User ID (optional)"), {
    target: { value: "user-one" },
  });
  fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
  await advanced.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.get",
    input: { GroupBy: "user", User: "user-one" },
  });
  expect(resultJson()).toEqual({
    ...total([records[0]]),
    Groups: { "user-one": total([records[0]]) },
  });
  closeDialog();

  advanced = openDialog("Advanced", "Group usage");
  fireEvent.change(advanced.getByLabelText(groupByLabel), {
    target: { value: "providerkey" },
  });
  fireEvent.change(advanced.getByLabelText("Provider key name (optional)"), {
    target: { value: "pk-two" },
  });
  fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
  await advanced.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.get",
    input: { GroupBy: "providerkey", ProviderKey: "pk-two" },
  });
  expect(resultJson()).toEqual({
    ...total([records[1]]),
    Groups: { "pk-two": total([records[1]]) },
  });
  closeDialog();
});

test("the Usage records Filter dialog sends team, user and provider key filters", async () => {
  const reads = openUsage();
  await screen.findByRole("region", { name: "Usage breakdown table" });
  fireEvent.click(screen.getByRole("tab", { name: /^Usage records/ }));
  await screen.findByRole("region", { name: "Usage records table" });

  let ledger = openDialog("Filter dialog", "Filter usage");
  expect(ledger.getByLabelText("Team ID (optional)")).toBeTruthy();
  expect(ledger.getByLabelText("User ID (optional)")).toBeTruthy();
  expect(ledger.getByLabelText("Provider key name (optional)")).toBeTruthy();
  fireEvent.change(ledger.getByLabelText("User ID (optional)"), {
    target: { value: "user-one" },
  });
  fireEvent.change(ledger.getByLabelText("Provider key name (optional)"), {
    target: { value: "pk-one" },
  });
  fireEvent.click(ledger.getByRole("button", { name: "Filter usage" }));
  await ledger.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.list",
    input: { User: "user-one", ProviderKey: "pk-one" },
  });
  expect(resultJson()).toEqual([records[0]]);
  closeDialog();

  ledger = openDialog("Filter dialog", "Filter usage");
  fireEvent.change(ledger.getByLabelText("Team ID (optional)"), {
    target: { value: "team-two" },
  });
  fireEvent.click(ledger.getByRole("button", { name: "Filter usage" }));
  await ledger.findByText(/^Request ID/);
  expect(reads.at(-1)).toEqual({
    action: "usage.list",
    input: { Team: "team-two" },
  });
  expect(resultJson()).toEqual([records[1]]);
});
