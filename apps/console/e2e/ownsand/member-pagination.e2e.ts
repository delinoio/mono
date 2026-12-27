// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { Code } from "@connectrpc/connect";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-ownsand/src/mock/mock-api.ts";

useModuleFixture("ownsand");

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
    await screen.getByRole("radio", "Danger Zone").tap();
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

  transferTest(
    "keeps options distinct when a name equals a generated label and transfers to that member",
    async ({ app, browser, screen, screenshotTransfer }) => {
      await app.open(
        "/member-row-identity.html?owner&collisions&transfer&lookalike",
      );
      await screen.getByRole("combobox", "New owner").tap();
      const labels = [
        "Alex Kim (user-alex-a) (user-alex-a)",
        "Alex Kim (user-alex-b)",
        "Alex Kim (user-alex-a) (user-alex-c)",
      ];
      for (const label of labels) {
        await expect(
          screen.getByRole("option", label, { exact: true }),
        ).toBeVisible();
      }
      await screenshotTransfer("transfer-picker-with-label-lookalike");

      await screen.getByRole("option", labels[2]!, { exact: true }).tap();
      await screen.getByRole("button", "Transfer", { exact: true }).tap();
      const dialog = screen.getByRole(
        "alertdialog",
        `Make ${labels[2]} the owner?`,
        { exact: true },
      );
      await expect(dialog).toBeVisible();
      await screenshotTransfer("transfer-confirmation-label-lookalike");
      await dialog.getByRole("button", "Transfer ownership").tap();
      await expect(dialog).toHaveCount(0);
      expect(
        await browser.evaluate(() =>
          JSON.parse(
            sessionStorage.getItem("ownsand-e2e-transfer-request") ?? "null",
          ),
        ),
      ).toEqual({ organizationId: MOCK_IDS.acme, userId: "user-alex-c" });
    },
  );
});

const ownershipTest = test.extend<{
  openSettings(error?: Code): Promise<void>;
}>({
  openSettings: async ({ app, browser, screen }, use) => {
    await use(async (error) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate((code) => {
        sessionStorage.setItem("ownsand-e2e-refresh-list", "ListMembers");
        if (code !== null) {
          sessionStorage.setItem("ownsand-e2e-refresh-error", String(code));
        }
        return null;
      }, error ?? null);
      await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`);
    });
  },
});

describe("ownership roster errors", () => {
  ownershipTest(
    "retries a failed first load from Settings",
    async ({ app, browser, openSettings, screen }) => {
      await openSettings(Code.Internal);
      const error = screen.getByText("Something went wrong. Try again.");
      const retry = screen.getByRole("button", "Try again");
      const picker = screen.getByRole("combobox", "New owner");
      const deletion = screen.getByRole("button", "Delete organization");
      await expect(error).toBeVisible();
      await expect(retry).toBeVisible();
      await expect(picker).toBeHidden();
      await expect(deletion).toBeVisible();
      await deletion.scrollIntoView();
      await app.screenshot("ownership-roster-first-load-error");

      await browser.evaluate(() => {
        sessionStorage.removeItem("ownsand-e2e-refresh-error");
        return null;
      });
      await retry.tap();
      await expect(error).toBeHidden();
      await picker.tap();
      await expect(screen.getByRole("option", "Jun Park")).toBeVisible();
      await app.screenshot("ownership-roster-first-load-recovered");
    },
  );

  ownershipTest(
    "keeps the selected owner and deletion available after a failed refresh",
    async ({ app, browser, openSettings, screen }) => {
      await openSettings();
      const picker = screen.getByRole("combobox", "New owner");
      await picker.tap();
      const candidate = screen.getByRole("option", "Jun Park");
      await candidate.tap();
      await expect(candidate).toBeHidden();

      await browser.evaluate(async (code) => {
        sessionStorage.setItem("ownsand-e2e-refresh-error", String(code));
        // Treat the cached roster as stale when React Query handles the event.
        const now = Date.now;
        Date.now = () => now() + 11_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          await Promise.resolve();
        } finally {
          Date.now = now;
        }
        return null;
      }, Code.Internal);

      const error = screen.getByText(/The last refresh failed/);
      const retry = screen.getByRole("button", "Try again");
      const deletion = screen.getByRole("button", "Delete organization");
      await expect(error).toBeVisible();
      await expect(retry).toBeVisible();
      await expect(picker).toHaveText("Jun Park");
      await expect(
        screen.getByRole("button", "Transfer", { exact: true }),
      ).toBeEnabled();
      await expect(deletion).toBeEnabled();
      await deletion.scrollIntoView();
      await app.screenshot("ownership-roster-refresh-error");

      await browser.evaluate(() => {
        sessionStorage.removeItem("ownsand-e2e-refresh-error");
        return null;
      });
      await retry.tap();
      await expect(error).toBeHidden();
      await expect(picker).toHaveText("Jun Park");
      await app.screenshot("ownership-roster-refresh-recovered");
    },
  );
});
