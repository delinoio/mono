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

const customer = "project";
const from = "2026-12-01T00:00";

const records: Values[] = [
  {
    ID: "alpha-1",
    At: "2026-12-15T12:00:00Z",
    Provider: "alpha",
    Account: "main",
    Model: "alpha-model",
    Customer: customer,
    Basis: "provider",
    Usage: { Input: 10, Output: 0 },
    MicroUSD: 1_000_000,
  },
  {
    ID: "beta-1",
    At: "2026-12-15T12:00:00Z",
    Provider: "beta",
    Account: "main",
    Model: "beta-model",
    Customer: customer,
    Basis: "provider",
    Usage: { Input: 10, Output: 0 },
    MicroUSD: 1_000_000,
  },
];

const groupFields: Record<string, string> = {
  provider: "Provider",
  model: "Model",
  customer: "Customer",
};

function openUsage() {
  const reads: { action: string; input: Values }[] = [];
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
    "usage.get": { Requests: 2, Tokens: 20, MicroUSD: 2_000_000 },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    let result = results[action];
    if (action === "usage.list" || action === "usage.get") {
      reads.push({ action, input });
      const fromTime =
        typeof input.From === "string"
          ? new Date(input.From).getTime()
          : undefined;
      const toTime =
        typeof input.To === "string" ? new Date(input.To).getTime() : undefined;
      const matching = records.filter((record) => {
        const at = new Date(String(record.At)).getTime();
        return (
          (fromTime === undefined || at >= fromTime) &&
          (toTime === undefined || at < toTime) &&
          (!input.Provider || record.Provider === input.Provider) &&
          (!input.Customer || record.Customer === input.Customer)
        );
      });
      if (action === "usage.list") {
        result = matching;
      } else {
        const totals = {
          Requests: matching.length,
          Tokens: matching.reduce(
            (sum, record) => sum + Number((record.Usage as Values).Input ?? 0),
            0,
          ),
          MicroUSD: matching.reduce(
            (sum, record) => sum + Number(record.MicroUSD ?? 0),
            0,
          ),
        };
        const groups: Values = {};
        const groupField = groupFields[String(input.GroupBy ?? "")];
        if (groupField) {
          for (const record of matching) {
            const key = String(record[groupField] ?? "");
            const current = (groups[key] ?? {
              Requests: 0,
              Tokens: 0,
              MicroUSD: 0,
            }) as { Requests: number; Tokens: number; MicroUSD: number };
            current.Requests += 1;
            current.Tokens += Number((record.Usage as Values).Input ?? 0);
            current.MicroUSD += Number(record.MicroUSD ?? 0);
            groups[key] = current;
          }
        }
        result = { ...totals, Groups: groups };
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

test("Usage dialogs keep the applied report scope when adding a customer filter", async () => {
  const reads = openUsage();
  await screen.findByRole("region", { name: "Usage breakdown table" });

  fireEvent.change(screen.getByLabelText("From"), {
    target: { value: from },
  });
  fireEvent.change(screen.getByLabelText("Provider"), {
    target: { value: "alpha" },
  });
  fireEvent.change(screen.getByLabelText("Group by"), {
    target: { value: "provider" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Apply" }).disabled,
    ).toBe(false),
  );
  await waitFor(() =>
    expect(
      within(
        screen.getByRole("region", { name: "Usage breakdown table" }),
      ).getByRole("cell", { name: "alpha" }),
    ).toBeTruthy(),
  );

  fireEvent.click(screen.getByRole("button", { name: "Advanced" }));
  const advanced = within(screen.getByRole("dialog", { name: "Group usage" }));
  expect(
    advanced.getByLabelText<HTMLInputElement>("From (optional)").value,
  ).toBe(from);
  expect(
    advanced.getByLabelText<HTMLInputElement>("Until (exclusive) (optional)")
      .value,
  ).toBe("");
  expect(
    advanced.getByLabelText<HTMLInputElement>("Provider name (optional)").value,
  ).toBe("alpha");
  expect(
    advanced.getByLabelText<HTMLInputElement>(
      "Group by (for example, model or tag:project) (optional)",
    ).value,
  ).toBe("provider");
  fireEvent.change(advanced.getByLabelText("Customer ID (optional)"), {
    target: { value: customer },
  });
  fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
  await advanced.findByText(/^Request ID/);

  expect(reads.at(-1)).toEqual({
    action: "usage.get",
    input: {
      From: new Date(from).toISOString(),
      Provider: "alpha",
      GroupBy: "provider",
      Customer: customer,
    },
  });
  expect(resultJson()).toEqual({
    Requests: 1,
    Tokens: 10,
    MicroUSD: 1_000_000,
    Groups: {
      alpha: { Requests: 1, Tokens: 10, MicroUSD: 1_000_000 },
    },
  });
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }),
  );

  fireEvent.click(screen.getByRole("tab", { name: /^Usage records/ }));
  await screen.findByRole("region", { name: "Usage records table" });
  fireEvent.click(screen.getByRole("button", { name: "Filter dialog" }));
  const ledger = within(screen.getByRole("dialog", { name: "Filter usage" }));
  expect(ledger.getByLabelText<HTMLInputElement>("From (optional)").value).toBe(
    from,
  );
  expect(
    ledger.getByLabelText<HTMLInputElement>("Until (exclusive) (optional)")
      .value,
  ).toBe("");
  expect(
    ledger.getByLabelText<HTMLInputElement>("Provider name (optional)").value,
  ).toBe("alpha");
  fireEvent.change(ledger.getByLabelText("Customer ID (optional)"), {
    target: { value: customer },
  });
  fireEvent.click(ledger.getByRole("button", { name: "Filter usage" }));
  await ledger.findByText(/^Request ID/);

  expect(reads.at(-1)).toEqual({
    action: "usage.list",
    input: {
      From: new Date(from).toISOString(),
      Provider: "alpha",
      Customer: customer,
    },
  });
  expect(resultJson()).toEqual([records[0]]);
});
