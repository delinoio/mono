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

const never = "0001-01-01T00:00:00Z";

function key(Name: string, Provider: string): Values {
  return {
    Name,
    Provider,
    Status: {
      Mask: "********",
      LastAttempt: never,
      LastSuccess: never,
      Verified: false,
    },
    CooldownUntil: null,
    Block: null,
  };
}

/** Opens Provider keys. `credential.revoke` removes the key from the list. */
async function openKeys(initial: Values[]) {
  let rows = initial;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const results: Values = {
      "identity.list": {
        Actor: "owner",
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Permissions: { w: ["view", "manage_keys"] },
      },
      "credential.list": rows,
    };
    if (action === "credential.revoke")
      rows = rows.filter((row) => row.Name !== JSON.parse(inputJson).Name);
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  await screen.findByRole("region", { name: "Provider keys table" });
}

function providerSelect() {
  return screen.getByRole<HTMLSelectElement>("combobox", {
    name: "Filter by provider",
  });
}

function filterBy(provider: string) {
  fireEvent.change(providerSelect(), { target: { value: provider } });
}

/** The key names in the table, after checking that the badge counts them. */
function shown() {
  const names = Array.from(
    screen
      .getByRole("region", { name: "Provider keys table" })
      .querySelectorAll("tbody .cell-strong"),
    (cell) => cell.textContent,
  );
  expect(screen.getByText(/^\d+ credentials?$/).textContent).toBe(
    `${names.length} ${names.length === 1 ? "credential" : "credentials"}`,
  );
  return names;
}

async function revoke(name: string) {
  const row = screen.getByText(name).closest("tr")!;
  fireEvent.click(within(row).getByRole("button", { name: "Revoke" }));
  const dialog = screen.getByRole("dialog");
  fireEvent.click(within(dialog).getByRole("checkbox"));
  fireEvent.submit(dialog.querySelector("form")!);
  await waitFor(() => expect(screen.queryByText(name)).toBeNull());
}

test("revoking the last key of the filtered provider clears the filter", async () => {
  await openKeys([key("x-only", "x"), key("y-only", "y")]);
  filterBy("x");
  expect(shown()).toEqual(["x-only"]);

  await revoke("x-only");
  expect(providerSelect().value).toBe("");
  expect(shown()).toEqual(["y-only"]);
});

test("a revoke that keeps the filtered provider keeps the filter", async () => {
  await openKeys([key("x-one", "x"), key("x-two", "x"), key("y-only", "y")]);
  filterBy("x");

  await revoke("x-one");
  expect(providerSelect().value).toBe("x");
  expect(shown()).toEqual(["x-two"]);
});

test("the filter can select a provider named all", async () => {
  await openKeys([key("all-only", "all"), key("y-only", "y")]);
  filterBy("all");
  expect(shown()).toEqual(["all-only"]);

  filterBy("");
  expect(shown()).toEqual(["all-only", "y-only"]);
});

test("revoking the only key leaves the empty state", async () => {
  await openKeys([key("x-only", "x")]);
  filterBy("x");

  await revoke("x-only");
  expect(await screen.findByText("No records yet")).toBeTruthy();
});
