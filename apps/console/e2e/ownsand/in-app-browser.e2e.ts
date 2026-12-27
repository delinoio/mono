// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("ownsand");

describe("in-app browser", () => {
  test("keeps the snapshot tab when opening from Naver", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "Android NAVER(inapp; search)",
      });
    });
    await app.open("/orgs/acme/snapshots?tab=templates");

    const dialog = screen.getByRole("dialog", "Open in browser");
    const { host } = new URL(await browser.url());

    await expect(dialog.getByRole("link", "Open in browser")).toHaveAttribute(
      "href",
      `intent://${host}/orgs/acme/snapshots?tab=templates#Intent;scheme=http;package=com.android.chrome;end`,
    );
  });
});
