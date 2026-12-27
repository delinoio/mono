// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-sandrun/src/mock/mock-api.ts";
import { waitForDialogExit } from "../../../../packages/console-sandrun/e2e/dialog-exit.ts";
import { OWN_SAND_CAPACITY_FIXTURE } from "../../../../packages/console-sandrun/e2e/ownsand-capacity-fixture.ts";

useModuleFixture("sandrun");

describe("capacity after replacing a rejected API key", () => {
  test("recovers on the same link with a valid key", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, OWN_SAND_CAPACITY_FIXTURE);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await screen.getByRole("link", "Acme Robotics Owner").tap();
    const pool = screen.getByRole("region", "Device pool");
    await expect(pool.getByText("build-box", { exact: true })).toBeVisible();

    const acmeLinkId = () =>
      browser.evaluate(
        () => window.sandrunOwnSandCapacityFixture!.acmeLinkId() ?? null,
      );
    const acmeReads = () =>
      browser.evaluate(
        () => window.sandrunOwnSandCapacityFixture!.capacityReads.acme,
      );
    const replaceKey = async (key: string) => {
      await screen.getByRole("button", "Replace API key").tap();
      const replace = screen.getByRole("dialog", "Replace the API key");
      await replace.getByLabel("OwnSand API key").fill(key);
      await replace.getByRole("button", "Replace key").tap();
      await expect(replace).toBeHidden();
      await waitForDialogExit(browser);
    };
    const overview = screen.getByRole("link", "Overview", { exact: true });
    const banner = screen.getByRole("alert", "OwnSand link");

    // Make OwnSand reject the next key, so the link becomes invalid.
    await browser.evaluate(() => {
      window.sandrunOwnSandCapacityFixture!.rejectApiKey();
      return null;
    });
    await screen.getByRole("link", "Integrations", { exact: true }).tap();
    await replaceKey("osk_rejected_fixture");
    await overview.tap();
    await expect(banner).toBeVisible();

    // A valid replacement updates the invalid link and makes it active again.
    await pool.getByRole("link", "Go to integrations").tap();
    await expect(
      screen.getByText("Invalid", { exact: true }).first(),
    ).toBeVisible();
    const rejectedReads = await acmeReads();
    await replaceKey("osk_capacity_fixture");
    expect(await acmeLinkId()).toBe(MOCK_IDS.ownsandAcmeLink);
    await expect(
      screen.getByText("Active", { exact: true }).first(),
    ).toBeVisible();
    await expect(screen.getByText("Invalid", { exact: true })).toHaveCount(0);
    await expect(banner).toHaveCount(0);

    await overview.tap();
    await expect(pool.getByText("build-box", { exact: true })).toBeVisible();
    await expect(pool.getByRole("link", "Go to integrations")).toHaveCount(0);
    // The pool shows a new read of the recovered link, not a cached answer.
    await expect.poll(acmeReads).toBeGreaterThan(rejectedReads);
    // The device pool is below the fold.
    await browser.evaluate(() => {
      document
        .querySelector('a[href*="/devices"]')
        ?.scrollIntoView({ block: "center" });
      return null;
    });
    await app.screenshot("capacity-recovered-overview");
  });
});
