// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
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

function record(ID: string, At: string): Values {
  return {
    ID,
    At,
    Provider: "openai",
    Account: "acme",
    Model: "gpt-5",
    Basis: "unknown",
    Usage: { Input: 1, Output: 0 },
    MicroUSD: 0,
    ReconciliationEligible: true,
  };
}

function openUsage() {
  const writes: Values[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Users: [{ ID: "owner", Email: "owner@example.org" }],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["manage", "view"] },
    },
    "usage.list": [
      record("request-a", "2026-12-27T02:15:05Z"),
      record("request-b", "2026-12-27T02:15:45Z"),
    ],
    "usage.get": { Requests: 2, Tokens: 2, MicroUSD: 0, Unpriced: 2 },
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    if (action === "usage.reconcile") {
      writes.push(JSON.parse(inputJson));
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage/records");
  render(<Console />);
  return writes;
}

test("same-minute usage records show their request identity and name their actions", async () => {
  const writes = openUsage();
  const table = await screen.findByRole("region", {
    name: "Usage records table",
  });
  const rows = within(table).getAllByRole("row").slice(1);
  expect(rows).toHaveLength(2);

  const cells = rows.map((row) => within(row).getAllByRole("cell"));
  const visible = cells.map((rowCells) =>
    rowCells.slice(0, -1).map((cell) => cell.textContent),
  );
  expect(visible[0]).not.toEqual(visible[1]);
  expect(visible[0]).toContain("request-a");
  expect(visible[1]).toContain("request-b");
  expect(cells[0][0].textContent).not.toBe(cells[1][0].textContent);

  expect(
    within(rows[0])
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label")),
  ).toEqual(["Settle request-a", "Inspect request-a"]);
  expect(
    within(rows[1])
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label")),
  ).toEqual(["Settle request-b", "Inspect request-b"]);
  expect(screen.queryByRole("button", { name: "Settle" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Inspect" })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Settle request-a" }));
  const dialog = within(screen.getByRole("dialog"));
  expect(dialog.getByLabelText<HTMLInputElement>("Request ID").value).toBe(
    "request-a",
  );
  expect(writes).toEqual([]);
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
});
