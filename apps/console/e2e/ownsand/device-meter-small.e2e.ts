// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { DEVICE_METER_FIXTURE } from "../../products/ownsand/e2e/device-meter-fixture.ts";
import { useModuleFixture } from "../mock/module.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";

interface FillMeasurement {
  width: string;
  minWidth: string;
  pixels: number;
}

function measureListFills(browser: Browser): Promise<FillMeasurement[]> {
  return browser.evaluate(() => {
    const link = Array.from(document.querySelectorAll("a")).find(
      (candidate) => candidate.textContent?.trim() === "build-box-1",
    );
    const row = link?.closest("tr");
    if (row == null) throw new Error("Missing build-box-1 row");
    return Array.from(row.querySelectorAll<HTMLElement>(".meter-bar-fill")).map(
      (fill) => ({
        width: fill.style.width,
        minWidth: fill.style.minWidth,
        pixels: fill.getBoundingClientRect().width,
      }),
    );
  });
}

function measureDetailFills(browser: Browser): Promise<FillMeasurement[]> {
  return browser.evaluate(() => {
    const grid = document.querySelector(".meter-grid");
    if (grid == null) throw new Error("Missing device meter grid");
    return Array.from(
      grid.querySelectorAll<HTMLElement>(".meter-bar-fill"),
    ).map((fill) => ({
      width: fill.style.width,
      minWidth: fill.style.minWidth,
      pixels: fill.getBoundingClientRect().width,
    }));
  });
}

function expectSmallFills(fills: FillMeasurement[], label: string) {
  expect(fills, label).toHaveLength(3);
  for (const fill of fills) {
    expect(fill.width, label).toBe("0.78125%");
    expect(fill.minWidth, label).toBe("1px");
    expect(
      fill.pixels,
      `${label}: meter fill width ${fill.pixels} px`,
    ).toBeGreaterThan(0);
  }
}

describe("small nonzero device allocation meters", () => {
  useModuleFixture("ownsand");

  test("draw all three reported small allocations in the list and detail meters", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "small-nonzero");
      return true;
    }, DEVICE_METER_FIXTURE);
    await screen.getByRole("button", { name: "Sign in with Delino" }).tap();

    await app.open(`/orgs/${ACME}/devices`);
    for (const width of [320, 1280]) {
      await browser.setViewport({ width, height: 844 });
      await expect(
        screen.getByText("1 of 128 (128 × 1)", { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByText("8 MiB of 1 GiB", { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByText("1 of 128 GiB", { exact: true }),
      ).toBeVisible();
      expectSmallFills(await measureListFills(browser), `list at ${width} px`);
    }

    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
    for (const width of [320, 1280]) {
      await browser.setViewport({ width, height: 844 });
      await expect(screen.getByText("1 / 128", { exact: true })).toBeVisible();
      await expect(
        screen.getByText("8 MiB / 1 GiB", { exact: true }),
      ).toBeVisible();
      await expect(
        screen.getByText("1 of 128 GiB", { exact: true }),
      ).toBeVisible();
      expectSmallFills(
        await measureDetailFills(browser),
        `detail at ${width} px`,
      );
    }
  });
});
