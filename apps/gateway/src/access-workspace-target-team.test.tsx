// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { teamIdSuffix, teamTargetLabel } from "./operations";
import { Workspace } from "./workspace";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule that contains this selector. */
function declarations(selector: string): string {
  const marker = `${selector} {`;
  const start = css.indexOf(marker);
  expect(start).toBeGreaterThan(-1);
  const open = start + marker.length - 1;
  return css.slice(open + 1, css.indexOf("}", open));
}

const development = "0193a000-0000-7000-8000-000000000101";
const support = "0193a000-0000-7000-8000-000000000102";
const directory = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
  Teams: [
    { ID: development, Name: "Development", Organization: "org-1" },
    { ID: support, Name: "Support", Organization: "org-1" },
  ],
  Workspaces: [],
  Permissions: {
    "org-1": ["view", "manage", "manage_roles"],
    [development]: ["view", "manage", "manage_roles"],
    [support]: ["view", "manage", "manage_roles"],
  },
};

function renderAccess() {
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

// Layout is not computed in happy-dom, so this test pins the rule that wraps
// the target team label inside the compact dialog. Verified in Chromium at 320,
// 390 and 1280 px with the Development and Support teams below: the read-only
// Team ID input scrolled (scrollWidth 313/315 for clientWidth 218 at 320 px and
// 288 at 390 px), while the target team label fit inside the dialog
// (scrollWidth equals clientWidth at 246, 316 and 476 px) and its dialog image
// differed for each row at every width.
test("the workspace target team label wraps inside the dialog", () => {
  const rule = declarations(".dialog-target-team");
  expect(rule).toContain("min-width: 0;");
  expect(rule).toContain("overflow-wrap: anywhere;");
});

test("team ID suffixes keep enough trailing digits to distinguish listed teams", () => {
  expect(teamIdSuffix(directory, development)).toBe("…0101");
  expect(teamIdSuffix(directory, support)).toBe("…0102");
  expect(
    teamIdSuffix(
      {
        ...directory,
        Teams: [
          { ID: "0193a000-0000-7000-8000-000000004001", Name: "Development" },
          { ID: "0193a000-0000-7000-8000-000000005001", Name: "Support" },
        ],
      },
      "0193a000-0000-7000-8000-000000004001",
    ),
  ).toBe("…4001");
  expect(teamTargetLabel(directory, development)).toBe("Development · …0101");
});

test.each([320, 390, 1280])(
  "workspace creation names the target team and its distinguishing ID at %i px before editing",
  async (width) => {
    const originalWidth = Object.getOwnPropertyDescriptor(window, "innerWidth");
    Object.defineProperty(window, "innerWidth", {
      configurable: true,
      value: width,
    });
    try {
      renderAccess();
      const openForm = async (name: string) => {
        fireEvent.click(
          await screen.findByRole("button", {
            name: `+ Workspace for ${name}`,
          }),
        );
        const dialog = screen.getByRole("dialog", {
          name: "Create workspace",
        });
        const target = dialog.querySelector(".dialog-target-team");
        expect(target).toBeTruthy();
        const text = target!.textContent;
        const form = dialog.querySelector("form")!.textContent;
        fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
        return { text, form };
      };

      const developmentForm = await openForm("Development");
      const supportForm = await openForm("Support");
      expect(developmentForm.text).toBe("Team · Development · …0101");
      expect(supportForm.text).toBe("Team · Support · …0102");
      expect(developmentForm.form).not.toBe(supportForm.form);
    } finally {
      if (originalWidth) {
        Object.defineProperty(window, "innerWidth", originalWidth);
      }
    }
  },
);

test("top-level workspace creation updates the target team label with its selection", async () => {
  renderAccess();
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Create workspace" }),
  );
  const dialog = within(
    screen.getByRole("dialog", { name: "Create workspace" }),
  );
  const team = dialog.getByLabelText<HTMLSelectElement>("Team ID");
  expect(dialog.getByLabelText("Name")).toBeTruthy();

  fireEvent.change(team, { target: { value: development } });
  expect(dialog.getByText("Team · Development · …0101")).toBeTruthy();

  fireEvent.change(team, { target: { value: support } });
  expect(dialog.getByText("Team · Support · …0102")).toBeTruthy();
});
