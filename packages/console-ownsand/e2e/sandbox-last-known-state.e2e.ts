// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { lastKnownStateCases } from "./sandbox-last-known-state-fixture.ts";

describe("sandbox last-known state", () => {
  for (const { name, label } of lastKnownStateCases) {
    test(`shows the sandbox with a ${name} last-known state`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open("/");
      await screen.getByRole("button", "Sign in with Delino").tap();
      await expect(
        screen.getByRole("link", "Acme Robotics Owner"),
      ).toBeVisible();
      await browser.evaluate((scenario) => {
        sessionStorage.setItem(
          "ownsand-e2e-sandbox-last-known-state",
          scenario,
        );
        return true;
      }, name);
      await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes`);

      const row = screen.getByRole("row", /0193a000…00a4/);
      const listBadge = row.getByText(label, { exact: true });
      await expect(listBadge).toBeVisible();
      await expect(listBadge).toHaveAttribute("data-variant", "danger-subtle");
      await expect(
        screen
          .getByRole("row", /0193a000…00a1/)
          .getByText("Running", { exact: true }),
      ).toBeVisible();
      await app.screenshot(`sandbox-${name}-list`);

      await row.getByRole("link", "0193a000…00a4").tap();
      await expect(
        screen.getByRole("heading", "Sandbox", { exact: true }),
      ).toBeVisible();
      const detailBadge = screen.getByText(label, { exact: true });
      await expect(detailBadge).toBeVisible();
      await expect(detailBadge).toHaveAttribute(
        "data-variant",
        "danger-subtle",
      );
      await expect(screen.getByRole("link", "studio-mac")).toBeVisible();
      await app.screenshot(`sandbox-${name}-detail`);
    });
  }

  test("keeps long localized status badges inside mobile cards without overlapping the title", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${MOCK_IDS.acme}/sandboxes`);

    const measureCard = async (expectedStatus: string) =>
      browser.evaluate(async (statusText) => {
        await document.fonts.ready;
        const card = Array.from(
          document.querySelectorAll(".table-responsive-cards tbody tr"),
        ).find((row) => row.textContent?.includes("0193a000…00a4"));
        if (!card) throw new Error("The unreachable sandbox card is missing");
        const titleCell = card.querySelector('td[data-card-slot="title"]');
        const statusCell = card.querySelector('td[data-card-slot="status"]');
        const badge = statusCell?.querySelector(".dui-badge");
        if (!titleCell || !statusCell || !badge) {
          throw new Error("The card header cells or status badge are missing");
        }
        if (badge.textContent !== statusText) {
          throw new Error(
            `Expected status "${statusText}", got "${badge.textContent}"`,
          );
        }
        const cardRect = card.getBoundingClientRect();
        const titleRect = titleCell.getBoundingClientRect();
        const statusRect = statusCell.getBoundingClientRect();
        const badgeRect = badge.getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(badge);
        const fragments = Array.from(range.getClientRects());
        const overlapsTitle =
          titleRect.left < badgeRect.right &&
          badgeRect.left < titleRect.right &&
          titleRect.top < badgeRect.bottom &&
          badgeRect.top < titleRect.bottom;
        return {
          viewportWidth: window.innerWidth,
          clientWidth: document.documentElement.clientWidth,
          scrollWidth: document.documentElement.scrollWidth,
          badgeInCard:
            badgeRect.left >= cardRect.left &&
            badgeRect.right <= cardRect.right &&
            fragments.every(
              ({ left, right }) =>
                left >= cardRect.left && right <= cardRect.right,
            ),
          badgeInCell:
            badgeRect.left >= statusRect.left - 0.5 &&
            badgeRect.right <= statusRect.right + 0.5,
          overlapsTitle,
          lines: new Set(fragments.map(({ top }) => Math.round(top))).size,
        };
      }, expectedStatus);

    await browser.setViewport({ width: 320, height: 800 });
    await expect(
      screen.getByText("Unreachable (last running)", { exact: true }),
    ).toBeVisible();
    const en320 = await measureCard("Unreachable (last running)");
    expect(en320.viewportWidth).toBe(320);
    expect(en320.scrollWidth).toBeLessThanOrEqual(en320.clientWidth);
    expect(en320.badgeInCard).toBe(true);
    expect(en320.badgeInCell).toBe(true);
    expect(en320.overlapsTitle).toBe(false);

    // Switch to French to exercise a long localized last-known status.
    const menu = screen.getByRole("combobox", "Language");
    await menu.click();
    await screen.getByRole("option", "Français").click();
    const frenchStatus = "Injoignable (dernier état : en cours d’exécution)";
    await expect(screen.getByText(frenchStatus, { exact: true })).toBeVisible();

    const fr320 = await measureCard(frenchStatus);
    expect(fr320.viewportWidth).toBe(320);
    expect(fr320.scrollWidth).toBeLessThanOrEqual(fr320.clientWidth);
    expect(fr320.badgeInCard).toBe(true);
    expect(fr320.badgeInCell).toBe(true);
    expect(fr320.overlapsTitle).toBe(false);
    expect(fr320.lines).toBeGreaterThan(1);

    await browser.setViewport({ width: 650, height: 800 });
    const fr650 = await measureCard(frenchStatus);
    expect(fr650.viewportWidth).toBe(650);
    expect(fr650.scrollWidth).toBeLessThanOrEqual(fr650.clientWidth);
    expect(fr650.badgeInCard).toBe(true);
    expect(fr650.badgeInCell).toBe(true);
    expect(fr650.overlapsTitle).toBe(false);
  });
});
