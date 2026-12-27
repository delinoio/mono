// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/**
 * Opens Overview for workspaces with two mock providers and a healthy model.
 * The actions in `failing` fail until the test removes them.
 */
function openOverview(failing: Set<string>) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [
        { ID: "w", Name: "Workspace one" },
        { ID: "x", Name: "Workspace two" },
      ],
      Permissions: { w: ["view"], x: ["view"] },
    },
    "provider.list": [
      { Name: "a", Mock: true },
      { Name: "b", Mock: true },
    ],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [{ Provider: "a", Model: "m", Health: "healthy" }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (failing.has(action)) {
      return Response.json({ code: "internal" }, { status: 500 });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
}

const setupAlert = "Could not load some setup checks. Refresh to try again.";

function refresh() {
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
}

test("a failed provider refresh keeps the known setup status", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  expect(screen.getByText("1 / 6 ready")).toBeTruthy();

  failing.add("provider.list");
  refresh();
  expect(
    await screen.findByText("2 configured · 2 mock · not refreshed"),
  ).toBeTruthy();
  expect(screen.getByRole("alert").textContent).toBe(setupAlert);
  expect(screen.getByText("1 / 6 ready").className).toBe("badge badge-warning");

  failing.clear();
  refresh();
  expect(await screen.findByText("2 configured · 2 mock")).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByText("1 / 6 ready").className).toBe("badge badge-success");
});

test("a failed first load shows an unknown setup status", async () => {
  openOverview(new Set(["provider.list", "status.get"]));
  expect(await screen.findByText("Status unknown")).toBeTruthy();
  expect(screen.getByText("0 / 6 ready · 1 unknown")).toBeTruthy();
  expect(screen.queryByText("Register model endpoints")).toBeNull();
  expect(screen.getByText("Health status unknown")).toBeTruthy();
  expect(screen.queryByText("No probe data yet")).toBeNull();
  expect(screen.getAllByRole("alert").map((a) => a.textContent)).toEqual([
    setupAlert,
    "Could not load health status. Refresh to try again.",
  ]);
});

test("a failed health refresh marks the last result as old", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  await screen.findByText("2 configured · 2 mock");
  expect(screen.getByText("1 model healthy").className).toBe(
    "badge badge-success",
  );

  failing.add("status.get");
  refresh();
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Could not refresh health status. This is the last known result.",
  );
  expect(screen.getByText("1 model healthy").className).toBe("badge");
});

test("a failed check never shows the result of another workspace", async () => {
  const failing = new Set<string>();
  openOverview(failing);
  await screen.findByText("2 configured · 2 mock");

  failing.add("provider.list");
  fireEvent.change(screen.getByRole("combobox", { name: "Workspace" }), {
    target: { value: "x" },
  });
  expect(await screen.findByText("Status unknown")).toBeTruthy();
  expect(screen.queryByText("2 configured · 2 mock", { exact: false })).toBe(
    null,
  );
});
