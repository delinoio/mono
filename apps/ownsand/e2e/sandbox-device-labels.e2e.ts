// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { DUPLICATE_DEVICE_ID } from "./sandbox-device-labels-fixture.ts";

describe("sandbox device selectors", () => {
  test("tell same-named devices apart in the filter and the create picker", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("ownsand-e2e-device-labels", "true");
      return true;
    });
    await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes`);
    await expect(screen.getByRole("cell", "build-box-1").first()).toBeVisible();

    const filter = screen.getByRole("combobox", "Device");
    await filter.tap();
    await expect(
      screen.getByRole("option", `build-box-1 (${MOCK_IDS.buildBox})`),
    ).toBeVisible();
    await expect(screen.getByRole("option", "studio-mac")).toBeVisible();
    await app.screenshot("sandbox-device-filter-same-names");
    await screen
      .getByRole("option", `build-box-1 (${DUPLICATE_DEVICE_ID})`)
      .tap();
    await expect(filter).toHaveText(`build-box-1 (${DUPLICATE_DEVICE_ID})`);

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
