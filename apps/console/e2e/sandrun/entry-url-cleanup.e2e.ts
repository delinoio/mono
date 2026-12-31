// SPDX-License-Identifier: Apache-2.0

import { beforeEach, describe, test, type WebFixtures } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";

describe("entry URL cleanup", () => {
  useModuleFixture("sandrun");
  beforeEach(async ({ app, browser, screen }) => {
    await browser.addInitScript(() => {
      performance.mark("entry-history", {
        detail: { url: location.href, length: history.length },
      });
    });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
  });

  async function expectAddress(
    browser: WebFixtures["browser"],
    url: string,
    initialUrl: string,
  ) {
    const address = await browser.evaluate(() => ({
      url: location.href,
      length: history.length,
      entry: (
        performance.getEntriesByName("entry-history")[0] as PerformanceMark
      ).detail as { url: string; length: number },
    }));
    expect(address.url).toBe(url);
    expect(address.entry).toEqual({
      url: initialUrl,
      length: address.length,
    });
  }

  for (const slashes of [1, 2, 3]) {
    test(`preserves ${slashes} leading slashes in GitHub setup`, async ({
      app,
      browser,
      screen,
    }) => {
      const setup = `${app.baseUrl}${"/".repeat(slashes)}github/setup`;
      const callback = `${setup}?installation_id=51000001&code=e2e_code&state=mock-state#return`;
      await app.open(callback);
      await expect(
        screen.getByRole("combobox", "SandRun organization"),
      ).toBeVisible();
      await expectAddress(browser, `${setup}#return`, callback);
      await app.screenshot("github-setup-query-cleared");
    });

    test(`preserves ${slashes} leading slashes in an invitation`, async ({
      app,
      browser,
      screen,
    }) => {
      const invitation = `${app.baseUrl}${"/".repeat(slashes)}invitations/accept?source=fixture`;
      const initialUrl = `${invitation}#secret=sri_fixture_invalid`;
      await app.open(initialUrl);
      const join = screen.getByRole("button", "Join organization");
      await expect(join).toBeVisible();
      await expectAddress(browser, invitation, initialUrl);
      await join.tap();
      const error = screen.getByText(
        "This item was not found, or you no longer have access to it.",
      );
      await expect(error).toBeVisible();
      await app.screenshot("sandrun-before-replacement");
      await browser.evaluate(() => {
        location.replace("#secret=sri_mock_contoso_invitation");
        return null;
      });
      await expect(error).toBeHidden();
      await expectAddress(browser, invitation, initialUrl);
      await app.screenshot("sandrun-after-replacement");
      await join.tap();
      await expect(screen.getByRole("combobox", "Organization")).toContainText(
        "Contoso",
      );
    });
  }
});
