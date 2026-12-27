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

const record = (ID: string, Provider: string, Basis = "provider") => ({
  ID,
  Provider,
  Model: "m",
  Basis,
  Usage: { Input: 1, Output: 0 },
  MicroUSD: 1000,
});

// Signs in as an owner and opens the Usage records. `loaded` answers the page
// loads in order, and `usage.list` with a provider filter returns the loaded
// records of that provider.
function openUsage(...loaded: Values[][]) {
  let current = loaded[0];
  let loads = 0;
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
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    let result = results[action];
    if (action === "usage.list") {
      if (input.Provider) {
        result = current.filter((r) => r.Provider === input.Provider);
      } else {
        current = loaded[Math.min(loads++, loaded.length - 1)];
        result = current;
      }
    }
    if (action === "usage.get") {
      const requests = current.filter(
        (r) => r.Provider === input.Provider,
      ).length;
      result = { Requests: requests, Tokens: requests, MicroUSD: 1000 };
    }
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage/records");
  return render(<Console />);
}

// Each row as [provider, basis].
const rows = () =>
  within(screen.getByRole("region", { name: "Usage records table" }))
    .getAllByRole("row")
    .slice(1)
    .map((row) => {
      const cells = within(row).getAllByRole("cell");
      return [cells[1].textContent, cells[4].textContent];
    });

const refresh = () =>
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));

const applyProvider = (provider: string) => {
  fireEvent.change(screen.getByLabelText("Provider"), {
    target: { value: provider },
  });
  fireEvent.click(screen.getByRole("button", { name: "Apply" }));
};

test("a page refresh keeps the applied filter on the Usage records", async () => {
  const before = [record("r1", "openai", "unknown"), record("r2", "anthropic")];
  // Another request arrives and r1 is settled before the refresh.
  const after = [
    record("r1", "openai"),
    record("r2", "anthropic"),
    record("r3", "openai"),
  ];
  openUsage(before, after);
  await screen.findByRole("region", { name: "Usage records table" });

  applyProvider("openai");
  await waitFor(() => expect(rows()).toEqual([["openai", "unknown"]]));

  refresh();
  await waitFor(() => expect(rows()).toEqual([["openai", "provider"]]));
  expect(screen.getByRole("tab", { name: "Usage records (1)" })).toBeTruthy();
  expect(screen.getByText("1 matching record")).toBeTruthy();

  applyProvider("anthropic");
  await waitFor(() => expect(rows()).toEqual([["anthropic", "provider"]]));
});

test("a page refresh replaces the Usage records before Apply", async () => {
  openUsage(
    [record("r1", "openai")],
    [record("r1", "openai"), record("r2", "anthropic")],
  );
  await screen.findByRole("region", { name: "Usage records table" });

  refresh();

  await waitFor(() =>
    expect(rows()).toEqual([
      ["openai", "provider"],
      ["anthropic", "provider"],
    ]),
  );
});
