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

function record(ID: string, tokens: number, MicroUSD: number): Values {
  return {
    ID,
    Provider: "alpha",
    Account: "alpha/main",
    Model: "alpha-model",
    Basis: "provider",
    At: "2026-01-02T03:04:05Z",
    Usage: { Input: tokens, Output: 0 },
    MicroUSD,
  };
}

function kpi(label: string) {
  const heading = screen.getByText(label, { selector: ".kpi-label" });
  return heading.closest("article")?.querySelector("strong")?.textContent;
}

function providerRow() {
  const table = screen.getByRole("region", { name: "Usage breakdown table" });
  const row = within(table)
    .getByRole("cell", { name: "alpha" })
    .closest("tr") as HTMLElement;
  const cells = [...row.querySelectorAll("td")].map((cell) => cell.textContent);
  return {
    requests: cells[1],
    tokens: cells[2],
    share: cells[3],
    cost: cells[4],
  };
}

function openUsage() {
  let ledger: Values[] = [record("r1", 10, 500_000)];
  let report: Values = {
    Requests: 1,
    Tokens: 10,
    MicroUSD: 500_000,
    Groups: {
      "alpha-model": { Requests: 1, Tokens: 10, MicroUSD: 500_000 },
    },
  };
  const calls: string[] = [];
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
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    calls.push(action);
    const result =
      action === "usage.get"
        ? report
        : action === "usage.list"
          ? ledger
          : results[action];
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);
  return {
    calls,
    setLedger(next: Values[]) {
      ledger = next;
    },
    setReport(next: Values) {
      report = next;
    },
  };
}

test("the Usage summary and breakdown stay internally consistent when snapshots differ", async () => {
  const fixture = openUsage();
  await screen.findByRole("region", { name: "Usage breakdown table" });
  expect(kpi("Total tokens")).toBe("10");

  // The parallel usage.get reply has the old snapshot, while usage.list
  // already includes the new request.
  fixture.setLedger([record("r1", 10, 500_000), record("r2", 10, 500_000)]);
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() =>
    expect(
      fixture.calls.filter((action) => action === "usage.get"),
    ).toHaveLength(1),
  );
  await waitFor(() =>
    expect(
      screen.getByRole("button", { name: "Apply" }).hasAttribute("disabled"),
    ).toBe(false),
  );

  fireEvent.change(screen.getByLabelText("Group by"), {
    target: { value: "provider" },
  });
  expect(kpi("Total spend")).toBe("$1.00");
  expect(kpi("Total tokens")).toBe("20");
  expect(kpi("Requests")).toBe("2");
  expect(providerRow()).toEqual({
    requests: "2",
    tokens: "20",
    share: "100.0%",
    cost: "$1.00",
  });

  // The next Apply gets an empty aggregate response while the ledger holds a
  // later paid request.
  fixture.setReport({ Requests: 0, Tokens: 0, MicroUSD: 0, Groups: {} });
  fixture.setLedger([record("r3", 10, 1_000_000)]);
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() =>
    expect(
      fixture.calls.filter((action) => action === "usage.get"),
    ).toHaveLength(2),
  );
  await waitFor(() => expect(kpi("Total spend")).toBe("$1.00"));
  expect(kpi("Total tokens")).toBe("10");
  expect(kpi("Requests")).toBe("1");
  expect(providerRow()).toEqual({
    requests: "1",
    tokens: "10",
    share: "100.0%",
    cost: "$1.00",
  });
});
