// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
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

function openUsage(records: Values[], report: Values) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["manage", "view"] },
    },
    "usage.list": records,
    "usage.get": report,
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  const inputs: Values[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "usage.get") inputs.push(JSON.parse(inputJson));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);
  return inputs;
}

function record(
  ID: string,
  Model: string,
  Provider: string,
  Basis: string,
  MicroUSD: number,
) {
  return {
    ID,
    Model,
    Provider,
    Basis,
    Usage: { Input: 1, Output: 0 },
    At: "2026-01-02T03:04:05Z",
    MicroUSD,
  };
}

function kpi(label: string) {
  const heading = screen.getByText(label, { selector: ".kpi-label" });
  const card = heading.closest("article")!;
  return {
    value: card.querySelector(".value")?.textContent,
    caption: card.querySelector(".kpi-caption")?.textContent,
  };
}

// Each row as [key, requests, tokens, share, cost].
function breakdownRows() {
  const table = screen.getByRole("region", { name: "Usage breakdown table" });
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) =>
      within(row)
        .getAllByRole("cell")
        .map((cell) => cell.textContent),
    );
}

function ledgerRows() {
  const table = screen.getByRole("region", { name: "Usage records table" });
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) =>
      within(row)
        .getAllByRole("cell")
        .map((cell) => cell.textContent),
    );
}

test("the Usage breakdown marks an unpriced model apart from a known free zero", async () => {
  const records = [
    record("unknown", "m-unknown", "local", "unknown", 0),
    record("free", "m-free", "local", "free", 0),
    record("measured-a", "m-measured-a", "local", "measured", 500_000),
    record("measured-b", "m-measured-b", "local", "measured", 100_000),
  ];
  const groups = {
    "m-unknown": { Requests: 1, Tokens: 1, MicroUSD: 0, Unpriced: 1 },
    "m-free": { Requests: 1, Tokens: 1, MicroUSD: 0, Unpriced: 0 },
    "m-measured-a": {
      Requests: 1,
      Tokens: 1,
      MicroUSD: 500_000,
      Unpriced: 0,
    },
    "m-measured-b": {
      Requests: 1,
      Tokens: 1,
      MicroUSD: 100_000,
      Unpriced: 0,
    },
  };
  const inputs = openUsage(records, {
    Requests: 4,
    Tokens: 4,
    MicroUSD: 600_000,
    Unpriced: 1,
    Groups: groups,
  });
  const expectBreakdown = () => {
    expect(breakdownRows()).toEqual([
      ["m-measured-a", "1", "1", "83.3%", "$0.50"],
      ["m-measured-b", "1", "1", "16.7%", "$0.10"],
      ["m-unknown", "1", "1", "0.0%", "Unpriced"],
      ["m-free", "1", "1", "0.0%", "$0.00"],
    ]);
    expect(kpi("Total spend")).toEqual({
      value: "$0.60 (partial)",
      caption: "USD · Settled & estimated · 1 unpriced request",
    });
    expect(kpi("Requests").caption).toBe("1 estimated / unsettled");
  };

  await screen.findByRole("region", { name: "Usage breakdown table" });
  expectBreakdown();

  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() => expect(inputs).toEqual([{ GroupBy: "model" }]));
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Apply" }).disabled,
    ).toBe(false),
  );
  expectBreakdown();

  fireEvent.click(screen.getByRole("tab", { name: /^Usage records/ }));
  await screen.findByRole("region", { name: "Usage records table" });
  expect(ledgerRows().map((cells) => [cells[4], cells[5], cells[6]])).toEqual([
    ["m-unknown", "unknown", "$0.00"],
    ["m-free", "free", "$0.00"],
    ["m-measured-a", "measured", "$0.50"],
    ["m-measured-b", "measured", "$0.10"],
  ]);
});

test("the Usage breakdown marks a group with mixed priced and unpriced requests partial", async () => {
  const records = [
    record("unknown", "m-unknown", "local", "unknown", 0),
    record("measured", "m-measured", "local", "measured", 500_000),
    record("unknown-cloud", "m-unknown", "cloud", "unknown", 0),
  ];
  const inputs = openUsage(records, {
    Requests: 3,
    Tokens: 3,
    MicroUSD: 500_000,
    Unpriced: 2,
    Groups: {
      local: { Requests: 2, Tokens: 2, MicroUSD: 500_000, Unpriced: 1 },
      cloud: { Requests: 1, Tokens: 1, MicroUSD: 0, Unpriced: 1 },
    },
  });
  const select = (dimension: string) =>
    fireEvent.change(screen.getByLabelText("Group by"), {
      target: { value: dimension },
    });
  const expectProviderGroups = () => {
    expect(breakdownRows()).toEqual([
      ["local", "2", "2", "100.0%", "$0.50 (partial)"],
      ["cloud", "1", "1", "0.0%", "Unpriced"],
    ]);
    expect(kpi("Total spend")).toEqual({
      value: "$0.50 (partial)",
      caption: "USD · Settled & estimated · 2 unpriced requests",
    });
  };

  await screen.findByRole("region", { name: "Usage breakdown table" });
  select("provider");
  expectProviderGroups();

  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() => expect(inputs).toEqual([{ GroupBy: "provider" }]));
  await waitFor(() =>
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Apply" }).disabled,
    ).toBe(false),
  );
  expectProviderGroups();
});
