// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../products/ownsand/src/mock/mock-api.ts";
import { DUPLICATE_DEVICE_ID } from "../../products/ownsand/e2e/sandbox-device-labels-fixture.ts";

describe("sandbox device selectors", () => {
  test("tell same-named devices apart in the table, filter and create picker", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-device-labels", "true");
      return true;
    });
    await app.open("/orgs/acme/ownsand/sandboxes");
    const buildBoxLabel = `build-box-1 (${MOCK_IDS.buildBox})`;
    await expect(screen.getByRole("cell", buildBoxLabel).first()).toBeVisible();
    const buildBoxFilterLabel = `…1 · ${buildBoxLabel}`;
    const duplicateFilterLabel = `…3 · build-box-1 (${DUPLICATE_DEVICE_ID})`;

    const filter = screen.getByRole("combobox", "Device");
    await filter.tap();
    await expect(screen.getByRole("option", buildBoxFilterLabel)).toBeVisible();
    await expect(screen.getByRole("option", "studio-mac")).toBeVisible();
    await app.screenshot("sandbox-device-filter-same-names");
    await screen.getByRole("option", duplicateFilterLabel).tap();
    await expect(filter).toHaveText(duplicateFilterLabel);

    await screen.getByRole("button", "Create sandbox").tap();
    const picker = screen
      .getByRole("dialog", "Create a sandbox")
      .getByRole("combobox", "Device");
    await picker.tap();
    await expect(
      screen.getByRole("option", `build-box-1 (Online) (${MOCK_IDS.buildBox})`),
    ).toBeVisible();
    await app.screenshot("sandbox-create-device-same-names");
    await screen
      .getByRole("option", `build-box-1 (Online) (${DUPLICATE_DEVICE_ID})`)
      .tap();
    await expect(picker).toHaveText(
      `build-box-1 (Online) (${DUPLICATE_DEVICE_ID})`,
    );
  });
});
