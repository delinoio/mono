// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("embedded SandRun Integrations categories", () => {
  const path = "/orgs/acme/sandrun/integrations";

  for (const { tab, category, hidden } of [
    { tab: "github", category: "GitHub", hidden: "Device pool" },
    { tab: "ownsand", category: "Device pool", hidden: "GitHub" },
  ]) {
    test(`opens and reloads the ${category} category link`, async ({
      app,
      browser,
      screen,
    }) => {
      const address = `${path}?tab=${tab}`;
      await app.open(address);

      const picker = screen.getByRole("radiogroup", "Integration category");
      const selected = picker.getByRole("radio", category, { exact: true });
      const visibleHeading = screen.getByRole("heading", category, {
        exact: true,
      });
      const hiddenHeading = screen.getByRole("heading", hidden, {
        exact: true,
      });
      await expect(selected).toHaveAttribute("aria-checked", "true");
      await expect(visibleHeading).toBeVisible();
      await expect(hiddenHeading).toHaveCount(0);

      await browser.reload();

      await expect(browser).toHaveURL(address);
      await expect(selected).toHaveAttribute("aria-checked", "true");
      await expect(visibleHeading).toBeVisible();
      await expect(hiddenHeading).toHaveCount(0);
    });
  }

  test("switches categories and keeps the other URL parameters", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${path}?from=overview&tab=unknown#details`);

    const picker = screen.getByRole("radiogroup", "Integration category");
    const allTab = picker.getByRole("radio", "All");
    const githubTab = picker.getByRole("radio", "GitHub");
    const devicesTab = picker.getByRole("radio", "Device pool");
    const github = screen.getByRole("heading", "GitHub", { exact: true });
    const devices = screen.getByRole("heading", "Device pool", { exact: true });
    const manageDevices = screen.getByRole("link", "Manage devices in OwnSand");
    await expect(allTab).toHaveAttribute("aria-checked", "true");
    await expect(github).toBeVisible();
    await expect(devices).toBeVisible();

    await githubTab.tap();
    await expect(browser).toHaveURL(`${path}?from=overview&tab=github#details`);
    await expect(githubTab).toHaveAttribute("aria-checked", "true");
    await expect(github).toBeVisible();
    await expect(devices).toHaveCount(0);

    await devicesTab.tap();
    await expect(browser).toHaveURL(
      `${path}?from=overview&tab=ownsand#details`,
    );
    await expect(devicesTab).toHaveAttribute("aria-checked", "true");
    await expect(manageDevices).toHaveAttribute(
      "href",
      "/orgs/acme/ownsand/devices",
    );
    await expect(github).toHaveCount(0);

    await allTab.tap();
    await expect(browser).toHaveURL(`${path}?from=overview#details`);
    await expect(allTab).toHaveAttribute("aria-checked", "true");
    await expect(github).toBeVisible();
    await expect(devices).toBeVisible();
  });
});
