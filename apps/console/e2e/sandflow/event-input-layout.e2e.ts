// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { CHAIN_KEY, type RunChain } from "./run-fixture.ts";

const VALUE = '{"example":true}';

const cases: { name: string; chain: RunChain; width: number }[] = [
  { name: "two-level chain at 901px", chain: "two", width: 901 },
  { name: "deep chain at 901px", chain: "deep", width: 901 },
  { name: "deep chain at 390px", chain: "deep", width: 390 },
];

describe("SandFlow nested event input", () => {
  for (const { name, chain, width } of cases) {
    test(`keeps the waiting event value readable for a ${name}`, async ({
      app,
      browser,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await app.open("/");
      await browser.evaluate(
        ({ key, value }) => {
          sessionStorage.setItem(key, value);
          return null;
        },
        { key: CHAIN_KEY, value: chain },
      );
      await app.open("/orgs/acme/sandflow");
      const field = browser.locator(".sandflow-root .timeline input.code");
      await expect(field).toBeAttached();
      await field.fill(VALUE);
      const metrics = await browser.evaluate((value) => {
        const input = document.querySelector<HTMLInputElement>(
          ".sandflow-root .timeline input.code",
        );
        if (!input) throw new Error("Missing event input");
        const style = getComputedStyle(input);
        const padding =
          parseFloat(style.paddingLeft) + parseFloat(style.paddingRight);
        const context = document.createElement("canvas").getContext("2d");
        if (!context) throw new Error("Missing 2D canvas context");
        context.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
        return {
          value: input.value,
          textSpace: input.clientWidth - padding,
          valueWidth: context.measureText(value).width,
        };
      }, VALUE);
      expect(metrics.value).toBe(VALUE);
      expect(
        metrics.textSpace,
        `${name} keeps ${VALUE} readable inside the input`,
      ).toBeGreaterThanOrEqual(Math.ceil(metrics.valueWidth));
    });
  }
});
