// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("in-app browser", () => {
  const path = "/ko/?tab=a%20b#guide";
  const label = "외부 브라우저로 열기";

  test.beforeEach(async ({ app, browser, screen }) => {
    await browser.setViewport({ width: 390, height: 844 });
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value:
          "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) Mobile KAKAOTALK 25.0",
      });
    });
    // Chromium has no KakaoTalk handler. The page must finish loading even
    // when the automatic launch is blocked.
    await app.open(path);
    await screen.getByRole("dialog", label).waitFor();
  });

  test("offers the full Korean page address for a manual retry", async ({
    browser,
    screen,
  }) => {
    const address = new URL(path, await browser.url()).href;
    const link = screen.getByRole("dialog", label).getByRole("link", label);

    await expect(link).toHaveAttribute(
      "href",
      "kakaotalk://web/openExternal?url=" + encodeURIComponent(address),
    );
  });

  test("continues on the same page after dismissal", async ({
    browser,
    screen,
  }) => {
    const dialog = screen.getByRole("dialog", label);
    await dialog.getByRole("button", "여기서 계속하기").click();

    await expect(dialog).toBeHidden();
    await expect(screen.getByRole("main")).toBeVisible();
    await expect(browser).toHaveURL(path);
  });
});
