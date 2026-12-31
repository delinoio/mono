// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("Console wide desktop layout", () => {
  test("uses full desktop viewport width for workspace shells and keeps narrow routes bounded", async ({
    app,
    browser,
    screen,
  }) => {
    for (const width of [1440, 1920]) {
      await browser.setViewport({ width, height: 1080 });

      for (const path of ["/orgs/acme/", "/orgs/acme/ownsand"]) {
        await app.open(path);
        await expect(screen.getByRole("heading", { level: 1 })).toBeVisible();

        const metrics = await browser.evaluate((_: null) => {
          const body = document.querySelector<HTMLElement>(".dui-app-body");
          const sidebar = document.querySelector<HTMLElement>(".dui-sidebar");
          const main = document.querySelector<HTMLElement>("main.dui-app-main");
          if (!body || !sidebar || !main) {
            throw new Error("Missing AppShell layout landmarks");
          }
          const bodyRect = body.getBoundingClientRect();
          const sidebarRect = sidebar.getBoundingClientRect();
          const mainRect = main.getBoundingClientRect();
          return {
            clientWidth: document.documentElement.clientWidth,
            scrollWidth: document.documentElement.scrollWidth,
            bodyWidth: Math.round(bodyRect.width),
            sidebarLeft: Math.round(sidebarRect.left),
            mainWidth: Math.round(mainRect.width),
          };
        }, null);

        expect(
          metrics.scrollWidth,
          `${path} at ${width}px has no overflow`,
        ).toBe(metrics.clientWidth);
        expect(
          metrics.bodyWidth,
          `${path} at ${width}px fills viewport width`,
        ).toBe(metrics.clientWidth);
        expect(
          metrics.sidebarLeft,
          `${path} at ${width}px aligns sidebar with topbar padding`,
        ).toBe(24);
        // 240px sidebar + 28px gap + 48px horizontal padding = 316px.
        expect(
          metrics.mainWidth,
          `${path} at ${width}px expands main beyond 1040px`,
        ).toBeGreaterThanOrEqual(metrics.clientWidth - 320);
      }
    }

    await browser.setViewport({ width: 1920, height: 1080 });
    await app.open("/orgs/does-not-exist/");
    await expect(
      screen.getByText("You do not have access to this page."),
    ).toBeVisible();
    const narrowWidth = await browser.evaluate((_: null) => {
      const main = document.querySelector<HTMLElement>(
        "main.dui-app-main-narrow",
      );
      if (!main) throw new Error("Missing narrow main landmark");
      return Math.round(main.getBoundingClientRect().width);
    }, null);
    expect(narrowWidth).toBeLessThanOrEqual(780);
  });
});
