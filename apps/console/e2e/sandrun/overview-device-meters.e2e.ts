// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { OVERVIEW_METER_USAGE_FIXTURE } from "../../products/sandrun/e2e/overview-meter-usage-fixture.ts";

function measureDeviceMeters() {
  const rows = Array.from(
    document.querySelectorAll(
      'table[aria-label="Devices"] tbody tr, ul[aria-label="Devices"] > li',
    ),
  );
  return Object.fromEntries(
    rows.map((row) => {
      const name = (
        row.querySelector(".data-card-title") ?? row.querySelector("td")
      )?.textContent?.trim();
      const meters = Array.from(row.querySelectorAll(".meter-cell")).map(
        (cell) => ({
          trackWidth:
            cell.querySelector(".meter-track")?.getBoundingClientRect().width ??
            0,
          fillWidth:
            cell.querySelector(".meter-fill")?.getBoundingClientRect().width ??
            0,
        }),
      );
      return [name ?? "", meters];
    }),
  );
}

describe("Overview device usage meters", () => {
  test("draw proportional fills for nonzero allocations below one percent at narrow and wide widths", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "enabled");
      return null;
    }, OVERVIEW_METER_USAGE_FIXTURE);
    await app.open("/orgs/acme/sandrun");

    for (const width of [390, 1280]) {
      await browser.setViewport({ width, height: 900 });
      await expect(
        screen.getByRole(width <= 760 ? "list" : "table", "Devices"),
      ).toBeVisible();
      const meters = await browser.evaluate(measureDeviceMeters);
      const light = meters["light-box"] ?? [];
      const idle = meters["idle-box"] ?? [];
      const half = meters["half-box"] ?? [];
      expect(light, `light device meters at ${width}px`).toHaveLength(3);
      expect(idle, `idle device meters at ${width}px`).toHaveLength(3);
      expect(half, `half device meters at ${width}px`).toHaveLength(3);
      for (const index of [0, 1, 2]) {
        const lightMeter = light[index]!;
        const idleMeter = idle[index]!;
        const halfMeter = half[index]!;
        expect(halfMeter.trackWidth, `track at ${width}px`).toBeGreaterThan(0);
        expect(lightMeter.trackWidth).toBeCloseTo(halfMeter.trackWidth, 0);
        expect(idleMeter.fillWidth, `idle fill at ${width}px`).toBe(0);
        expect(
          lightMeter.fillWidth,
          `light fill at ${width}px`,
        ).toBeGreaterThan(0);
        expect(lightMeter.fillWidth).toBeCloseTo(
          lightMeter.trackWidth / 128,
          0,
        );
        expect(halfMeter.fillWidth).toBeCloseTo(halfMeter.trackWidth / 2, 0);
      }
    }
  });
});
