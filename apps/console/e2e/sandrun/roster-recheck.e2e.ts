// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "../../../../packages/console-sandrun/e2e/dialog-exit.ts";
import { RosterChange } from "../../../../packages/console-sandrun/e2e/roster-recheck-change.ts";

const fixture = "/roster-recheck-fixture.html";
const removalTarget = "mock-user-lin";
const transferTarget = "mock-user-lin";

describe("Roster recheck before a confirmed action", () => {
  for (const change of Object.values(RosterChange)) {
    test(`sends no removal after a cached roster change (${change}) before the click renders`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${fixture}?view=members`);
      const body = browser.locator("body");
      const row = screen
        .getByRole("listitem")
        .filter({ hasText: removalTarget });
      await row.getByRole("button", "Remove", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Remove ${removalTarget}?`,
      );
      await expect(dialog).toBeVisible();
      await app.screenshot(`roster-recheck-removal-${change}-open`);

      await browser.evaluate(
        ([change, userId]) => {
          window.sandrunPublishRosterAndClick(
            change as RosterChange,
            userId!,
            "Remove member",
          );
          return null;
        },
        [change, removalTarget],
      );
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(body).toHaveAttribute("data-remove-requests", "0");
      await app.screenshot(`roster-recheck-removal-${change}-closed`);
    });

    test(`sends no ownership transfer after a cached roster change (${change}) before the click renders`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${fixture}?view=settings`);
      const body = browser.locator("body");
      await screen.getByRole("combobox", "New owner", { exact: true }).tap();
      await screen.getByRole("option", transferTarget, { exact: true }).tap();
      await screen.getByRole("button", "Transfer", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Make ${transferTarget} the owner?`,
      );
      await expect(dialog).toBeVisible();
      await app.screenshot(`roster-recheck-transfer-${change}-open`);

      await browser.evaluate(
        ([change, userId]) => {
          window.sandrunPublishRosterAndClick(
            change as RosterChange,
            userId!,
            "Transfer ownership",
          );
          return null;
        },
        [change, transferTarget],
      );
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await expect(body).toHaveAttribute("data-transfer-requests", "0");
      await app.screenshot(`roster-recheck-transfer-${change}-closed`);
    });
  }

  test("submits one removal for an eligible target", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${fixture}?view=members`);
    const row = screen.getByRole("listitem").filter({ hasText: removalTarget });
    await row.getByRole("button", "Remove", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", `Remove ${removalTarget}?`)
      .getByRole("button", "Remove member", { exact: true })
      .tap();
    await expect(browser.locator("body")).toHaveAttribute(
      "data-remove-requests",
      "1",
    );
  });

  test("submits one ownership transfer for an eligible target", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${fixture}?view=settings`);
    await screen.getByRole("combobox", "New owner", { exact: true }).tap();
    await screen.getByRole("option", transferTarget, { exact: true }).tap();
    await screen.getByRole("button", "Transfer", { exact: true }).tap();
    await screen
      .getByRole("alertdialog", `Make ${transferTarget} the owner?`)
      .getByRole("button", "Transfer ownership", { exact: true })
      .tap();
    await expect(browser.locator("body")).toHaveAttribute(
      "data-transfer-requests",
      "1",
    );
  });
});
