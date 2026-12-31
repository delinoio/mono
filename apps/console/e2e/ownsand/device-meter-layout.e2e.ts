// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { useModuleFixture } from "../mock/module.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";
const DISK_LIMIT_FIXTURE = "ownsand-e2e-device-disk-limit";
const MAX_DISK_LIMIT = "9223372036854775807";

interface MeterLayout {
  documentScrollsSideways: boolean;
  valueOverflowsCard: boolean;
  valueOutsideCard: boolean;
  cardOutsideViewport: boolean;
}

function meterLayout(browser: Browser): Promise<MeterLayout> {
  return browser.evaluate(() => {
    const doc = document.documentElement;
    let valueOverflowsCard = false;
    let valueOutsideCard = false;
    let cardOutsideViewport = false;
    for (const card of document.querySelectorAll(".meter-card")) {
      const value = card.querySelector(".meter-card-value");
      if (!(value instanceof HTMLElement)) continue;
      const cardBox = card.getBoundingClientRect();
      const valueBox = value.getBoundingClientRect();
      valueOverflowsCard ||= value.scrollWidth > value.clientWidth + 0.5;
      valueOutsideCard ||=
        valueBox.left < cardBox.left - 0.5 ||
        valueBox.right > cardBox.right + 0.5;
      cardOutsideViewport ||=
        cardBox.left < -0.5 || cardBox.right > doc.clientWidth + 0.5;
    }
    return {
      documentScrollsSideways: doc.scrollWidth > doc.clientWidth,
      valueOverflowsCard,
      valueOutsideCard,
      cardOutsideViewport,
    };
  });
}

describe("device allocation meters", () => {
  useModuleFixture("ownsand");
  test("contain the int64 maximum disk limit at narrow and intermediate widths", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "100");
      return true;
    }, DISK_LIMIT_FIXTURE);
    await screen.getByRole("button", { name: "Sign in with Delino" }).tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
    await expect(
      screen.getByText("0 of 100 GiB", { exact: true }),
    ).toBeVisible();

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "max");
      return true;
    }, DISK_LIMIT_FIXTURE);
    await browser.reload();

    const diskValue = screen.getByText(`0 of ${MAX_DISK_LIMIT} GiB`, {
      exact: true,
    });
    await expect(diskValue).toBeVisible();
    for (const width of [320, 901, 1024]) {
      await browser.setViewport({ width, height: 844 });
      await expect(diskValue).toBeVisible();
      const layout = await meterLayout(browser);
      expect(layout, `allocation meters at ${width} px`).toEqual({
        documentScrollsSideways: false,
        valueOverflowsCard: false,
        valueOutsideCard: false,
        cardOutsideViewport: false,
      });
    }
  });
});
