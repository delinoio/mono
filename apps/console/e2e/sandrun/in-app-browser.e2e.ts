// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("sandrun");

describe("in-app browser", () => {
  test("keeps the integrations tab when opening from Facebook", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "Android [FB_IAB/FB4A;FBAV/1.0]",
      });
    });
    await app.open("/orgs/acme/integrations?tab=github");

    const dialog = screen.getByRole("dialog", "Open in browser");
    const { host } = new URL(await browser.url());

    await expect(dialog.getByRole("link", "Open in browser")).toHaveAttribute(
      "href",
      `intent://${host}/orgs/acme/integrations?tab=github#Intent;scheme=http;package=com.android.chrome;end`,
    );
  });
});
