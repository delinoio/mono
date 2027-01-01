// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

function alias(Name: string): Values {
  return {
    Name,
    Strategy: "priority",
    Routes: [{ Provider: "north", Model: "basic" }],
  };
}

async function openAliases(rows: Values[]) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use", "manage"] },
    },
    "alias.list": rows,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({ resultJson: JSON.stringify(results[action]) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for test0" });
}

test("each alias card and its actions name the targeted alias", async () => {
  await openAliases(
    Array.from({ length: 10 }, (_, index) => alias(`test${index}`)),
  );
  const cards = screen.getAllByRole("article");
  expect(cards).toHaveLength(10);

  const first = screen.getByRole("article", { name: "test0" });
  const second = screen.getByRole("article", { name: "test1" });
  expect(
    within(first)
      .getAllByRole("button")
      .map((action) => action.getAttribute("aria-label")),
  ).toEqual([
    "Simulate test0",
    "Estimate test0",
    "Edit test0",
    "Inspect test0",
    "Delete test0",
  ]);
  expect(
    within(second)
      .getAllByRole("button")
      .map((action) => action.getAttribute("aria-label")),
  ).toEqual([
    "Simulate test1",
    "Estimate test1",
    "Edit test1",
    "Inspect test1",
    "Delete test1",
  ]);
  expect(screen.queryByRole("button", { name: "Simulate" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Estimate" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
});
