// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type Directory, workspaceLabels } from "./operations";
import { Workspace } from "./workspace";

let directory: Directory;

beforeEach(() => {
  directory = {
    Actor: "alice",
    Organizations: [{ ID: "org-1", Name: "Default" }],
    Teams: [
      { ID: "team-1", Name: "Default", Organization: "org-1" },
      { ID: "team-2", Name: "Lab", Organization: "org-1" },
    ],
    Workspaces: [
      { ID: "w1", Name: "Default", Team: "team-1" },
      { ID: "w2", Name: "Default", Team: "team-2" },
      { ID: "w3", Name: "Staging", Team: "team-1" },
    ],
    Permissions: { w1: ["view"], w2: ["view"], w3: ["view"] },
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(action === "identity.list" ? directory : []),
    });
  });
});

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

const optionLabels = () =>
  within(screen.getByRole("combobox", { name: "Workspace" }))
    .getAllByRole("option")
    .map((option) => option.textContent);

const open = async () => {
  window.history.replaceState(null, "", "#!/access/scopes");
  render(
    <Workspace session={{ ID: "s" }} onReset={rs.fn()} onSignOut={rs.fn()} />,
  );
  await screen.findByRole("heading", { name: /^Workspaces/ });
};

test("the picker and the Workspaces list name the team of each workspace", async () => {
  await open();

  const heading = screen.getByRole("heading", { name: /^Workspaces/ });
  expect(optionLabels()).toEqual([
    "Default · Default",
    "Default · Lab",
    "Staging",
  ]);
  const list = within(heading.closest("article")!);
  expect(list.getAllByText("Team · Default")).toHaveLength(2);
  expect(list.getByText("Team · Lab")).toBeTruthy();
});

test("Access adds team IDs to workspace rows when one organization has teams with the same name", async () => {
  directory = {
    Actor: "alice",
    Organizations: [{ ID: "org-1", Name: "Acme" }],
    Teams: [
      { ID: "team-1", Name: "Research", Organization: "org-1" },
      { ID: "team-2", Name: "Research", Organization: "org-1" },
    ],
    Workspaces: [
      { ID: "w1", Name: "Default", Team: "team-1" },
      { ID: "w2", Name: "Default", Team: "team-2" },
    ],
    Permissions: { w1: ["view"], w2: ["view"] },
  };
  await open();

  const teams = within(
    screen.getByRole("heading", { name: /^Teams/ }).closest("article")!,
  );
  expect(teams.getAllByText("Research")).toHaveLength(2);
  expect(teams.getByText("team-1")).toBeTruthy();
  expect(teams.getByText("team-2")).toBeTruthy();

  const workspaces = within(
    screen.getByRole("heading", { name: /^Workspaces/ }).closest("article")!,
  );
  expect(workspaces.getByText("Team · Research · Acme · team-1")).toBeTruthy();
  expect(workspaces.getByText("Team · Research · Acme · team-2")).toBeTruthy();
  expect(optionLabels()).toEqual([
    "Default · Research · Acme · team-1",
    "Default · Research · Acme · team-2",
  ]);
});

test("Access keeps team names without IDs when the team names are distinct", async () => {
  directory = {
    Actor: "alice",
    Organizations: [{ ID: "org-1", Name: "Acme" }],
    Teams: [
      { ID: "team-1", Name: "Research", Organization: "org-1" },
      { ID: "team-2", Name: "Support", Organization: "org-1" },
    ],
    Workspaces: [
      { ID: "w1", Name: "Default", Team: "team-1" },
      { ID: "w2", Name: "Default", Team: "team-2" },
    ],
    Permissions: { w1: ["view"], w2: ["view"] },
  };
  await open();

  const workspaces = within(
    screen.getByRole("heading", { name: /^Workspaces/ }).closest("article")!,
  );
  expect(workspaces.getByText("Team · Research")).toBeTruthy();
  expect(workspaces.getByText("Team · Support")).toBeTruthy();
  expect(optionLabels()).toEqual(["Default · Research", "Default · Support"]);
});

test("the picker names the team when workspace names differ only in collapsed whitespace", async () => {
  directory = {
    Actor: "alice",
    Teams: [
      { ID: "team-dev", Name: "Dev" },
      { ID: "team-support", Name: "Support" },
    ],
    Workspaces: [
      { ID: "wa", Name: "Design Studio", Team: "team-dev" },
      { ID: "wb", Name: "Design  Studio", Team: "team-support" },
    ],
    Permissions: { wa: ["view"], wb: ["view"] },
  };
  await open();

  const picker = screen.getByRole("combobox", { name: "Workspace" });
  expect(optionLabels()).toEqual([
    "Design Studio · Dev",
    "Design  Studio · Support",
  ]);
  expect(
    within(picker).getByRole("option", { name: "Design Studio · Dev" }),
  ).toBeTruthy();
  expect(
    within(picker).getByRole("option", { name: "Design Studio · Support" }),
  ).toBeTruthy();

  fireEvent.change(picker, { target: { value: "wb" } });
  await waitFor(() => expect((picker as HTMLSelectElement).value).toBe("wb"));
  expect(
    (picker as HTMLSelectElement).options[
      (picker as HTMLSelectElement).selectedIndex
    ]?.textContent,
  ).toBe("Design  Studio · Support");

  directory = {
    ...directory,
    Workspaces: [
      { ID: "wa", Name: "Design Studio", Team: "team-dev" },
      { ID: "wb", Name: "Design Studio", Team: "team-support" },
    ],
  };
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(optionLabels()).toEqual([
      "Design Studio · Dev",
      "Design Studio · Support",
    ]),
  );
});

test("workspace labels stay distinct when team names repeat or are hidden", () => {
  const labels = workspaceLabels({
    Actor: "alice",
    Organizations: [
      { ID: "org-1", Name: "Acme" },
      { ID: "org-2", Name: "Labs" },
    ],
    Teams: [
      { ID: "team-1", Name: "Default", Organization: "org-1" },
      { ID: "team-2", Name: "Default", Organization: "org-2" },
    ],
    Workspaces: [
      { ID: "w1", Name: "Default", Team: "team-1" },
      { ID: "w2", Name: "Default", Team: "team-2" },
      { ID: "w3", Name: "Default", Team: "hidden" },
      { ID: "w4", Name: "Twin", Team: "team-1" },
      { ID: "w5", Name: "Twin", Team: "team-1" },
    ],
  });
  expect([...labels.values()]).toEqual([
    "Default · Default · Acme",
    "Default · Default · Labs",
    "Default · hidden",
    "Twin · Default · Acme · w4",
    "Twin · Default · Acme · w5",
  ]);
});

test("the picker keeps a literal workspace name distinct from an appended ID", async () => {
  directory = {
    Actor: "alice",
    Teams: [{ ID: "team-r", Name: "Research", Organization: "org-1" }],
    Workspaces: [
      { ID: "ws2", Name: "Default", Team: "team-r" },
      { ID: "ws3", Name: "Default", Team: "team-r" },
      { ID: "ws4", Name: "Default · Research · ws2", Team: "team-r" },
    ],
    Permissions: { ws2: ["view"], ws3: ["view"], ws4: ["view"] },
  };
  await open();
  expect(optionLabels()).toEqual([
    "Default · Research · ws2",
    "Default · Research · ws3",
    "Default · Research · ws2 · ws4",
  ]);
});

test("the picker keeps a team name distinct from an appended ID", async () => {
  directory = {
    Actor: "alice",
    Organizations: [{ ID: "org-1", Name: "Default" }],
    Teams: [
      { ID: "team-r", Name: "Research", Organization: "org-1" },
      { ID: "team-rid", Name: "Research · ws2", Organization: "org-1" },
    ],
    Workspaces: [
      { ID: "ws2", Name: "Default", Team: "team-r" },
      { ID: "ws3", Name: "Default", Team: "team-r" },
      { ID: "ws4", Name: "Default", Team: "team-rid" },
    ],
    Permissions: { ws2: ["view"], ws3: ["view"], ws4: ["view"] },
  };
  await open();
  expect(optionLabels()).toEqual([
    "Default · Research · ws2",
    "Default · Research · ws3",
    "Default · Research · ws2 · ws4",
  ]);
});
