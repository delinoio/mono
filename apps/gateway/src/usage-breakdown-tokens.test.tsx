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

function mockGateway(responses: Values) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["manage", "view"] },
    },
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
}

function usageRecord(
  ID: string,
  Model: string,
  Usage: Values,
  MicroUSD: number,
) {
  return { ID, Model, At: "2026-01-02T03:04:05Z", Usage, MicroUSD };
}

async function openUsage(responses: Values) {
  mockGateway(responses);
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);
  await screen.findByRole("region", { name: "Usage breakdown table" });
}

function kpi(label: string) {
  const heading = screen.getByText(label, { selector: ".kpi-label" });
  return heading.closest("article")?.querySelector("strong")?.textContent;
}

// Returns the Requests, Tokens and Cost cells of one breakdown row.
function breakdownCells(key: string) {
  const table = screen.getByRole("region", { name: "Usage breakdown table" });
  const row = within(table).getByRole("cell", { name: key }).closest("tr");
  const cells = [...(row?.querySelectorAll("td") ?? [])].map(
    (cell) => cell.textContent,
  );
  return { requests: cells[1], tokens: cells[2], cost: cells[4] };
}

test("Usage breakdown counts the nested token usage of records before Apply", async () => {
  await openUsage({
    "usage.list": [
      usageRecord("1", "m-a", { Input: 100, Output: 50 }, 300000),
      usageRecord("2", "m-a", { Input: 10, Output: 5 }, 200000),
      // Cached and Reasoning are subsets of Input and Output.
      usageRecord(
        "3",
        "m-b",
        { Input: 100, Output: 50, Cached: 40, Reasoning: 20 },
        100000,
      ),
      usageRecord("4", "m-c", { Input: 0, Output: 0 }, 0),
    ],
  });
  expect(kpi("Total tokens")).toBe("315");
  expect(kpi("Total spend")).toBe("$0.60");
  expect(kpi("Requests")).toBe("4");
  expect(breakdownCells("m-a")).toEqual({
    requests: "2",
    tokens: "165",
    cost: "$0.50",
  });
  expect(breakdownCells("m-b")).toEqual({
    requests: "1",
    tokens: "150",
    cost: "$0.10",
  });
  expect(breakdownCells("m-c").tokens).toBe("0");
});

test("Usage breakdown shows the server report after Apply", async () => {
  await openUsage({
    "usage.list": [usageRecord("1", "m-a", { Input: 100, Output: 50 }, 300000)],
    "usage.get": {
      Requests: 3,
      Tokens: 12,
      MicroUSD: 812500,
      Groups: { "m-a": { Requests: 3, Tokens: 12, MicroUSD: 812500 } },
    },
  });
  expect(kpi("Total tokens")).toBe("150");
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
  await waitFor(() => expect(kpi("Total tokens")).toBe("12"));
  expect(breakdownCells("m-a").tokens).toBe("12");
});

test.each([
  ["largest first", true],
  ["largest last", false],
])(
  "Usage breakdown sums large ledger amounts exactly with the largest record %s",
  async (_, largestFirst) => {
    const large = {
      ID: "large",
      Model: "m-a",
      Usage: { Input: 9007199254740991, Output: 0 },
      MicroUSD: 9007199254740991,
    };
    const small = [1, 2, 3, 4, 5].map((count) => ({
      ID: `small-${count}`,
      Model: "m-a",
      Usage: { Input: 1, Output: 0 },
      MicroUSD: 1,
    }));
    const records = (largestFirst ? [large, ...small] : [...small, large]).map(
      (record, index) => ({
        ...record,
        At: `2026-01-02T03:04:${String(index + 5).padStart(2, "0")}Z`,
      }),
    );
    await openUsage({ "usage.list": records });
    expect(kpi("Total tokens")).toBe("9,007,199,254,740,996");
    expect(kpi("Total spend")).toBe("$9,007,199,254.740996");
    expect(kpi("Requests")).toBe("6");
    expect(breakdownCells("m-a")).toEqual({
      requests: "6",
      tokens: "9,007,199,254,740,996",
      cost: "$9,007,199,254.740996",
    });
  },
);
