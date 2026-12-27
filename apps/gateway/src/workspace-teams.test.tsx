// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import { type Directory, workspaceLabels } from "./operations";
import { Workspace } from "./workspace";

const directory: Directory = {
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

beforeEach(() => {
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

test("the picker and the Workspaces list name the team of each workspace", async () => {
  window.history.replaceState(null, "", "#!/access/scopes");
  render(
    <Workspace session={{ ID: "s" }} onReset={rs.fn()} onSignOut={rs.fn()} />,
  );

  const heading = await screen.findByRole("heading", { name: /^Workspaces/ });
  const picker = screen.getByRole("combobox", { name: "Workspace" });
  expect(
    within(picker)
      .getAllByRole("option")
      .map((option) => option.textContent),
  ).toEqual(["Default · Default", "Default · Lab", "Staging"]);
  const list = within(heading.closest("article")!);
  expect(list.getAllByText("Team · Default")).toHaveLength(2);
  expect(list.getByText("Team · Lab")).toBeTruthy();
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
