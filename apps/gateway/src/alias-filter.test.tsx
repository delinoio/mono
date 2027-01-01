// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

function alias(Name: string, Strategy: string): Values {
  return {
    Name,
    Strategy,
    Routes: [{ Provider: "north", Model: "basic" }],
  };
}

async function openAliases(rows: Values[]) {
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "manage"] },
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
  await screen.findByRole("list", { name: "Routes for alpha" });
}

function shownNames() {
  return Array.from(
    document.querySelectorAll<HTMLElement>("article.entity-card .entity-name"),
    (node) => node.textContent,
  );
}

function search(text: string) {
  fireEvent.change(
    screen.getByRole<HTMLInputElement>("searchbox", { name: "Filter aliases" }),
    { target: { value: text } },
  );
}

test("the alias filter matches the displayed default strategy", async () => {
  await openAliases([
    alias("alpha", ""),
    alias("beta", "priority"),
    alias("gamma", "cost"),
  ]);
  expect(shownNames()).toEqual(["alpha", "beta", "gamma"]);
  expect(screen.getByText("Priority failover")).toBeTruthy();

  search("priority");
  expect(shownNames()).toEqual(["alpha", "beta"]);

  search("Priority failover");
  expect(shownNames()).toEqual(["alpha"]);

  search("cost");
  expect(shownNames()).toEqual(["gamma"]);

  search("north");
  expect(shownNames()).toEqual(["alpha", "beta", "gamma"]);
});
