// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

import { waitForDialogExit } from "../../../../packages/console-sandrun/e2e/dialog-exit.ts";
import { PROFILE_RENAME_REFRESH_FIXTURE } from "../../../../packages/console-sandrun/e2e/profile-rename-refresh-fixture.ts";

describe("runner profile rename followed by a failed list refresh", () => {
  test("shows the new name on the card and in the reopened Edit dialog", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, PROFILE_RENAME_REFRESH_FIXTURE);
    await app.open("/orgs/acme/sandrun/profiles");

    await screen
      .getByRole("listitem")
      .filter({ hasText: "linux-build ·" })
      .getByRole("button", "Edit linux-build")
      .tap();
    const dialog = screen.getByRole("dialog", "Edit linux-build");
    await dialog.getByLabel("Name").fill("linux-renamed");
    await dialog.getByRole("button", "Save changes").tap();
    await expect(dialog).toBeHidden();
    // Taps that land while the dialog exit transition runs are swallowed.
    await waitForDialogExit(browser);

    // The list read after the save failed, so only the returned profile can
    // show the new name.
    const card = screen.getByRole("listitem").filter({
      hasText: "linux-renamed ·",
    });
    await expect(card).toBeVisible();
    await expect(
      screen.getByRole("listitem").filter({ hasText: "linux-build ·" }),
    ).toBeHidden();
    await app.screenshot("profile-rename-card-after-failed-refresh");

    await card.getByRole("button", "Edit linux-renamed").tap();
    const reopened = screen.getByRole("dialog", "Edit linux-renamed");
    await expect(reopened.getByLabel("Name")).toHaveValue("linux-renamed");
    await app.screenshot("profile-rename-edit-after-failed-refresh");
  });
});
