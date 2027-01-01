// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  GetAlertSettingsResponseSchema,
  GetAutoTopUpSettingsResponseSchema,
  GetBalanceResponseSchema,
  GetSubscriptionResponseSchema,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import {
  ListLinkedOrganizationsResponseSchema,
  ListUsageSummaryResponseSchema,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

async function interceptAccount(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  const responses: Record<string, Uint8Array> = {
    GetBillingAccount: toBinary(
      GetBillingAccountResponseSchema,
      create(GetBillingAccountResponseSchema, {
        billingAccount: {
          billingAccountId: ACCOUNT_ID,
          name: "Acme Robotics",
          callerRole: BillingAccountRole.OWNER,
        },
      }),
    ),
    GetAutoTopUpSettings: toBinary(
      GetAutoTopUpSettingsResponseSchema,
      create(GetAutoTopUpSettingsResponseSchema, {
        settings: {
          enabled: true,
          thresholdUsdMicros: 10_000_000n,
          amountUsdMicros: 25_000_000n,
          monthlyCapUsdMicros: 100_000_000n,
          consecutiveFailures: 0,
          monthToDateUsdMicros: 0n,
        },
      }),
    ),
    GetAlertSettings: toBinary(
      GetAlertSettingsResponseSchema,
      create(GetAlertSettingsResponseSchema, {
        settings: { lowBalanceThresholdUsdMicros: 10_000_000n },
      }),
    ),
    GetSubscription: toBinary(
      GetSubscriptionResponseSchema,
      create(GetSubscriptionResponseSchema, {
        subscription: { status: SubscriptionStatus.ACTIVE },
      }),
    ),
    GetBalance: toBinary(
      GetBalanceResponseSchema,
      create(GetBalanceResponseSchema, { balanceUsdMicros: 50_000_000n }),
    ),
    ListUsageSummary: toBinary(
      ListUsageSummaryResponseSchema,
      create(ListUsageSummaryResponseSchema, {}),
    ),
    ListLinkedOrganizations: toBinary(
      ListLinkedOrganizationsResponseSchema,
      create(ListLinkedOrganizationsResponseSchema, {}),
    ),
  };
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const method = new URL(route.request.url).pathname.split("/").pop() ?? "";
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
}

/**
 * Reads the painted colors of the sidebar link with the exact visible label.
 * The function runs in the page, so it cannot read module-level values.
 */
function readSidebarLink({
  text,
  colorToken,
  backgroundToken,
}: {
  text: string;
  colorToken: string;
  backgroundToken: string;
}) {
  const link = Array.from(
    document.querySelectorAll<HTMLAnchorElement>(".dui-sidebar a"),
  ).find((anchor) => (anchor.textContent ?? "").trim() === text);
  if (link === undefined) return null;

  const probe = document.createElement("span");
  document.body.append(probe);
  const tokenColor = (token: string) => {
    probe.style.color = `var(${token})`;
    return getComputedStyle(probe).color;
  };
  const expectedColor = tokenColor(colorToken);
  const expectedBackground = tokenColor(backgroundToken);
  probe.remove();

  type Rgba = { r: number; g: number; b: number; a: number };
  const parse = (value: string): Rgba => {
    const channels = (value.match(/-?\d*\.?\d+/g) ?? []).map(Number);
    if (channels.length < 3) throw new Error(`Unexpected color ${value}`);
    return {
      r: channels[0]!,
      g: channels[1]!,
      b: channels[2]!,
      a: channels[3] ?? 1,
    };
  };
  const style = getComputedStyle(link);
  const foreground = parse(style.color);
  const layers: Rgba[] = [];
  for (let node: Element | null = link; node; node = node.parentElement) {
    const layer = parse(getComputedStyle(node).backgroundColor);
    if (layer.a > 0) layers.push(layer);
  }
  let surface: Rgba = { r: 0, g: 0, b: 0, a: 1 };
  for (let index = layers.length - 1; index >= 0; index -= 1) {
    const layer = layers[index]!;
    surface = {
      r: layer.r * layer.a + surface.r * (1 - layer.a),
      g: layer.g * layer.a + surface.g * (1 - layer.a),
      b: layer.b * layer.a + surface.b * (1 - layer.a),
      a: 1,
    };
  }
  const expectedForeground = parse(expectedColor);
  const expectedSurface = parse(expectedBackground);
  const luminance = ({ r, g, b }: Rgba) => {
    const channels = [r, g, b].map((value) => {
      const channel = value / 255;
      return channel <= 0.03928
        ? channel / 12.92
        : ((channel + 0.055) / 1.055) ** 2.4;
    });
    return (
      0.2126 * channels[0]! + 0.7152 * channels[1]! + 0.0722 * channels[2]!
    );
  };
  const first = luminance(foreground);
  const second = luminance(surface);
  return {
    color: style.color,
    background: `rgb(${Math.round(surface.r)}, ${Math.round(surface.g)}, ${Math.round(surface.b)})`,
    expectedColor,
    expectedBackground,
    colorMatches:
      Math.abs(foreground.r - expectedForeground.r) < 0.5 &&
      Math.abs(foreground.g - expectedForeground.g) < 0.5 &&
      Math.abs(foreground.b - expectedForeground.b) < 0.5,
    backgroundMatches:
      Math.abs(surface.r - expectedSurface.r) < 0.5 &&
      Math.abs(surface.g - expectedSurface.g) < 0.5 &&
      Math.abs(surface.b - expectedSurface.b) < 0.5,
    contrast:
      (Math.max(first, second) + 0.05) / (Math.min(first, second) + 0.05),
    decoration: style.textDecorationLine,
    current: link.getAttribute("aria-current") === "page",
    hovered: link.matches(":hover"),
  };
}

describe("sidebar link contrast", () => {
  for (const colorScheme of ["light", "dark"] as const) {
    test(`keeps selected and hovered links readable in ${colorScheme} mode`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.emulateMedia({ colorScheme });
      await interceptAccount(browser, app.baseUrl);
      await browser.setViewport({ width: 1280, height: 800 });
      await app.open(ACCOUNT_PATH);

      const nav = screen.getByRole("navigation", {
        name: "Billing account sections",
      });
      const selected = nav.getByRole("link", { name: "Overview" });
      const usage = nav.getByRole("link", { name: "Usage" });
      await expect(selected).toBeVisible();
      await expect(usage).toBeVisible();

      await expect
        .poll(async () => {
          const state = await browser.evaluate(readSidebarLink, {
            text: "Overview",
            colorToken: "--dui-color-accent-graphic",
            backgroundToken: "--dui-color-surface",
          });
          return state?.colorMatches === true && state.backgroundMatches;
        })
        .toBe(true);
      const selectedColors = await browser.evaluate(readSidebarLink, {
        text: "Overview",
        colorToken: "--dui-color-accent-graphic",
        backgroundToken: "--dui-color-surface",
      });
      expect(selectedColors?.contrast).toBeGreaterThanOrEqual(4.5);
      expect(selectedColors?.decoration).toBe("none");
      expect(selectedColors?.current).toBe(true);
      expect(selectedColors?.hovered).toBe(false);

      await expect
        .poll(async () => {
          const state = await browser.evaluate(readSidebarLink, {
            text: "Usage",
            colorToken: "--dui-color-text-muted",
            backgroundToken: "--dui-color-canvas",
          });
          return state?.colorMatches === true && state.backgroundMatches;
        })
        .toBe(true);
      const restingColors = await browser.evaluate(readSidebarLink, {
        text: "Usage",
        colorToken: "--dui-color-text-muted",
        backgroundToken: "--dui-color-canvas",
      });
      expect(restingColors?.contrast).toBeGreaterThanOrEqual(4.5);
      expect(restingColors?.decoration).toBe("none");
      expect(restingColors?.current).toBe(false);
      expect(restingColors?.hovered).toBe(false);

      await usage.hover();
      await expect
        .poll(async () => {
          const state = await browser.evaluate(readSidebarLink, {
            text: "Usage",
            colorToken: "--dui-color-text",
            backgroundToken: "--dui-color-neutral-hover",
          });
          return (
            state?.colorMatches === true &&
            state.backgroundMatches &&
            state.hovered
          );
        })
        .toBe(true);
      const hoveredColors = await browser.evaluate(readSidebarLink, {
        text: "Usage",
        colorToken: "--dui-color-text",
        backgroundToken: "--dui-color-neutral-hover",
      });
      expect(hoveredColors?.contrast).toBeGreaterThanOrEqual(4.5);
      expect(hoveredColors?.decoration).toBe("none");
      expect(hoveredColors?.hovered).toBe(true);
    });
  }
});
