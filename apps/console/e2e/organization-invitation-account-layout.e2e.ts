// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import messages from "../i18n/messages/en.json";

const INVITATION_ID = "018f0c1a-2b3c-7d4e-8f90-123456789abc";

const IDENTIFIERS = [12, 24, 36, 48].map((length) => ({
  length,
  userId: "id".padEnd(length, "x"),
}));

type AccountLayout = {
  found: boolean;
  text: string;
  documentFits: boolean;
  valueOverflow: number;
  valueHeightOverflow: number;
  valueFits: boolean;
  fragmentsFit: boolean;
};

/**
 * Measures the signed-in account identifier against its account row. The
 * identifier must wrap inside the row instead of being clipped with an ellipsis.
 */
function accountLayout(browser: Browser): Promise<AccountLayout> {
  return browser.evaluate((): AccountLayout => {
    const failed: AccountLayout = {
      found: false,
      text: "",
      documentFits: false,
      valueOverflow: 0,
      valueHeightOverflow: 0,
      valueFits: false,
      fragmentsFit: false,
    };
    const account = document.querySelector<HTMLElement>(
      ".console-invite-account",
    );
    const value = account?.querySelector<HTMLElement>(
      ".console-invite-account-value",
    );
    if (!account || !value) return failed;
    const style = getComputedStyle(account);
    const box = account.getBoundingClientRect();
    const contentLeft =
      box.left + account.clientLeft + Number.parseFloat(style.paddingLeft);
    const contentRight =
      box.left +
      account.clientLeft +
      account.clientWidth -
      Number.parseFloat(style.paddingRight);
    const valueBox = value.getBoundingClientRect();
    const range = document.createRange();
    range.selectNodeContents(value);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    return {
      found: true,
      text: value.textContent?.trim() ?? "",
      documentFits:
        document.documentElement.scrollWidth <=
        document.documentElement.clientWidth,
      valueOverflow: value.scrollWidth - value.clientWidth,
      valueHeightOverflow: value.scrollHeight - value.clientHeight,
      valueFits:
        valueBox.left >= contentLeft - 0.5 &&
        valueBox.right <= contentRight + 0.5 &&
        valueBox.top >= box.top - 0.5 &&
        valueBox.bottom <= box.bottom + 0.5,
      fragmentsFit:
        fragments.length > 0 &&
        fragments.every(
          (rect) =>
            rect.left >= contentLeft - 0.5 && rect.right <= contentRight + 0.5,
        ),
    };
  });
}

describe("organization invitation account layout", () => {
  for (const width of [320, 1152]) {
    for (const { length, userId } of IDENTIFIERS) {
      test(`shows the full ${length}-character account identifier at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await browser.setViewport({ width, height: 844 });
        await app.open("/");
        await browser.evaluate((value) => {
          sessionStorage.setItem("console.viewerUserId", value);
          return null;
        }, userId);
        await app.open(`/invite/${INVITATION_ID}`);
        await expect(
          screen.getByRole("heading", { name: messages.inviteTitle, level: 1 }),
        ).toBeVisible();
        await expect(
          screen.getByText(messages.signedInAs, { exact: true }),
        ).toBeVisible();
        await expect(screen.getByText(userId, { exact: true })).toBeVisible();
        await expect(
          screen.getByRole("button", { name: messages.accept }),
        ).toBeVisible();

        const layout = await accountLayout(browser);
        const context = `${length} characters at ${width}px`;

        expect(layout.found, `${context}: account row exists`).toBe(true);
        expect(layout.text, `${context}: full identifier is rendered`).toBe(
          userId,
        );
        expect(layout.documentFits, `${context}: page fits viewport`).toBe(
          true,
        );
        expect(
          layout.valueOverflow,
          `${context}: identifier does not scroll sideways`,
        ).toBeLessThanOrEqual(0.5);
        expect(
          layout.valueHeightOverflow,
          `${context}: identifier does not scroll vertically`,
        ).toBeLessThanOrEqual(0.5);
        expect(
          layout.valueFits,
          `${context}: identifier box stays inside the account row`,
        ).toBe(true);
        expect(
          layout.fragmentsFit,
          `${context}: identifier stays inside the account row`,
        ).toBe(true);
      });
    }
  }
});
