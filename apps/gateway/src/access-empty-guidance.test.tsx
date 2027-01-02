// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { type Host, setHost } from "./embed";
import type { Values } from "./operations";
import { Workspace } from "./workspace";

const hostedActions = [
  "identity.list",
  "usage.get",
  "team.create",
  "workspace.create",
];

const base = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
  Teams: [],
  Workspaces: [],
};

function hostedDirectory(organizationGrants: string[]): Values {
  return {
    ...base,
    Permissions: { "org-1": organizationGrants },
  };
}

function setHosted(actions: string[]) {
  const host: Host = {
    origin: "https://api.example",
    token: async () => "access-token",
    actions: new Set(actions),
    accountUrl: "https://accounts.example",
    installations: () => <h1 id="title">Managed installations</h1>,
  };
  setHost(host);
}

function renderDirectory(directory: Values) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(action === "identity.list" ? directory : []),
    });
  });
  window.history.replaceState(null, "", "/");
  render(
    <Workspace
      session={{ ID: "session" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );
}

afterEach(() => {
  cleanup();
  setHost(undefined);
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

test("a hosted viewer without workspaces asks a manager for access", async () => {
  setHosted(hostedActions);
  renderDirectory(hostedDirectory(["view"]));

  const overviewEmpty = await screen.findByRole("button", {
    name: "Open Access",
  });
  const empty = overviewEmpty.closest("article")!;
  expect(within(empty).getByRole("heading").textContent).toBe(
    "Ask a manager for access",
  );
  expect(empty.textContent).toContain(
    "Ask an organization manager for access to a workspace.",
  );
  expect(empty.textContent).not.toContain("personal sessions");
  expect(empty.textContent).not.toContain("create a workspace");

  fireEvent.click(overviewEmpty);
  await screen.findByRole("heading", { name: "Access" });
  expect(
    await screen.findByText(
      "No workspaces yet. Ask an organization manager for access to a workspace.",
    ),
  ).toBeTruthy();
  expect(
    screen.getByText("No teams yet. Ask an organization manager for access."),
  ).toBeTruthy();
  expect(screen.queryByRole("button", { name: "+ Create team" })).toBeNull();
  expect(
    screen.queryByRole("button", { name: "+ Create workspace" }),
  ).toBeNull();
  expect(screen.queryByText(/personal sessions/)).toBeNull();
});

test("a hosted organization manager without workspaces learns that the first team provisions a workspace", async () => {
  setHosted(hostedActions);
  renderDirectory(hostedDirectory(["view", "manage"]));

  const overviewEmpty = await screen.findByRole("button", {
    name: "Open Access",
  });
  const empty = overviewEmpty.closest("article")!;
  expect(within(empty).getByRole("heading").textContent).toBe(
    "Create the first team",
  );
  expect(empty.textContent).toContain(
    "Open Access to create the first team. It provisions a workspace.",
  );
  expect(empty.textContent).not.toContain("personal sessions");

  fireEvent.click(overviewEmpty);
  await screen.findByRole("heading", { name: "Access" });
  expect(
    await screen.findByText(
      "No workspaces yet. Creating the first team provisions a workspace.",
    ),
  ).toBeTruthy();
  expect(
    screen.getByText(
      "No teams yet. Create the first team; it provisions a workspace.",
    ),
  ).toBeTruthy();
  expect(screen.getAllByRole("button", { name: "+ Create team" })).toHaveLength(
    1,
  );
  expect(
    screen.queryByRole("button", { name: "+ Create workspace" }),
  ).toBeNull();
  expect(screen.queryByText(/personal sessions/)).toBeNull();
});

test("a self-hosted console without workspaces keeps mentioning personal sessions", async () => {
  renderDirectory(hostedDirectory([]));

  const overviewEmpty = await screen.findByRole("button", {
    name: "Open Access",
  });
  const empty = overviewEmpty.closest("article")!;
  expect(within(empty).getByRole("heading").textContent).toBe(
    "Ask a manager for access",
  );
  expect(empty.textContent).toContain("personal sessions");

  fireEvent.click(overviewEmpty);
  await screen.findByRole("heading", { name: "Access" });
  fireEvent.click(screen.getByRole("tab", { name: "Org & Workspaces" }));
  expect(
    await screen.findByText(
      "No workspaces yet. Ask an organization manager for access to a workspace.",
    ),
  ).toBeTruthy();
  expect(screen.getAllByText(/personal sessions/).length).toBeGreaterThan(0);
});
