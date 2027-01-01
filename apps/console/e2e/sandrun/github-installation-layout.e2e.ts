// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { waitForCompactTopBar } from "../compact-top-bar.ts";
import { expect } from "e2e";

import { waitForDialogExit } from "../../products/sandrun/e2e/dialog-exit.ts";
import {
  GITHUB_INSTALLATION_LAYOUT_FIXTURE,
  LONG_GITHUB_LOGIN,
  LONG_RUNNER_GROUP_NAME,
} from "../../products/sandrun/e2e/github-installation-layout-fixture.ts";

const TITLE = `${LONG_GITHUB_LOGIN} · Active`;

describe("GitHub installation rows", () => {
  test("fit the long login, state and actions on narrow screens", async ({
    app,
    browser,
    screen,
  }) => {
    const list = screen.getByRole("list", "GitHub installations");
    const row = list.getByRole("listitem").filter({ hasText: TITLE });
    const measure = () =>
      browser.evaluate((titleText) => {
        const list = document.querySelector(
          'ul[aria-label="GitHub installations"]',
        );
        const title = Array.from(
          list?.querySelectorAll(".list-title") ?? [],
        ).find((title) => title.textContent === titleText);
        const column = title?.closest(".list-main");
        const row = title?.closest("li");
        const meta = column?.querySelector(".github-installation-meta");
        if (!list || !title?.firstChild || !column || !row || !meta) {
          throw new Error("Missing GitHub installation row");
        }

        const range = document.createRange();
        range.selectNodeContents(title);
        const fragments = Array.from(range.getClientRects());
        const metaRange = document.createRange();
        metaRange.selectNodeContents(meta);
        const metaFragments = Array.from(metaRange.getClientRects());
        const actions = Array.from(row.querySelectorAll("button"), (button) =>
          button.getBoundingClientRect(),
        );
        const inside = (rect: DOMRect, box: DOMRect) =>
          rect.left >= box.left &&
          rect.right <= box.right &&
          rect.top >= box.top &&
          rect.bottom <= box.bottom;
        const listBox = list.getBoundingClientRect();
        const columnBox = column.getBoundingClientRect();
        return {
          titleLines: new Set(fragments.map((rect) => rect.top)).size,
          titleFits: fragments.every(
            (rect) =>
              rect.width > 0 &&
              rect.height > 0 &&
              inside(rect, listBox) &&
              inside(rect, columnBox),
          ),
          actionCount: actions.length,
          actionsIntact: Array.from(row.querySelectorAll("button")).every(
            (button) =>
              button.getClientRects().length === 1 &&
              button.getBoundingClientRect().height <= 40,
          ),
          actionsFit: actions.every(
            (action) =>
              action.width > 0 && action.height > 0 && inside(action, listBox),
          ),
          clearsActions: fragments.every((rect) =>
            actions.every(
              (action) =>
                rect.right <= action.left ||
                rect.left >= action.right ||
                rect.bottom <= action.top ||
                rect.top >= action.bottom,
            ),
          ),
          metaText: meta.textContent ?? "",
          metaLines: new Set(metaFragments.map((rect) => rect.top)).size,
          metaFits: metaFragments.every(
            (rect) =>
              rect.width > 0 &&
              rect.height > 0 &&
              inside(rect, listBox) &&
              inside(rect, columnBox),
          ),
          documentFits:
            document.documentElement.scrollWidth ===
            document.documentElement.clientWidth,
        };
      }, TITLE);

    const scrollRowIntoView = () =>
      browser.evaluate((titleText) => {
        Array.from(
          document.querySelectorAll('ul[aria-label="GitHub installations"] li'),
        )
          .find((item) => item.textContent?.includes(titleText))
          ?.scrollIntoView({ block: "center" });
        return null;
      }, TITLE);

    await browser.setViewport({ width: 1280, height: 844 });
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, GITHUB_INSTALLATION_LAYOUT_FIXTURE);
    await app.open("/orgs/acme/sandrun/integrations");
    await expect(list.getByText(TITLE, { exact: true })).toBeVisible();
    await expect(
      row.getByRole("button", `Change runner group for ${LONG_GITHUB_LOGIN}`, {
        exact: true,
      }),
    ).toBeVisible();
    const wide = await measure();
    expect(wide.titleFits, "wide: title fits").toBe(true);
    expect(wide.metaText).toContain(`Runner group: ${LONG_RUNNER_GROUP_NAME}`);
    expect(wide.metaFits, "wide: runner group fits").toBe(true);
    expect(wide.actionCount).toBe(2);
    expect(wide.actionsFit, "wide: actions fit").toBe(true);
    expect(wide.clearsActions, "wide: title clears actions").toBe(true);
    await scrollRowIntoView();
    await app.screenshot("github-installation-row-1280");

    // An ordinary login keeps the title and both actions on one line.
    const ordinary = await browser.evaluate(() => {
      const item = Array.from(
        document.querySelectorAll('ul[aria-label="GitHub installations"] li'),
      ).find((item) => item.textContent?.includes("acme-robotics-2 · Active"));
      const column = item?.querySelector(".list-main")?.getBoundingClientRect();
      const buttons = Array.from(item?.querySelectorAll("button") ?? [], (b) =>
        b.getBoundingClientRect(),
      );
      return {
        buttons: buttons.length,
        sameLine:
          column !== undefined &&
          buttons.every(
            (b) => b.top >= column.top && b.bottom <= column.bottom,
          ),
      };
    });
    expect(ordinary.buttons, "wide: ordinary row actions").toBe(2);
    expect(ordinary.sameLine, "wide: ordinary row stays on one line").toBe(
      true,
    );

    await browser.setViewport({ width: 320, height: 844 });
    await waitForCompactTopBar(browser);
    await expect(list.getByText(TITLE, { exact: true })).toBeVisible();
    const narrow = await measure();
    expect(narrow.titleLines, "narrow: login wraps").toBeGreaterThan(1);
    expect(narrow.titleFits, "narrow: title fits").toBe(true);
    expect(narrow.metaLines, "narrow: runner group wraps").toBeGreaterThan(1);
    expect(narrow.metaFits, "narrow: runner group fits").toBe(true);
    expect(narrow.actionCount).toBe(2);
    expect(narrow.actionsFit, "narrow: actions fit").toBe(true);
    expect(narrow.actionsIntact, "narrow: action labels stay whole").toBe(true);
    expect(narrow.clearsActions, "narrow: title clears actions").toBe(true);
    expect(narrow.documentFits, "narrow: document fits").toBe(true);
    await scrollRowIntoView();
    await app.screenshot("github-installation-row-320");

    // Both actions stay operable by pointer and by keyboard.
    const change = screen.getByRole(
      "dialog",
      `Change the runner group for ${LONG_GITHUB_LOGIN}`,
    );
    await row
      .getByRole("button", `Change runner group for ${LONG_GITHUB_LOGIN}`, {
        exact: true,
      })
      .tap();
    await expect(change).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(change).toBeHidden();
    await waitForDialogExit(browser);

    const unlink = screen.getByRole(
      "alertdialog",
      `Unlink ${LONG_GITHUB_LOGIN}?`,
    );
    await row.getByRole("button", "Unlink", { exact: true }).tap();
    await expect(unlink).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(unlink).toBeHidden();

    await browser.evaluate((titleText) => {
      const row = Array.from(
        document.querySelectorAll('ul[aria-label="GitHub installations"] li'),
      ).find((item) => item.textContent?.includes(titleText));
      row?.querySelector("button")?.focus();
      return null;
    }, TITLE);
    await browser.keyboard.press("Tab");
    await expect(
      row.getByRole("button", "Unlink", { exact: true }),
    ).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(unlink).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(unlink).toBeHidden();

    // A member sees the same long login without management actions.
    await app.open("/orgs/northwind/sandrun/integrations");
    await expect(list.getByText(TITLE, { exact: true })).toBeVisible();
    const member = await measure();
    expect(member.titleLines, "member: login wraps").toBeGreaterThan(1);
    expect(member.titleFits, "member: title fits").toBe(true);
    expect(member.metaLines, "member: runner group wraps").toBeGreaterThan(1);
    expect(member.metaFits, "member: runner group fits").toBe(true);
    expect(member.actionCount).toBe(0);
    expect(member.documentFits, "member: document fits").toBe(true);
  });
});
