// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test, rs } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession } from "./operations";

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

function mockGateway(responses: Record<string, unknown>) {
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
    const { action } = JSON.parse(String(options?.body));
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
}

test("each provider preset setup action names its provider", async () => {
  mockGateway({
    "catalog.search": [
      {
        ID: "anthropic",
        Name: "Anthropic",
        BaseURL: "https://api.anthropic.com",
        RequiresKey: true,
        Operations: ["/v1/messages"],
      },
      {
        ID: "cerebras",
        Name: "Cerebras",
        BaseURL: "https://api.cerebras.ai/v1",
        RequiresKey: true,
        Operations: ["/chat/completions"],
      },
      { ID: "cohere", Name: "Cohere" },
    ],
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);
  await screen.findByText("$0.8125");
  fireEvent.click(
    within(screen.getByRole("navigation")).getByText("Providers"),
  );
  fireEvent.click(await screen.findByRole("tab", { name: "Preset catalog" }));
  await screen.findByText("https://api.anthropic.com");

  expect(
    screen.getByRole("button", { name: "Use preset for Anthropic" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Use preset for Cerebras" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Set up manually for Cohere" }),
  ).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Use preset" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Set up manually" })).toBeNull();
});
