// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

const transferTest = test.extend<{
  screenshotTransfer(name: string): Promise<void>;
}>({
  screenshotTransfer: async ({ app, browser }, use) => {
    const surfaces =
      ".dui-select-content, .dui-dialog-content, .dui-dialog-backdrop";
    await use(async (name) => {
      await expect(
        browser.locator(`:is(${surfaces})[data-starting-style]`),
      ).toHaveCount(0);
      await browser.evaluate(async (selector) => {
        await Promise.allSettled(
          Array.from(document.querySelectorAll(selector)).flatMap((element) =>
            element.getAnimations().map((animation) => animation.finished),
          ),
        );
        return null;
      }, surfaces);
      await app.screenshot(name);
    });
  },
});

describe("member pagination", () => {
  test("lists a later member and offers them for ownership transfer", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-extra-members", "198");
      return null;
    });

    await app.open(`/orgs/${MOCK_IDS.acme}/members`);
    const rows = screen.getByRole("list", "Members").getByRole("listitem");
    await expect(rows).toHaveCount(201);
    await expect(rows.last()).toHaveText(/Fixture member 198/);
    await app.screenshot("member-list-after-pagination");

    await screen.getByRole("link", "Settings").tap();
    await screen.getByRole("combobox", "New owner").tap();
    await screen.getByRole("option", "Fixture member 198").tap();
    await screen.getByRole("button", "Transfer", { exact: true }).tap();
    await expect(
      screen.getByRole("alertdialog", "Make Fixture member 198 the owner?"),
    ).toBeVisible();
  });

  transferTest(
    "updates an open transfer confirmation when a later page adds a same-name member",
    async ({ app, browser, screen, screenshotTransfer }) => {
      await app.open(
        "/member-row-identity.html?owner&collisions&hold-continuation&transfer",
      );
      const picker = screen.getByRole("combobox", "New owner");
      await picker.tap();
      await screen.getByRole("option", "Alex Kim", { exact: true }).tap();
      await screen.getByRole("button", "Transfer", { exact: true }).tap();
      await expect(
        screen.getByRole("alertdialog", "Make Alex Kim the owner?", {
          exact: true,
        }),
      ).toBeVisible();
      await screenshotTransfer("transfer-confirmation-before-continuation");

      await browser.evaluate(() => {
        window.dispatchEvent(
          new Event("ownsand-e2e-release-member-continuation"),
        );
        return null;
      });
      const dialog = screen.getByRole(
        "alertdialog",
        "Make Alex Kim (user-alex-a) the owner?",
        { exact: true },
      );
      await expect(dialog).toBeVisible();
      await screenshotTransfer("transfer-confirmation-after-continuation");
      await dialog.getByRole("button", "Transfer ownership").tap();
      await expect(dialog).toHaveCount(0);
      expect(
        await browser.evaluate(() =>
          JSON.parse(
            sessionStorage.getItem("ownsand-e2e-transfer-request") ?? "null",
          ),
        ),
      ).toEqual({ organizationId: MOCK_IDS.acme, userId: "user-alex-a" });
    },
  );

  transferTest(
    "shows distinct options and transfers to the second same-name member",
    async ({ app, browser, screen, screenshotTransfer }) => {
      await app.open("/member-row-identity.html?owner&collisions&transfer");
      await screen.getByRole("combobox", "New owner").tap();
      const first = screen.getByRole("option", "Alex Kim (user-alex-a)", {
        exact: true,
      });
      const second = screen.getByRole("option", "Alex Kim (user-alex-b)", {
        exact: true,
      });
      await expect(first).toHaveText("Alex Kim (user-alex-a)");
      await expect(second).toHaveText("Alex Kim (user-alex-b)");
      await expect(
        screen.getByRole("option", "Jun Park", { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByRole("option", "user-unnamed", { exact: true }),
      ).toBeVisible();
      await screenshotTransfer("transfer-picker-with-same-name-members");

      await second.tap();
      await screen.getByRole("button", "Transfer", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        "Make Alex Kim (user-alex-b) the owner?",
        { exact: true },
      );
      await expect(dialog).toBeVisible();
      await screenshotTransfer("transfer-confirmation-second-member");
      await dialog.getByRole("button", "Transfer ownership").tap();
      await expect(dialog).toHaveCount(0);
      expect(
        await browser.evaluate(() =>
          JSON.parse(
            sessionStorage.getItem("ownsand-e2e-transfer-request") ?? "null",
          ),
        ),
      ).toEqual({ organizationId: MOCK_IDS.acme, userId: "user-alex-b" });
    },
  );
});
