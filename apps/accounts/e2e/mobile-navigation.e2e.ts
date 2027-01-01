// SPDX-License-Identifier: Apache-2.0
import { setTimeout as delay } from "node:timers/promises";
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
const SELECTED_LINK = '.dui-sidebar a[aria-current="page"]';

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

async function expectSelectedLinkInView(browser: Browser, label: string) {
  await expect(browser.locator(SELECTED_LINK)).toContainText(label);
  await expect
    .poll(() =>
      browser.evaluate((selector) => {
        const link = document.querySelector(selector);
        const strip = link?.closest(".dui-sidebar-groups");
        if (!link || !strip) return false;
        const item = link.getBoundingClientRect();
        const visible = strip.getBoundingClientRect();
        // Scroll offsets can round to a whole CSS pixel.
        return (
          item.left >= Math.max(0, visible.left - 1) &&
          item.right <= Math.min(window.innerWidth, visible.right + 1)
        );
      }, SELECTED_LINK),
    )
    .toBe(true);
  expect(await browser.evaluate(() => window.scrollY)).toBe(0);
}

describe("phone navigation strip", () => {
  for (const [label, path] of [
    ["Settings", `${ACCOUNT_PATH}/settings`],
    ["Overview", ACCOUNT_PATH],
    ["Preferences", "/account/preferences"],
  ] as const) {
    test(`shows the selected ${label} item on a page load`, async ({
      app,
      browser,
    }) => {
      await interceptAccount(browser, app.baseUrl);
      await browser.setViewport({ width: 320, height: 640 });
      await app.open(path);
      await expectSelectedLinkInView(browser, label);
      await app.screenshot(`phone-navigation-${label.toLowerCase()}`);
    });
  }

  test("keeps the selected Settings item visible as the sidebar collapses", async ({
    app,
    browser,
  }) => {
    await interceptAccount(browser, app.baseUrl);
    await browser.setViewport({ width: 1024, height: 640 });
    await app.open(`${ACCOUNT_PATH}/settings`);
    await expect(browser.locator(SELECTED_LINK)).toContainText("Settings");

    for (const width of [390, 320]) {
      await browser.setViewport({ width, height: 640 });
      await expectSelectedLinkInView(browser, "Settings");
    }

    await browser.reload();
    await expectSelectedLinkInView(browser, "Settings");
  });

  for (const [width, label, section, heading] of [
    [760, "Usage", "usage", "Usage"],
    [360, "Organizations", "organizations", "Linked organizations"],
  ] as const) {
    test(`reveals the focused ${label} sidebar label before activation at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await interceptAccount(browser, app.baseUrl);
      await browser.setViewport({ width, height: 480 });
      await app.open(`${ACCOUNT_PATH}/settings`);
      await expect(browser.locator(SELECTED_LINK)).toContainText("Settings");

      await screen.getByRole("link", { name: "Delino Accounts" }).focus();
      const target = screen.getByRole("link", { name: label });
      for (let attempt = 0; attempt < 20; attempt += 1) {
        await browser.keyboard.press("Tab");
        const focused = await browser.evaluate(() => {
          const active = document.activeElement;
          return active instanceof HTMLElement &&
            active.closest(".dui-sidebar-groups")
            ? (active.textContent?.trim() ?? "")
            : null;
        });
        if (focused === label) break;
      }
      await expect(target).toBeFocused();
      // Let any deferred layout adjustment settle before reading the bounds.
      await delay(800);

      const layout = await browser.evaluate(() => {
        const active = document.activeElement;
        const strip =
          active instanceof HTMLElement
            ? active.closest(".dui-sidebar-groups")
            : null;
        const text =
          active instanceof HTMLElement ? active.querySelector("span") : null;
        if (!(strip instanceof HTMLElement) || !(text instanceof HTMLElement))
          return null;
        const visible = strip.getBoundingClientRect();
        const bounds = text.getBoundingClientRect();
        return {
          selected:
            strip
              .querySelector('a[aria-current="page"]')
              ?.textContent?.trim() ?? null,
          visibleLeft: Math.max(0, visible.left),
          visibleRight: Math.min(window.innerWidth, visible.right),
          textLeft: bounds.left,
          textRight: bounds.right,
        };
      });
      expect(layout).not.toBeNull();
      expect(layout?.selected).toBe("Settings");
      // Scroll offsets can round to a whole CSS pixel.
      expect(layout?.textLeft).toBeGreaterThanOrEqual(
        (layout?.visibleLeft ?? 0) - 1,
      );
      expect(layout?.textRight).toBeLessThanOrEqual(
        (layout?.visibleRight ?? 0) + 1,
      );

      await browser.keyboard.press("Enter");
      await expect(browser).toHaveURL(
        new RegExp(`/billing/${ACCOUNT_ID}/${section}$`),
      );
      await expect(
        screen.getByRole("heading", { level: 1, name: heading }),
      ).toBeVisible();
    });
  }
});

describe("sidebar link focus outline", () => {
  for (const [width, label] of [
    [320, "Profile"],
    [500, "Profile"],
    [760, "Profile"],
    [1280, "Profile"],
    [320, "Settings"],
  ] as const) {
    test(`keeps the keyboard focus outline inside the sidebar scroll container at ${width} px for ${label}`, async ({
      app,
      browser,
      screen,
    }) => {
      await interceptAccount(browser, app.baseUrl);
      await browser.setViewport({ width, height: 800 });
      await app.open(ACCOUNT_PATH);

      const nav = screen.getByRole("navigation", {
        name: "Billing account sections",
      });
      const home = nav.getByRole("link", { name: "Home" });
      await home.focus();
      for (let attempt = 0; attempt < 30; attempt += 1) {
        await browser.keyboard.press("Tab");
        const focused = await browser.evaluate(() => {
          const active = document.activeElement;
          return active instanceof HTMLElement &&
            active.closest(".dui-sidebar-groups")
            ? (active.textContent?.trim() ?? "")
            : null;
        });
        if (focused === label) break;
      }
      await expect(nav.getByRole("link", { name: label })).toBeFocused();
      // Let the strip reveal finish before measuring layout.
      await delay(800);

      const geometry = await browser.evaluate(() => {
        const active = document.activeElement;
        if (!(active instanceof HTMLElement)) return null;
        const style = getComputedStyle(active);
        const outlineWidth = Number.parseFloat(style.outlineWidth);
        const outlineOffset = Number.parseFloat(style.outlineOffset);
        const rect = active.getBoundingClientRect();
        const outline = {
          left: rect.left - outlineOffset - outlineWidth,
          right: rect.right + outlineOffset + outlineWidth,
          top: rect.top - outlineOffset - outlineWidth,
          bottom: rect.bottom + outlineOffset + outlineWidth,
        };
        let clipper = active.parentElement;
        while (clipper) {
          const overflow = getComputedStyle(clipper);
          if (
            overflow.overflowX !== "visible" ||
            overflow.overflowY !== "visible"
          ) {
            break;
          }
          clipper = clipper.parentElement;
        }
        if (!clipper) return null;
        const bounds = clipper.getBoundingClientRect();
        const clip = {
          left: bounds.left + clipper.clientLeft,
          top: bounds.top + clipper.clientTop,
          right: bounds.left + clipper.clientLeft + clipper.clientWidth,
          bottom: bounds.top + clipper.clientTop + clipper.clientHeight,
        };
        return {
          label: active.textContent?.trim() ?? "",
          outlineStyle: style.outlineStyle,
          outlineWidth,
          outlineOffset,
          outline,
          clip,
        };
      });

      expect(geometry).not.toBeNull();
      expect(geometry?.label).toBe(label);
      expect(geometry?.outlineStyle).toBe("solid");
      expect(geometry?.outlineWidth).toBeGreaterThan(0);
      const outline = geometry?.outline;
      const clip = geometry?.clip;
      // Scroll offsets and subpixel layout can round by a fraction of a pixel.
      expect(outline?.left, "left outline edge").toBeGreaterThanOrEqual(
        (clip?.left ?? 0) - 0.5,
      );
      expect(outline?.right, "right outline edge").toBeLessThanOrEqual(
        (clip?.right ?? 0) + 0.5,
      );
      expect(outline?.top, "top outline edge").toBeGreaterThanOrEqual(
        (clip?.top ?? 0) - 0.5,
      );
      expect(outline?.bottom, "bottom outline edge").toBeLessThanOrEqual(
        (clip?.bottom ?? 0) + 0.5,
      );
    });
  }
});
