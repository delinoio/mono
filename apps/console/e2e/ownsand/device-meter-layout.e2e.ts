// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { useModuleFixture } from "../mock/module.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";
const RESOURCE_LIMITS_FIXTURE = "ownsand-e2e-device-resource-limits";
const MAX_LIMIT = "9223372036854775807";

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

async function expectMetersContained(browser: Browser, label: string) {
  for (const width of [901, 320, 1024]) {
    await browser.setViewport({ width, height: 844 });
    const layout = await meterLayout(browser);
    expect(layout, `${label} at ${width} px`).toEqual({
      documentScrollsSideways: false,
      valueOverflowsCard: false,
      valueOutsideCard: false,
      cardOutsideViewport: false,
    });
  }
}

describe("device allocation meters", () => {
  useModuleFixture("ownsand");
  test("contain the int64 maximum memory and disk limits at narrow and intermediate widths", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/");
    await browser.setViewport({ width: 901, height: 844 });
    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "normal");
      return true;
    }, RESOURCE_LIMITS_FIXTURE);
    await screen.getByRole("button", { name: "Sign in with Delino" }).tap();
    await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
    await expect(
      screen.getByText("4 GiB / 4 GiB", { exact: true }),
    ).toBeVisible();
    await expect(
      screen.getByText("0 of 100 GiB", { exact: true }),
    ).toBeVisible();
    await expectMetersContained(browser, "normal limits");

    await browser.evaluate((key) => {
      sessionStorage.setItem(key, "max");
      return true;
    }, RESOURCE_LIMITS_FIXTURE);
    await browser.reload();

    const memoryValue = screen.getByText(`4 GiB / 9007199254740992.0 GiB`, {
      exact: true,
    });
    const diskValue = screen.getByText(`0 of ${MAX_LIMIT} GiB`, {
      exact: true,
    });
    await expect(memoryValue).toBeVisible();
    await expect(diskValue).toBeVisible();
    await expectMetersContained(browser, "maximum limits");
  });
});
