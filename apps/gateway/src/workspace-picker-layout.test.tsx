// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { Directory } from "./operations";
import { Workspace } from "./workspace";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule with exactly this selector. */
function declarations(selector: string): string {
  const start = css.indexOf(`\n${selector} {`);
  expect(start).toBeGreaterThan(-1);
  const open = css.indexOf("{", start);
  return css.slice(open + 1, css.indexOf("}", open));
}

const longName = `Project ${"W".repeat(48)}`;
let directory: Directory;

beforeEach(() => {
  directory = {
    Actor: "alice",
    Teams: [
      { ID: "team-dev", Name: "Dev" },
      { ID: "team-support", Name: "Support" },
    ],
    Workspaces: [],
    Permissions: {},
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

async function open() {
  window.history.replaceState(null, "", "#!/access/scopes");
  render(
    <Workspace session={{ ID: "s" }} onReset={rs.fn()} onSignOut={rs.fn()} />,
  );
  await screen.findByRole("heading", { name: /^Workspaces/ });
}

const picker = () =>
  screen.getByRole("combobox", { name: "Workspace" }) as HTMLSelectElement;
const optionLabels = () =>
  within(picker())
    .getAllByRole("option")
    .map((option) => option.textContent);
const selectedLabel = () =>
  picker().options[picker().selectedIndex]?.textContent;

async function expectDistinctTeams(
  sharedName: string,
  devLabel: string,
  supportLabel: string,
) {
  directory = {
    ...directory,
    Workspaces: [
      { ID: "w-dev", Name: sharedName, Team: "team-dev" },
      { ID: "w-support", Name: sharedName, Team: "team-support" },
    ],
    Permissions: { "w-dev": ["view"], "w-support": ["view"] },
  };
  await open();

  expect(optionLabels()).toEqual([devLabel, supportLabel]);
  for (const [id, label] of [
    ["w-dev", devLabel],
    ["w-support", supportLabel],
  ] as const) {
    fireEvent.change(picker(), { target: { value: id } });
    await waitFor(() => expect(picker().value).toBe(id));
    expect(selectedLabel()).toBe(label);
  }
}

// Layout is not computed in happy-dom, so this test pins the rules that keep
// the distinguishing team visible in the closed workspace picker. Verified in
// Chromium at 1280 and 390 px with workspaces named Project + 48 W characters
// under Dev and Support: before the fix the closed picker clipped the entire
// team suffix and produced the same image for both selections; after the fix
// the picker shows "...WWWW · Dev" and "...WWWW · Support", keeping the arrow
// at the end and short labels such as Default · Dev aligned to the start.
test("the closed workspace picker shortens long workspace names from the start to keep the team visible", () => {
  const select = declarations(".workspace-picker select");
  expect(select).toContain("text-align: left;");
  expect(select).toContain("overflow: hidden;");
  expect(select).toContain("white-space: nowrap;");
  expect(select).toContain("text-overflow: ellipsis;");
  const option = declarations(".workspace-picker option");
  expect(option).toContain("direction: rtl;");
  expect(option).toContain("text-align: left;");
});

test("the closed picker keeps the team visible for a long shared workspace name", async () => {
  await expectDistinctTeams(
    longName,
    `${longName} · Dev`,
    `${longName} · Support`,
  );
});

test("the closed picker keeps the team visible for the short shared name Default", async () => {
  await expectDistinctTeams("Default", "Default · Dev", "Default · Support");
});
