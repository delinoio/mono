// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { DEVICE_METER_FIXTURE } from "../../products/ownsand/e2e/device-meter-fixture.ts";
import { useModuleFixture } from "../mock/module.ts";

const ACME = "0193a000-0000-7000-8000-000000000001";
const BUILD_BOX = "0193a000-0000-7000-8000-0000000000d1";

type MeterView = "list" | "detail";

interface MeterEdge {
  borderWidths: number[];
  borderStyles: string[];
  borderColor: string;
  surface: string;
  contrast: number;
  fills: { vcpu: string; memory: string; disk: string };
  fillPixels: number;
}

function measureEmptyVcpuMeter(
  browser: Browser,
  view: MeterView,
): Promise<MeterEdge> {
  return browser.evaluate((view) => {
    const parseColor = (value: string): [number, number, number, number] => {
      const match = /^rgba?\(([^)]+)\)$/.exec(value.trim());
      if (!match) throw new Error(`Unexpected color ${value}`);
      const channels = match[1]!
        .split(/[,\s/]+/)
        .filter(Boolean)
        .map(Number);
      if (
        channels.length < 3 ||
        channels.slice(0, 3).some((channel) => !Number.isFinite(channel))
      ) {
        throw new Error(`Unexpected color ${value}`);
      }
      return [channels[0]!, channels[1]!, channels[2]!, channels[3] ?? 1];
    };
    const luminance = ([red, green, blue]: [
      number,
      number,
      number,
      number,
    ]) => {
      const channels = [red, green, blue].map((channel) => {
        const value = channel / 255;
        return value <= 0.03928
          ? value / 12.92
          : ((value + 0.055) / 1.055) ** 2.4;
      });
      return (
        0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!
      );
    };

    let vcpuTrack: HTMLElement | null = null;
    let memoryFill: HTMLElement | null = null;
    let diskFill: HTMLElement | null = null;
    if (view === "list") {
      const meters = Array.from(
        document.querySelectorAll<HTMLElement>(".cell-meter"),
      );
      const meter = (text: string) =>
        meters.find(
          (candidate) =>
            candidate.querySelector(".cell-meter-text")?.textContent?.trim() ===
            text,
        );
      vcpuTrack =
        meter("0 of 12 (12 × 1)")?.querySelector<HTMLElement>(
          ".cell-meter-track",
        ) ?? null;
      memoryFill =
        meter("8 GiB of 10 GiB")?.querySelector<HTMLElement>(
          ".meter-bar-fill",
        ) ?? null;
      diskFill =
        meter("93 of 100 GiB")?.querySelector<HTMLElement>(".meter-bar-fill") ??
        null;
    } else {
      const cards = Array.from(
        document.querySelectorAll<HTMLElement>(".meter-card"),
      );
      const card = (label: string) =>
        cards.find(
          (candidate) =>
            candidate
              .querySelector(".meter-card-label")
              ?.textContent?.trim() === label,
        );
      const vcpu = card("vCPUs allocated");
      vcpuTrack = vcpu?.querySelector<HTMLElement>(".meter-bar-track") ?? null;
      memoryFill =
        card("Memory allocated")?.querySelector<HTMLElement>(
          ".meter-bar-fill",
        ) ?? null;
      diskFill =
        card("Disk allocated")?.querySelector<HTMLElement>(".meter-bar-fill") ??
        null;
    }
    if (vcpuTrack === null || memoryFill === null || diskFill === null) {
      throw new Error(`Missing ${view} allocation meter`);
    }
    const fill = vcpuTrack.querySelector<HTMLElement>(".meter-bar-fill");
    if (fill === null) throw new Error(`Missing ${view} vCPU meter fill`);

    const style = getComputedStyle(vcpuTrack);
    const borderWidths = [
      style.borderTopWidth,
      style.borderRightWidth,
      style.borderBottomWidth,
      style.borderLeftWidth,
    ].map((width) => Number.parseFloat(width));
    const borderStyles = [
      style.borderTopStyle,
      style.borderRightStyle,
      style.borderBottomStyle,
      style.borderLeftStyle,
    ];
    const borderColor = style.borderTopColor;

    let surface = "";
    for (
      let node = vcpuTrack.parentElement;
      node !== null;
      node = node.parentElement
    ) {
      const background = getComputedStyle(node).backgroundColor;
      if (parseColor(background)[3] > 0) {
        surface = background;
        break;
      }
    }
    if (surface === "") throw new Error(`Missing ${view} meter surface`);
    const [high, low] = [
      luminance(parseColor(borderColor)),
      luminance(parseColor(surface)),
    ].sort((a, b) => b - a) as [number, number];
    return {
      borderWidths,
      borderStyles,
      borderColor,
      surface,
      contrast: (high + 0.05) / (low + 0.05),
      fills: {
        vcpu: fill.style.width,
        memory: memoryFill.style.width,
        disk: diskFill.style.width,
      },
      fillPixels: fill.getBoundingClientRect().width,
    };
  }, view);
}

async function expectVisibleEmptyTrack(
  browser: Browser,
  view: MeterView,
  label: string,
) {
  const edge = await measureEmptyVcpuMeter(browser, view);
  expect(edge.fills).toEqual({ vcpu: "0%", memory: "80%", disk: "93%" });
  expect(edge.fillPixels, `${label}: vCPU fill width`).toBe(0);
  expect(
    edge.borderWidths.every((width) => width >= 1),
    `${label}: border widths ${edge.borderWidths.join(", ")}`,
  ).toBe(true);
  expect(
    edge.borderStyles.every((style) => style === "solid"),
    `${label}: border styles ${edge.borderStyles.join(", ")}`,
  ).toBe(true);
  expect(
    edge.contrast,
    `${label}: border ${edge.borderColor} on ${edge.surface}`,
  ).toBeGreaterThanOrEqual(3);
}

describe("device allocation meter empty track edge", () => {
  useModuleFixture("ownsand");

  for (const colorScheme of ["light", "dark"] as const) {
    test(`keeps the empty vCPU meter edge above 3:1 in ${colorScheme} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.emulateMedia({ colorScheme });
      await app.open("/");
      await browser.evaluate((key) => {
        sessionStorage.setItem(key, "empty-vcpu");
        return true;
      }, DEVICE_METER_FIXTURE);
      await screen.getByRole("button", { name: "Sign in with Delino" }).tap();

      await app.open(`/orgs/${ACME}/devices`);
      for (const width of [320, 1280]) {
        await browser.setViewport({ width, height: 844 });
        await expect(
          screen.getByText("0 of 12 (12 × 1)", { exact: true }),
        ).toBeVisible();
        await expect(
          screen.getByText("8 GiB of 10 GiB", { exact: true }),
        ).toBeVisible();
        await expect(
          screen.getByText("93 of 100 GiB", { exact: true }),
        ).toBeVisible();
        await expectVisibleEmptyTrack(
          browser,
          "list",
          `${colorScheme} list at ${width} px`,
        );
      }

      await app.open(`/orgs/${ACME}/devices/${BUILD_BOX}`);
      for (const width of [320, 1280]) {
        await browser.setViewport({ width, height: 844 });
        await expect(screen.getByText("0 / 12", { exact: true })).toBeVisible();
        await expect(
          screen.getByText("8 GiB / 10 GiB", { exact: true }),
        ).toBeVisible();
        await expect(
          screen.getByText("93 of 100 GiB", { exact: true }),
        ).toBeVisible();
        await expectVisibleEmptyTrack(
          browser,
          "detail",
          `${colorScheme} detail at ${width} px`,
        );
      }
    });
  }
});
