// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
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

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule with exactly this selector. */
function declarations(selector: string): string {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  return css.slice(start, css.indexOf("}", start));
}

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const directory = {
  Actor: "owner",
  InstallationOwner: true,
  Users: [{ ID: "owner", Email: "owner@example.org" }],
  Organizations: [{ ID: "org-1", Name: "Acme Org" }],
  Teams: [{ ID: "team-1", Name: "Platform" }],
  Workspaces: [{ ID: "w", Name: "Workspace one" }],
  Services: [],
  Bindings: [{ User: "owner", Scope: "org-1", Role: "owner" }],
  Permissions: {
    w: ["manage_keys", "manage", "view", "use"],
    "org-1": ["view", "manage", "manage_roles"],
    "team-1": ["view", "manage", "manage_roles"],
  },
};

function mockGateway(responses: Record<string, unknown> = {}) {
  const calls: { action: string; workspace: string; input: Values }[] = [];
  const results: Record<string, unknown> = {
    login: { ID: "local" },
    "identity.list": directory,
    "usage.get": { Requests: 3, Tokens: 12, MicroUSD: 812500 },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
    "key.list": [],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
    ...responses,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, workspace, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, workspace, input: JSON.parse(inputJson) });
    const result = await results[action];
    if (result instanceof Response) return result;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? null),
    });
  });
  return calls;
}

function cards() {
  return Array.from(
    document.querySelectorAll<HTMLElement>("article.entity-card"),
  );
}

function singleCard() {
  const all = cards();
  expect(all).toHaveLength(1);
  return all[0]!;
}

test("providers whose names differ by repeated internal spaces stay distinguishable", async () => {
  const calls = mockGateway({
    "provider.list": [
      { Name: "north west", Mock: true },
      { Name: "north  west", Mock: true },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  await screen.findByRole("heading", { name: "Providers" });
  await waitFor(() => expect(cards()).toHaveLength(2));

  // The heading keeps the exact name and its repeated spaces visible.
  expect(cards().map((card) => card.querySelector("h2")?.textContent)).toEqual([
    "north west",
    "north  west",
  ]);
  expect(
    cards().every((card) =>
      card.querySelector("h2")?.classList.contains("exact-spaces"),
    ),
  ).toBe(true);
  expect(declarations(".entity-name.exact-spaces")).toContain(
    "white-space: pre-wrap;",
  );

  // The accessible heading and Inspect names keep the colliding names apart.
  expect(
    screen.getByRole("heading", {
      level: 2,
      name: /^north west \(north␣west\)$/,
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("heading", {
      level: 2,
      name: /^north west \(north␣␣west\)$/,
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", {
      name: /^Inspect north west \(north␣west\)$/,
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", {
      name: /^Inspect north west \(north␣␣west\)$/,
    }),
  ).toBeTruthy();

  const filter = screen.getByLabelText("Filter providers");
  for (const name of ["north west", "north  west"]) {
    fireEvent.change(filter, { target: { value: name } });
    const card = singleCard();
    expect(card.querySelector("h2")?.textContent).toBe(name);
    fireEvent.click(within(card).getByRole("button", { name: "Delete" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByLabelText<HTMLInputElement>("Name").value).toBe(name);
    fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  }
  expect(calls.some((call) => call.action === "provider.delete")).toBe(false);
});
