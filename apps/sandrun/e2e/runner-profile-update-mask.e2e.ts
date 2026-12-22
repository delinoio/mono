// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { GuestOs, Priority } from "@delino/sandrun-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";

describe("mock runner profile update masks", () => {
  test("rejects absent and empty masks and accepts a name-only mask", async ({
    app,
    browser,
  }) => {
    await app.open("/runner-profile-update-mask-fixture.html");

    const rejection = {
      errorCode: Code.InvalidArgument,
      errorMessage: "invalid update_mask: must name at least one path",
      unchangedProfile: true,
      unchangedAudit: true,
    };
    await expect(browser.locator("#masks")).toHaveText(
      JSON.stringify({
        omitted: rejection,
        empty: rejection,
        name: "linux-build-new",
        githubLabel: "sandrun-linux-build-new",
        preservedUnmaskedFields: true,
        responseMatchesStored: true,
        addedOneUpdateEvent: true,
      }),
    );
  });

  test("repairs a seeded legacy profile and audits only the valid update", async ({
    app,
    browser,
  }) => {
    await app.open("/runner-profile-update-mask-fixture.html");

    await expect(browser.locator("#validation")).toHaveText(
      JSON.stringify({
        seededLegacyPath: "C:\\work\\nul.txt",
        seededGuestOs: GuestOs.WINDOWS,
        keptWindows: {
          code: Code.InvalidArgument,
          message:
            "invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source.",
        },
        relativePath: Code.InvalidArgument,
        unknownPriority: Code.InvalidArgument,
        mismatchedSource: Code.InvalidArgument,
        profileUnchanged: true,
        auditUnchanged: true,
        saved: {
          workspacePath: "/projects",
          guestOs: GuestOs.LINUX,
          priority: Priority.LOW,
          source: {
            case: "ownsandTemplateId",
            value: "0193a000-0000-7000-8000-0000000000ca",
          },
        },
        responseMatchesStored: true,
        addedOneUpdateEvent: true,
      }),
    );
    await app.screenshot("mock-runner-profile-validation");
  });
});

describe("runner profile source edits", () => {
  const baseImage = "OwnSand base image of the guest OS";
  const template = "OwnSand template";
  const savedTemplateId = "0193a000-0000-7000-8000-0000000000c9";
  const newTemplateId = "0193a000-0000-7000-8000-0000000000ca";

  for (const scenario of [
    {
      title: "reverts to the original base image",
      edit: "revert",
      paths: [],
    },
    {
      title: "renames after reverting to the original base image",
      edit: "rename",
      paths: ["name"],
      source: { case: "baseImage", value: GuestOs.LINUX },
    },
    {
      title: "switches to a template",
      edit: "switch",
      paths: ["source"],
      source: { case: "ownsandTemplateId", value: newTemplateId },
    },
    {
      title: "adds whitespace around the saved template ID",
      edit: "pad",
      paths: [],
    },
    {
      title: "uppercases the saved template ID",
      edit: "upper",
      paths: [],
    },
    {
      title: "changes the saved template ID",
      edit: "replace",
      paths: ["source"],
      source: { case: "ownsandTemplateId", value: newTemplateId },
    },
    {
      title: "changes the guest OS of a base image",
      edit: "guest-os",
      paths: ["guest_os", "source"],
      source: { case: "baseImage", value: GuestOs.MACOS },
    },
  ] as const) {
    test(scenario.title, async ({ app, browser, screen }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await browser.evaluate(() => {
        sessionStorage.setItem("sandrun.profile-update", "enabled");
        return null;
      });
      await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);

      const startsWithTemplate =
        scenario.edit === "pad" ||
        scenario.edit === "upper" ||
        scenario.edit === "replace";
      const name = "linux-build";
      const openEditor = async () => {
        await screen
          .getByRole("listitem")
          .filter({ hasText: name + " ·" })
          .getByRole("button", "Edit")
          .tap();
        return screen.getByRole("dialog", "Edit " + name);
      };
      if (startsWithTemplate) {
        // Seeded Windows profiles are the only template profiles, and the API
        // rejects them. Save a template source on a supported profile first.
        const setup = await openEditor();
        await setup.getByRole("combobox", "Source").tap();
        await screen.getByRole("option", template, { exact: true }).tap();
        await setup.getByLabel("Template ID").tap();
        await browser.keyboard.type(savedTemplateId);
        await setup.getByRole("button", "Save changes").tap();
        await expect(setup).toBeHidden();
        await waitForDialogExit(browser);
        await browser.evaluate(() => {
          window.sandrunProfileUpdates?.splice(0);
          return null;
        });
      }
      const dialog = await openEditor();
      const source = dialog.getByRole("combobox", "Source");

      if (scenario.edit === "guest-os") {
        await dialog.getByRole("combobox", "Guest OS").tap();
        await screen.getByRole("option", "macOS", { exact: true }).tap();
      } else {
        if (!startsWithTemplate) {
          await source.tap();
          await screen.getByRole("option", template, { exact: true }).tap();
        }
        await dialog.getByLabel("Template ID").tap();
        await browser.keyboard.press("ControlOrMeta+A");
        await browser.keyboard.type(
          scenario.edit === "pad"
            ? " " + savedTemplateId + " "
            : scenario.edit === "upper"
              ? " " + savedTemplateId.toUpperCase() + " "
              : newTemplateId,
        );
        if (scenario.edit === "revert" || scenario.edit === "rename") {
          await source.tap();
          await screen.getByRole("option", baseImage, { exact: true }).tap();
        }
        if (scenario.edit === "rename") {
          await dialog.getByLabel("Name").tap();
          await browser.keyboard.press("ControlOrMeta+A");
          await browser.keyboard.type("linux-build-new");
        }
      }

      await dialog.getByRole("button", "Save changes").tap();
      await expect(dialog).toBeHidden();
      const updates = await browser.evaluate(
        () => window.sandrunProfileUpdates ?? null,
      );
      expect(updates).toEqual(
        "source" in scenario
          ? [{ paths: scenario.paths, source: scenario.source }]
          : [],
      );
      await app.screenshot("profile-source-" + scenario.edit);
    });
  }

  test("offers only Linux and macOS and explains the missing Windows guest", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.profile-update", "enabled");
      return null;
    });
    await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);
    await screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" })
      .getByRole("button", "Edit")
      .tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");

    await expect(
      dialog.getByText(
        "Windows is not available yet: Windows guests cannot use the outbound networking that SandRun requires.",
      ),
    ).toBeVisible();
    await dialog.getByRole("combobox", "Guest OS").tap();
    await expect(
      screen.getByRole("option", "Linux", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByRole("option", "macOS", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByRole("option", "Windows", { exact: true }),
    ).toBeHidden();
    await app.screenshot("profile-guest-os-choices");
  });

  test("keeps a legacy Windows profile visible until it moves to a supported guest", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await browser.evaluate(() => {
      sessionStorage.setItem("sandrun.profile-update", "enabled");
      return null;
    });
    await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);
    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" });
    await expect(
      row.getByText(
        "Windows runner profiles are not supported yet, so this profile cannot run work. Edit it to use Linux or macOS, or delete it.",
      ),
    ).toBeVisible();
    await app.screenshot("profile-legacy-windows-notice");
    await row.getByRole("button", "Edit").tap();
    const dialog = screen.getByRole("dialog", "Edit windows-dev");

    await dialog.getByRole("button", "Save changes").tap();
    await expect(
      dialog.getByText(
        "Windows runner profiles are not supported yet. Select Linux or macOS.",
      ),
    ).toBeVisible();
    await app.screenshot("profile-legacy-windows-blocked");
    expect(
      await browser.evaluate(() => window.sandrunProfileUpdates ?? null),
    ).toEqual([]);

    await dialog.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "macOS", { exact: true }).tap();
    await dialog.getByLabel("Workspace path").tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("/work");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    await expect(
      screen
        .getByRole("listitem")
        .filter({ hasText: "windows-dev · Dev session · macOS" }),
    ).toBeVisible();
    const updates = await browser.evaluate(
      () => window.sandrunProfileUpdates ?? null,
    );
    expect(updates).toHaveLength(1);
    expect(updates?.[0]?.paths).toEqual(
      expect.arrayContaining(["guest_os", "workspace_path"]),
    );
  });
});
