// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Workspace } from "./workspace";

const base = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
  Workspaces: [],
  Permissions: {},
};

function renderAccess(directory: Record<string, unknown>) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(action === "identity.list" ? directory : []),
    });
  });
  window.history.replaceState(null, "", "#!/access/scopes");
  render(
    <Workspace session={{ ID: "s" }} onReset={rs.fn()} onSignOut={rs.fn()} />,
  );
}

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

test("each workspace creation action on a team row names its team", async () => {
  renderAccess({
    ...base,
    Teams: [
      { ID: "team-1", Name: "Platform", Organization: "org-1" },
      { ID: "team-2", Name: "Payments", Organization: "org-1" },
      { ID: "team-3", Name: "Search", Organization: "org-1" },
    ],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "team-1": ["view", "manage", "manage_roles"],
      "team-2": ["view", "manage", "manage_roles"],
      "team-3": ["view", "manage", "manage_roles"],
    },
  });

  const platform = await screen.findByRole("button", {
    name: "+ Workspace for Platform",
  });
  expect(
    screen.getByRole("button", { name: "+ Workspace for Payments" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "+ Workspace for Search" }),
  ).toBeTruthy();
  expect(screen.queryByRole("button", { name: "+ Workspace" })).toBeNull();

  fireEvent.click(platform);
  const form = within(screen.getByRole("dialog", { name: "Create workspace" }));
  const team = form.getByLabelText<HTMLInputElement>("Team ID");
  expect(team.value).toBe("team-1");
  expect(team.readOnly).toBe(true);
});

test("workspace creation actions tell teams with the same name apart", async () => {
  renderAccess({
    ...base,
    Organizations: [
      { ID: "org-1", Name: "Acme" },
      { ID: "org-2", Name: "Labs" },
    ],
    Teams: [
      { ID: "team-1", Name: "Platform", Organization: "org-1" },
      { ID: "team-2", Name: "Platform", Organization: "org-2" },
    ],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "org-2": ["view", "manage", "manage_roles"],
      "team-1": ["view", "manage", "manage_roles"],
      "team-2": ["view", "manage", "manage_roles"],
    },
  });

  expect(
    await screen.findByRole("button", {
      name: "+ Workspace for Platform · Acme",
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "+ Workspace for Platform · Labs" }),
  ).toBeTruthy();
});

test("workspace creation actions add team IDs when one organization has teams with the same name", async () => {
  renderAccess({
    ...base,
    Teams: [
      { ID: "team-1", Name: "Research", Organization: "org-1" },
      { ID: "team-2", Name: "Research", Organization: "org-1" },
    ],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "team-1": ["view", "manage", "manage_roles"],
      "team-2": ["view", "manage", "manage_roles"],
    },
  });

  expect(
    await screen.findByRole("button", {
      name: "+ Workspace for Research · Acme · team-1",
    }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", {
      name: "+ Workspace for Research · Acme · team-2",
    }),
  ).toBeTruthy();
});
