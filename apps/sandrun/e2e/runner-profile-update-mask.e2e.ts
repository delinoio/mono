// SPDX-License-Identifier: Apache-2.0
import { Code } from "@connectrpc/connect";
import { GuestOs, Priority } from "@delino/sandrun-protos/v1/common_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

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
        relativePath: Code.InvalidArgument,
        unknownPriority: Code.InvalidArgument,
        mismatchedSource: Code.InvalidArgument,
        profileUnchanged: true,
        auditUnchanged: true,
        saved: {
          workspacePath: "C:\\projects",
          guestOs: GuestOs.WINDOWS,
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
      const name = startsWithTemplate ? "windows-dev" : "linux-build";
      await screen
        .getByRole("listitem")
        .filter({ hasText: name + " ·" })
        .getByRole("button", "Edit")
        .tap();
      const dialog = screen.getByRole("dialog", "Edit " + name);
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

  test("blocks a Windows base image until a supported source is selected", async ({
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

    await dialog.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Windows", { exact: true }).tap();
    await dialog.getByRole("button", "Save changes").tap();
    await expect(
      dialog.getByText(
        "A Windows guest cannot use a base image. Select a template or choose a Linux or macOS guest.",
      ),
    ).toBeVisible();
    await app.screenshot("profile-source-windows-base-image");
    expect(
      await browser.evaluate(() => window.sandrunProfileUpdates ?? null),
    ).toEqual([]);

    // Selecting a template clears the error and saves the Windows guest OS.
    await dialog.getByRole("combobox", "Source").tap();
    await screen.getByRole("option", template, { exact: true }).tap();
    await dialog.getByLabel("Template ID").tap();
    await browser.keyboard.type(newTemplateId);
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    expect(
      await browser.evaluate(() => window.sandrunProfileUpdates ?? null),
    ).toEqual([
      {
        paths: ["guest_os", "source"],
        source: { case: "ownsandTemplateId", value: newTemplateId },
      },
    ]);
  });
});
