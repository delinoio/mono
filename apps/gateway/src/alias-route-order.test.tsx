// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/** A stored route. The model names its listed position. */
function route(Model: string, extra: Values = {}): Values {
  return {
    Provider: "p",
    Key: "",
    Model,
    Priority: 0,
    KeyPriority: 0,
    Weight: 0,
    ...extra,
  };
}

/** The label and model of each step of the route chain of one alias. */
async function chain(Routes: Values[]) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view"] },
    },
    "alias.list": [{ Name: "coding", Routes }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  const list = await screen.findByRole("list", { name: "Routes for coding" });
  return within(list)
    .getAllByRole("listitem")
    .map((step) => [
      step.querySelector(".badge")!.textContent,
      step.querySelector(".cell-strong")!.textContent,
    ]);
}

test("the route with the lower Priority is the primary route", async () => {
  expect(
    await chain([
      route("a", { Priority: 2 }),
      route("b", { Priority: 1, KeyPriority: 3 }),
    ]),
  ).toEqual([
    ["1 · Primary", "p / b"],
    ["2 · Fallback", "p / a"],
  ]);
});

test("KeyPriority orders routes of the same Priority", async () => {
  expect(await chain([route("a", { KeyPriority: 1 }), route("b")])).toEqual([
    ["1 · Primary", "p / b"],
    ["2 · Fallback", "p / a"],
  ]);
});

test("routes with the same priorities keep their listed order", async () => {
  expect(await chain([route("a"), route("b")])).toEqual([
    ["1 · Primary", "p / a"],
    ["2 · Fallback", "p / b"],
  ]);
});

test("an alias with a weight keeps its listed order", async () => {
  expect(
    await chain([
      route("a", { Priority: 2 }),
      route("b", { Priority: 1, Weight: 3 }),
    ]),
  ).toEqual([
    ["1 · Primary", "p / a"],
    ["3 weight", "p / b"],
  ]);
});
