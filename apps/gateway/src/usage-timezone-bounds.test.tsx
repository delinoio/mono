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

const records: Values[] = [
  {
    ID: "base-1",
    At: "2026-11-20T12:15:00Z",
    Provider: "base",
    Account: "main",
    Model: "base-model",
    Basis: "provider",
    Usage: { Input: 10, Output: 0 },
    MicroUSD: 230_000,
  },
  {
    ID: "plus-1",
    At: "2026-11-20T17:15:00Z",
    Provider: "plus",
    Account: "main",
    Model: "plus-model",
    Basis: "provider",
    Usage: { Input: 10, Output: 0 },
    MicroUSD: 570_000,
  },
];

function openUsage() {
  const reads: { action: string; input: Values }[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson) as Values;
    let result: unknown = null;
    if (action === "identity.list") {
      result = {
        Actor: "owner",
        InstallationOwner: true,
        Users: [{ ID: "owner", Email: "owner@example.org" }],
        Organizations: [],
        Teams: [],
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Services: [],
        Bindings: [],
        Permissions: { w: ["manage", "view"] },
      };
    } else if (action === "status.get") {
      result = [];
    } else if (action === "monitor.get") {
      result = { Config: { Rules: [], Publish: [] }, Deliveries: [] };
    } else if (action === "usage.list" || action === "usage.get") {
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
          (toTime === undefined || at < toTime)
        );
      });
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
      if (action === "usage.list") {
        result = matching;
      } else {
        const groups: Values = {};
        for (const record of matching) {
          const key = String(record.Model ?? "");
          groups[key] = {
            Requests: 1,
            Tokens: Number((record.Usage as Values).Input ?? 0),
            MicroUSD: Number(record.MicroUSD ?? 0),
          };
        }
        result = { ...totals, Groups: groups };
      }
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);
  return reads;
}

function breakdownRows() {
  return within(screen.getByRole("region", { name: "Usage breakdown table" }))
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).getAllByRole("cell")[0].textContent);
}

test("Usage keeps submitted time bounds when the browser time zone changes", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "UTC";
  try {
    const reads = openUsage();
    await screen.findByRole("region", { name: "Usage breakdown table" });
    reads.length = 0;

    fireEvent.change(screen.getByLabelText("From"), {
      target: { value: "2026-11-20T12:00" },
    });
    fireEvent.change(screen.getByLabelText("Until"), {
      target: { value: "2026-11-20T13:00" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(breakdownRows()).toEqual(["base-model"]));
    expect(reads.map(({ input }) => input)).toEqual([
      {
        From: "2026-11-20T12:00:00.000Z",
        To: "2026-11-20T13:00:00.000Z",
        GroupBy: "model",
      },
      {
        From: "2026-11-20T12:00:00.000Z",
        To: "2026-11-20T13:00:00.000Z",
      },
    ]);

    process.env.TZ = "America/New_York";
    fireEvent.click(screen.getByRole("button", { name: "Advanced" }));
    const advanced = within(
      screen.getByRole("dialog", { name: "Group usage" }),
    );
    expect(
      advanced.getByLabelText<HTMLInputElement>("From (optional)").value,
    ).toBe("2026-11-20T07:00");
    expect(
      advanced.getByLabelText<HTMLInputElement>("Until (exclusive) (optional)")
        .value,
    ).toBe("2026-11-20T08:00");
    fireEvent.click(advanced.getByRole("button", { name: "Group usage" }));
    await advanced.findByText(/^Request ID/);
    expect(reads.at(-1)).toEqual({
      action: "usage.get",
      input: {
        From: "2026-11-20T12:00:00.000Z",
        To: "2026-11-20T13:00:00.000Z",
        GroupBy: "model",
      },
    });
    fireEvent.click(
      within(screen.getByRole("dialog")).getByRole("button", { name: "Close" }),
    );

    const beforeRefresh = reads.length;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(reads.length).toBe(beforeRefresh + 2));
    expect(reads.slice(beforeRefresh)).toEqual([
      {
        action: "usage.get",
        input: {
          From: "2026-11-20T12:00:00.000Z",
          To: "2026-11-20T13:00:00.000Z",
          GroupBy: "model",
        },
      },
      {
        action: "usage.list",
        input: {
          From: "2026-11-20T12:00:00.000Z",
          To: "2026-11-20T13:00:00.000Z",
        },
      },
    ]);
    expect(breakdownRows()).toEqual(["base-model"]);
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});

test("Apply keeps submitted time bounds when the browser time zone changes", async () => {
  const zone = process.env.TZ;
  process.env.TZ = "UTC";
  try {
    const reads = openUsage();
    await screen.findByRole("region", { name: "Usage breakdown table" });
    reads.length = 0;

    fireEvent.change(screen.getByLabelText("From"), {
      target: { value: "2026-11-20T12:00" },
    });
    fireEvent.change(screen.getByLabelText("Until"), {
      target: { value: "2026-11-20T13:00" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(breakdownRows()).toEqual(["base-model"]));
    reads.length = 0;

    process.env.TZ = "America/New_York";
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(reads.length).toBe(2));
    expect(reads).toEqual([
      {
        action: "usage.get",
        input: {
          From: "2026-11-20T12:00:00.000Z",
          To: "2026-11-20T13:00:00.000Z",
          GroupBy: "model",
        },
      },
      {
        action: "usage.list",
        input: {
          From: "2026-11-20T12:00:00.000Z",
          To: "2026-11-20T13:00:00.000Z",
        },
      },
    ]);
    expect(screen.getByLabelText<HTMLInputElement>("From").value).toBe(
      "2026-11-20T07:00",
    );
    expect(screen.getByLabelText<HTMLInputElement>("Until").value).toBe(
      "2026-11-20T08:00",
    );
    expect(breakdownRows()).toEqual(["base-model"]);
  } finally {
    if (zone === undefined) delete process.env.TZ;
    else process.env.TZ = zone;
  }
});
