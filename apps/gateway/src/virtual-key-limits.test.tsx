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

function mockGateway(keys: Values[]) {
  const results: Record<string, unknown> = {
    "identity.list": {
      Actor: "operator",
      InstallationOwner: false,
      Users: [{ ID: "operator", Email: "operator@example.org" }],
      Organizations: [],
      Teams: [],
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Services: [],
      Bindings: [],
      Permissions: { w: ["view", "manage", "manage_keys", "use"] },
    },
    "key.list": keys,
    "usage.get": { Requests: 0, Tokens: 0, MicroUSD: 0 },
    "provider.list": [],
    "credential.list": [],
    "alias.list": [],
    "status.get": [],
    "monitor.get": { Config: { Rules: [], Publish: [] }, Deliveries: [] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/virtual-keys");
  render(<Console />);
}

function limitsCell(name: string, id: string) {
  const inspect = screen.getByRole("button", {
    name: `Inspect ${name} (${id})`,
  });
  return within(inspect.closest("tr")!).getAllByRole("cell")[3].textContent;
}

test("ephemeral rows show the inherited primary request cap", async () => {
  mockGateway([
    {
      ID: "primary",
      Name: "Primary",
      Owner: "operator",
      Requests: 17,
      Versions: [{ ID: "v1" }],
    },
    {
      ID: "child-1",
      Name: "Child one",
      Owner: "operator",
      ParentID: "primary",
      Versions: [{ ID: "v1" }],
    },
    {
      ID: "child-2",
      Name: "Child two",
      Owner: "operator",
      ParentID: "primary",
      Versions: [{ ID: "v1" }],
    },
  ]);

  await screen.findByRole("button", { name: "Inspect Primary (primary)" });
  expect(limitsCell("Primary", "primary")).toBe("17 req");
  expect(limitsCell("Child one", "child-1")).toBe(
    "Inherited from parent key: 17 req",
  );
  expect(limitsCell("Child two", "child-2")).toBe(
    "Inherited from parent key: 17 req",
  );
});

test("ephemeral rows show their own caps alongside the inherited parent cap", async () => {
  mockGateway([
    {
      ID: "primary",
      Name: "Primary",
      Owner: "operator",
      Requests: 17,
      Versions: [{ ID: "v1" }],
    },
    {
      ID: "child",
      Name: "Child",
      Owner: "operator",
      ParentID: "primary",
      Requests: 5,
      Versions: [{ ID: "v1" }],
    },
  ]);

  await screen.findByRole("button", { name: "Inspect Child (child)" });
  expect(limitsCell("Child", "child")).toBe(
    "5 req · Inherited from parent key: 17 req",
  );
});

test("ephemeral rows still show workspace defaults when no layer sets a cap", async () => {
  mockGateway([
    {
      ID: "primary",
      Name: "Primary",
      Owner: "operator",
      Versions: [{ ID: "v1" }],
    },
    {
      ID: "child",
      Name: "Child",
      Owner: "operator",
      ParentID: "primary",
      Versions: [{ ID: "v1" }],
    },
  ]);

  await screen.findByRole("button", { name: "Inspect Child (child)" });
  expect(limitsCell("Primary", "primary")).toBe("Workspace defaults");
  expect(limitsCell("Child", "child")).toBe("Workspace defaults");
});
