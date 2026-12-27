// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("sandcrew");

describe("in-app browser", () => {
  test("keeps the chat destination when opening from KakaoTalk", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Object.defineProperty(navigator, "userAgent", {
        value: "iPhone KAKAOTALK 25.0",
      });
    });
    await app.open("/orgs/acme/sessions/chat-1");

    const dialog = screen.getByRole("dialog", "Open in browser");
    const address = new URL("/orgs/acme/sessions/chat-1", await browser.url());

    await expect(dialog.getByRole("link", "Open in browser")).toHaveAttribute(
      "href",
      "kakaotalk://web/openExternal?url=" + encodeURIComponent(address.href),
    );
  });
});
