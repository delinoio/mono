// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForCompactTopBar } from "./compact-top-bar.ts";

const path = "/orgs/acme/settings/permissions";

describe("Organization permissions", () => {
  test("name each permission editor with its member and product", async ({
    app,
    browser,
    screen,
  }) => {
    for (const width of [901, 760]) {
      await browser.setViewport({ width, height: 844 });
      await app.open(path);
      if (width <= 900) await waitForCompactTopBar(browser);

      await expect(
        screen.getByRole("combobox", "mock-user-member, OwnSand"),
      ).toHaveCount(1);
      await expect(
        screen.getByRole("combobox", "mock-user-member, Gateway Cloud"),
      ).toHaveCount(1);
    }
  });

  test("keep horizontal overflow inside the permission matrix", async ({
    app,
    browser,
    screen,
  }) => {
    const matrix = screen.getByRole("region", "Permissions");
    await browser.setViewport({ width: 901, height: 844 });
    await app.open(path);
    await expect(
      matrix.getByRole("combobox", "mock-user-member, Gateway Cloud"),
    ).toBeVisible();

    for (const width of [901, 900, 768, 761]) {
      await browser.setViewport({ width, height: 844 });
      if (width <= 900) await waitForCompactTopBar(browser);

      const layout = await browser.evaluate(() => {
        const region = document.querySelector<HTMLElement>(
          ".console-permissions-region",
        );
        if (!region) throw new Error("Missing permission matrix");
        window.scrollTo(10_000, 0);
        region.scrollLeft = region.scrollWidth;
        return {
          viewport: document.documentElement.clientWidth,
          document: document.documentElement.scrollWidth,
          pageScroll: window.scrollX,
          matrixScroll: region.scrollLeft,
        };
      });
      expect(layout.viewport).toBe(width);
      expect(layout.document, `${width}px document width`).toBe(width);
      expect(layout.pageScroll, `${width}px page scroll`).toBe(0);
      expect(layout.matrixScroll, `${width}px matrix scroll`).toBeGreaterThan(
        0,
      );
    }

    await browser.setViewport({ width: 760, height: 844 });
    await expect(matrix).toHaveCount(0);
    await expect(
      screen.getByRole("combobox", "mock-user-member, Gateway Cloud"),
    ).toBeVisible();
  });

  test("reach the last permission control with the keyboard", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 901, height: 844 });
    await app.open(path);
    const matrix = screen.getByRole("region", "Permissions");
    const lastRole = matrix.getByRole(
      "combobox",
      "mock-user-member, Gateway Cloud",
    );
    await expect(lastRole).toBeVisible();

    await browser.evaluate(() => {
      document
        .querySelector<HTMLElement>(".console-permissions-region")
        ?.focus();
      return null;
    });
    await expect(matrix).toBeFocused();
    for (let column = 0; column < 5; column++) {
      await browser.keyboard.press("Tab");
    }
    await expect(lastRole).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(screen.getByRole("option", "Admin")).toBeVisible();
  });

  test("scrolls the permission matrix to reveal a partially clipped focused role", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/");
    await browser.evaluate(() => {
      sessionStorage.setItem("console.memberCount", "3");
      return null;
    });

    async function matrixLayout() {
      return browser.evaluate(() => {
        const region = document.querySelector<HTMLElement>(
          ".console-permissions-region",
        );
        const active = document.activeElement;
        if (!region || !(active instanceof HTMLElement)) {
          throw new Error("Missing permission matrix or focused control");
        }
        const view = region.getBoundingClientRect();
        const item = active.getBoundingClientRect();
        return {
          scrollLeft: region.scrollLeft,
          regionLeft: view.left,
          regionRight: view.right,
          itemLeft: item.left,
          itemRight: item.right,
        };
      });
    }

    for (const width of [1088, 1100, 1115]) {
      await browser.setViewport({ width, height: 844 });
      await app.open(path);
      const firstRole = screen.getByRole("combobox", {
        name: "mock-user-member, OwnSand",
      });
      await firstRole.focus();
      await expect(firstRole).toBeFocused();
      for (let column = 0; column < 4; column++) {
        await browser.keyboard.press("Tab");
      }
      const fifthRole = screen.getByRole("combobox", {
        name: "mock-user-member, Gateway Cloud",
      });
      await expect(fifthRole).toBeFocused();

      const focused = await matrixLayout();
      expect(
        focused.scrollLeft,
        `${width}px reveals the focused role by scrolling the matrix`,
      ).toBeGreaterThan(0);
      expect(
        focused.itemLeft,
        `${width}px focused role left edge`,
      ).toBeGreaterThanOrEqual(focused.regionLeft - 1);
      expect(
        focused.itemRight,
        `${width}px focused role right edge`,
      ).toBeLessThanOrEqual(focused.regionRight + 1);

      await browser.keyboard.press("Space");
      await expect(screen.getByRole("option", "Admin")).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(fifthRole).toBeFocused();
      const closed = await matrixLayout();
      expect(closed).toMatchObject({
        scrollLeft: focused.scrollLeft,
        itemLeft: focused.itemLeft,
        itemRight: focused.itemRight,
      });

      const manual = await browser.evaluate(() => {
        const region = document.querySelector<HTMLElement>(
          ".console-permissions-region",
        );
        const active = document.activeElement;
        if (!region || !(active instanceof HTMLElement)) {
          throw new Error("Missing permission matrix or focused control");
        }
        region.scrollLeft = 0;
        const view = region.getBoundingClientRect();
        const item = active.getBoundingClientRect();
        const hiddenRight = item.right - view.right;
        region.scrollLeft = hiddenRight;
        const manualView = region.getBoundingClientRect();
        const manualItem = active.getBoundingClientRect();
        return {
          scrollLeft: region.scrollLeft,
          itemLeft: manualItem.left,
          itemRight: manualItem.right,
          regionLeft: manualView.left,
          regionRight: manualView.right,
          hiddenRight,
        };
      });
      expect(manual.hiddenRight).toBeGreaterThan(0);
      expect(manual.itemLeft).toBeGreaterThanOrEqual(manual.regionLeft - 1);
      expect(manual.itemRight).toBeLessThanOrEqual(manual.regionRight + 1);
      expect(
        Math.abs(focused.scrollLeft - manual.scrollLeft),
        `${width}px keyboard scroll matches manual scroll`,
      ).toBeLessThanOrEqual(1);
    }
  });

  test("keeps the focused permission control in place when the matrix becomes cards", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/");
    await browser.evaluate(() => {
      sessionStorage.setItem("console.memberCount", "15");
      return null;
    });

    for (const [wide, narrowed] of [
      [1280, 1270],
      [800, 790],
    ] as const) {
      await browser.setViewport({ width: wide, height: 720 });
      await app.open(path);
      const control = screen.getByRole("combobox", "mock-user-15, SandRun");
      await control.focus();
      await expect(control).toBeFocused();

      await browser.setViewport({ width: narrowed, height: 720 });
      await expect(control).toBeFocused();
      const beforeCards = await control.boundingBox();
      expect(beforeCards).not.toBeNull();

      await browser.setViewport({ width: 390, height: 720 });
      // Wait for the card layout before resolving the selector, because the
      // matrix selector has the same accessible name until React switches.
      await expect(screen.getByRole("table")).toHaveCount(0);
      const cardControl = screen.getByRole("combobox", "mock-user-15, SandRun");
      await expect(cardControl).toBeFocused();
      const afterCards = await cardControl.boundingBox();
      expect(afterCards).not.toBeNull();
      expect(
        Math.abs(afterCards!.y - beforeCards!.y),
        `${wide}px to 390px keeps the focused selector in the viewport (${beforeCards!.y} -> ${afterCards!.y})`,
      ).toBeLessThanOrEqual(1);
    }
  });

  test("reveals the focused permission control when cards become the matrix", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/");
    await browser.evaluate(() => {
      sessionStorage.setItem("console.memberCount", "15");
      return null;
    });
    await browser.setViewport({ width: 390, height: 720 });
    await app.open(path);
    const cardControl = screen.getByRole("combobox", {
      name: "mock-user-10, Gateway Cloud",
    });
    await cardControl.focus();
    await expect(cardControl).toBeFocused();
    const beforeMatrix = await cardControl.boundingBox();
    expect(beforeMatrix).not.toBeNull();

    await browser.setViewport({ width: 790, height: 720 });
    await expect(screen.getByRole("table")).toHaveCount(1);
    const matrixControl = screen.getByRole("combobox", {
      name: "mock-user-10, Gateway Cloud",
    });
    await expect(matrixControl).toBeFocused();
    const layout = await browser.evaluate(() => {
      const region = document.querySelector<HTMLElement>(
        ".console-permissions-region",
      );
      const active = document.activeElement;
      if (!region || !(active instanceof HTMLElement)) {
        throw new Error("Missing permission matrix or focused control");
      }
      const view = region.getBoundingClientRect();
      const item = active.getBoundingClientRect();
      return {
        scrollLeft: region.scrollLeft,
        regionLeft: view.left,
        regionRight: view.right,
        itemLeft: item.left,
        itemRight: item.right,
        itemTop: item.top,
      };
    });
    expect(layout.scrollLeft).toBeGreaterThan(0);
    expect(layout.itemLeft).toBeGreaterThanOrEqual(layout.regionLeft - 1);
    expect(layout.itemRight).toBeLessThanOrEqual(layout.regionRight + 1);
    expect(
      Math.abs(layout.itemTop - beforeMatrix!.y),
      `390px to 790px keeps the focused selector in the viewport (${beforeMatrix!.y} -> ${layout.itemTop})`,
    ).toBeLessThanOrEqual(1);
  });
});
