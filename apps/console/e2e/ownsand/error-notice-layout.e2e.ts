// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { useModuleFixture } from "../mock/module.ts";

useModuleFixture("ownsand");

const ACME = "0193a000-0000-7000-8000-000000000001";
const API_KEYS = `/orgs/${ACME}/api-keys`;
const SHORT_WORD = "W".repeat(12);
const LONG_WORD = "W".repeat(40);

type NoticeLayout = {
  found: boolean;
  documentFits: boolean;
  noticeFits: boolean;
  textFits: boolean;
  lines: number;
  dialogOverflow: number;
};

/**
 * Measures an error notice and its text against the page or the dialog content
 * box. A long unbroken server message can widen the page or make the dialog
 * scroll sideways.
 */
function noticeLayout(
  browser: Browser,
  inDialog: boolean,
): Promise<NoticeLayout> {
  return browser.evaluate((dialogMode: boolean) => {
    const failed: NoticeLayout = {
      found: false,
      documentFits: false,
      noticeFits: false,
      textFits: false,
      lines: 0,
      dialogOverflow: 0,
    };
    const root = dialogMode
      ? document.querySelector<HTMLElement>('[role="dialog"]')
      : document.documentElement;
    const notice = root?.querySelector<HTMLElement>(".notice.notice-error");
    const paragraph = notice?.querySelector<HTMLElement>("p");
    if (!root || !notice || !paragraph) return failed;
    const doc = document.documentElement;
    const dialogBox = dialogMode ? root.getBoundingClientRect() : null;
    const dialogStyle = dialogMode ? getComputedStyle(root) : null;
    const boundsLeft = dialogBox
      ? dialogBox.left +
        root.clientLeft +
        Number.parseFloat(dialogStyle!.paddingLeft)
      : 0;
    const boundsRight = dialogBox
      ? dialogBox.left +
        root.clientLeft +
        root.clientWidth -
        Number.parseFloat(dialogStyle!.paddingRight)
      : doc.clientWidth;
    const noticeBox = notice.getBoundingClientRect();
    const noticeStyle = getComputedStyle(notice);
    const noticeLeft =
      noticeBox.left +
      notice.clientLeft +
      Number.parseFloat(noticeStyle.paddingLeft);
    const noticeRight =
      noticeBox.left +
      notice.clientLeft +
      notice.clientWidth -
      Number.parseFloat(noticeStyle.paddingRight);
    const range = document.createRange();
    range.selectNodeContents(paragraph);
    const fragments = Array.from(range.getClientRects()).filter(
      (rect) => rect.width > 0 && rect.height > 0,
    );
    return {
      found: true,
      documentFits: doc.scrollWidth <= doc.clientWidth,
      noticeFits:
        noticeBox.left >= boundsLeft - 0.5 &&
        noticeBox.right <= boundsRight + 0.5,
      textFits:
        fragments.length > 0 &&
        fragments.every(
          (rect) =>
            rect.left >= noticeLeft - 0.5 && rect.right <= noticeRight + 0.5,
        ),
      lines: new Set(fragments.map((rect) => Math.round(rect.top))).size,
      dialogOverflow: dialogMode ? root.scrollWidth - root.clientWidth : 0,
    };
  }, inDialog);
}

describe("service error notice layout", () => {
  for (const width of [320, 390]) {
    test(`wraps long service errors inside page and dialog notices at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("heading", "Organizations", { level: 1 }),
      ).toBeVisible();
      for (const word of [LONG_WORD, SHORT_WORD]) {
        const message = `Unknown name ${word}`;
        await app.open("/");
        await browser.evaluate((text) => {
          sessionStorage.setItem("ownsand-e2e-api-key-list-error", text);
          sessionStorage.setItem("ownsand-e2e-api-key-create-error", text);
          return null;
        }, message);
        await app.open(API_KEYS);

        await expect(screen.getByText(message, { exact: true })).toBeVisible();
        const pageContext = `${width} px page with ${word.length}-character word`;
        const page = await noticeLayout(browser, false);
        expect(page.found, pageContext).toBe(true);
        expect(page.documentFits, pageContext).toBe(true);
        expect(page.noticeFits, pageContext).toBe(true);
        expect(page.textFits, pageContext).toBe(true);
        if (word === LONG_WORD) {
          expect(page.lines, `${pageContext} wraps`).toBeGreaterThan(1);
        }

        await screen.getByRole("button", "Create API key").tap();
        const dialog = screen.getByRole("dialog", "Create an API key");
        await dialog.getByLabel("Name").fill(word);
        await dialog.getByRole("button", "Create key").tap();
        await expect(dialog.getByText(message, { exact: true })).toBeVisible();

        const dialogContext = `${width} px dialog with ${word.length}-character word`;
        const inside = await noticeLayout(browser, true);
        expect(inside.found, dialogContext).toBe(true);
        expect(inside.documentFits, dialogContext).toBe(true);
        expect(inside.noticeFits, dialogContext).toBe(true);
        expect(inside.textFits, dialogContext).toBe(true);
        expect(inside.dialogOverflow, dialogContext).toBeLessThanOrEqual(0.5);
        if (word === LONG_WORD) {
          expect(inside.lines, `${dialogContext} wraps`).toBeGreaterThan(1);
        }
      }
    });
  }
});
