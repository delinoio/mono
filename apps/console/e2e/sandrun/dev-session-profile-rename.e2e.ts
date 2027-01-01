// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import { DEV_SESSION_PROFILE_RENAME_FRESHNESS_FIXTURE } from "../../products/sandrun/e2e/dev-session-profile-rename-fixture.ts";

describe("Dev Sessions after a runner profile rename", () => {
  test("shows the new profile name when the cached list is revisited", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    // Keep the loaded list fresh however long the browser takes between the
    // two visits, so only the invalidation after the save can refetch it. With
    // the default stale time, a slow run refetches on the revisit and passes
    // without the invalidation.
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, DEV_SESSION_PROFILE_RENAME_FRESHNESS_FIXTURE);
    await app.open("/orgs/acme/sandrun/dev-sessions");
    const row = screen.getByRole("row").filter({ hasText: "msvc build" });
    await expect(
      row.getByRole("cell", "windows-dev", { exact: true }),
    ).toBeVisible();
    await app.screenshot("dev-sessions-before-profile-rename");

    // Navigate inside the app so the cached Dev Sessions list survives.
    await screen.getByRole("link", "Runner profiles").tap();
    await screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" })
      .getByRole("button", "Edit windows-dev")
      .tap();
    const dialog = screen.getByRole("dialog", "Edit windows-dev");
    await dialog.getByLabel("Name").fill("windows-dev-renamed");
    // The seeded profile is a legacy Windows profile, which the API rejects
    // unless the save also moves it to a supported guest OS.
    await dialog.getByRole("combobox", "Guest OS").tap();
    await screen.getByRole("option", "Linux", { exact: true }).tap();
    await dialog.getByLabel("Workspace path").fill("/work");
    await dialog.getByRole("combobox", "Source").tap();
    await screen
      .getByRole("option", "OwnSand base image of the guest OS", {
        exact: true,
      })
      .tap();
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    // Taps that land while the dialog exit transition runs are swallowed.
    await waitForDialogExit(browser);

    await screen.getByRole("link", "Dev sessions").tap();
    await expect(
      row.getByRole("cell", "windows-dev-renamed", { exact: true }),
    ).toBeVisible();
    await app.screenshot("dev-sessions-after-profile-rename");
  });
});
