// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const SECRET = "INERT DEMO TEXT";

describe("one-time enrollment token copy fallback", () => {
  test("selects only the revealed token from the keyboard after a failed copy", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 320, height: 800 });
    await app.open("/");
    await browser.evaluate(() => {
      sessionStorage.setItem(
        "ownsand-e2e-credential-method",
        "ListEnrollmentTokens",
      );
      sessionStorage.setItem(
        "ownsand-e2e-credential-secret",
        "INERT DEMO TEXT",
      );
      sessionStorage.setItem("ownsand-e2e-credential-list", "release");
      sessionStorage.setItem("ownsand-e2e-credential-create", "release");
      return null;
    });
    await app.open("/orgs/acme/ownsand/enrollment-tokens");
    await screen.getByRole("button", "Create token").tap();
    const form = screen.getByRole("dialog", "Create an enrollment token");
    await form.getByRole("button", "Create token").tap();
    const result = screen.getByRole("dialog", "Your new enrollment token");
    await expect(result).toBeVisible();
    const copy = result.getByRole("button", "Copy");
    await expect(copy).toBeFocused();
    await browser.evaluate(() => {
      Object.defineProperty(navigator.clipboard, "writeText", {
        configurable: true,
        value: async () => {
          throw new Error("Clipboard denied");
        },
      });
      return null;
    });

    await browser.keyboard.press("Enter");
    await expect(
      screen.getByText("Copy failed. Select the text and copy it."),
    ).toBeVisible();
    const field = result.getByRole("textbox", "Enrollment token");
    await expect(field).toBeFocused();
    expect(
      await browser.evaluate(() => {
        const active = document.activeElement as HTMLTextAreaElement;
        return {
          tag: active.tagName,
          readOnly: active.readOnly,
          value: active.value,
        };
      }),
    ).toEqual({ tag: "TEXTAREA", readOnly: true, value: SECRET });

    await browser.keyboard.press("Tab");
    await expect(result.getByRole("button", "Done")).toBeFocused();
    await browser.keyboard.press("Shift+Tab");
    await expect(field).toBeFocused();
    await browser.keyboard.press("Shift+Tab");
    await expect(copy).toBeFocused();
    await browser.keyboard.press("Tab");
    await expect(field).toBeFocused();

    await browser.keyboard.press("ControlOrMeta+A");
    expect(
      await browser.evaluate(() => {
        const active = document.activeElement as HTMLTextAreaElement;
        return active.value.slice(active.selectionStart, active.selectionEnd);
      }),
    ).toBe(SECRET);
  });
});
