// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  GetAccountDeletionStatusResponseSchema,
  GetPreferencesResponseSchema,
} from "@delino/accounts-protos/v1/account_pb";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  BillingStatus,
  BillingStatusReason,
  ListLinkedOrganizationsResponseSchema,
  ServiceId,
} from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
// A name without break opportunities after its prefix.
const LONG_NAME = `Billing QA Café – ${"N".repeat(80)}`;

async function intercept(
  browser: Browser,
  appOrigin: string,
  personalBillingLinked = false,
) {
  await seedFixtureSession(browser, appOrigin);
  const responses: Record<string, Uint8Array> = {
    GetBillingAccount: toBinary(
      GetBillingAccountResponseSchema,
      create(GetBillingAccountResponseSchema, {
        billingAccount: {
          billingAccountId: ACCOUNT_ID,
          name: LONG_NAME,
          callerRole: BillingAccountRole.OWNER,
        },
      }),
    ),
    GetAccountDeletionStatus: toBinary(
      GetAccountDeletionStatusResponseSchema,
      create(GetAccountDeletionStatusResponseSchema, {
        canDelete: false,
        personalBillingLinked,
        blockingBillingAccounts: personalBillingLinked
          ? []
          : [{ billingAccountId: ACCOUNT_ID, name: LONG_NAME }],
      }),
    ),
    GetPreferences: toBinary(
      GetPreferencesResponseSchema,
      create(GetPreferencesResponseSchema, { preferences: {} }),
    ),
    ListLinkedOrganizations: toBinary(
      ListLinkedOrganizationsResponseSchema,
      create(ListLinkedOrganizationsResponseSchema, {
        linkedOrganizations: [
          {
            organizationId: "suspended-team-id",
            organizationName: "Suspended team",
            organizationSlug: "suspended-team",
            service: ServiceId.OWNSAND,
            status: {
              status: BillingStatus.SUSPENDED,
              reason: BillingStatusReason.NO_ACTIVE_SUBSCRIPTION,
            },
          },
          {
            organizationId: "active-team-id",
            organizationName: "Active team",
            service: ServiceId.SANDRUN,
            status: { status: BillingStatus.ALLOWED },
          },
        ],
      }),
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
    const method = new URL(route.request.url).pathname.split("/").pop()!;
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
}

const scrollToCenter = (browser: Browser, selector: string) =>
  browser.evaluate((selector) => {
    document.querySelector(selector)!.scrollIntoView({ block: "center" });
    return null;
  }, selector);

const pageOverflow = (browser: Browser) =>
  browser.evaluate(
    () =>
      document.documentElement.scrollWidth -
      document.documentElement.clientWidth,
  );

describe("narrow account layouts", () => {
  for (const section of [
    "usage",
    "organizations",
    "members",
    "invoices",
    "settings",
  ]) {
    test(`wraps a long billing account name in the ${section} breadcrumb`, async ({
      app,
      browser,
    }) => {
      await intercept(browser, app.baseUrl);
      await browser.setViewport({ width: 320, height: 640 });
      await app.open(`${ACCOUNT_PATH}/${section}`);
      await expect(browser.locator("p.breadcrumb a")).toHaveText(LONG_NAME);
      await expect.poll(() => pageOverflow(browser)).toBe(0);
      await app.screenshot(`breadcrumb-${section}-320px`);
    });
  }

  for (const [language, widths, labels] of [
    [
      "ja",
      [320, 360, 414],
      {
        list: "連携済みの組織",
        status: "利用停止中：有効なサブスクリプションがありません",
        ending: "ありません",
        active: "有効",
        link: "OwnSand で開く →",
      },
    ],
    [
      "en",
      [320],
      {
        list: "Linked organizations",
        status: "Suspended: No active subscription",
        ending: "No active subscription",
        active: "Active",
        link: "Open in OwnSand →",
      },
    ],
  ] as const) {
    for (const width of widths) {
      test(`shows the full ${language} organization suspension reason at ${width}px`, async ({
        app,
        browser,
        screen,
      }) => {
        await intercept(browser, app.baseUrl);
        await browser.setViewport({ width, height: 800 });
        await browser.emulateMedia({ reducedMotion: "reduce" });
        await app.open(`${ACCOUNT_PATH}/organizations`);
        if (language === "ja") {
          await screen.getByRole("combobox", "Language").first().click();
          await screen.getByRole("option", "日本語").click();
        }
        const list = screen.getByRole("list", labels.list);
        await expect(
          list.getByText(labels.status, { exact: true }),
        ).toBeVisible();
        await expect(
          list.getByText(labels.active, { exact: true }),
        ).toHaveAttribute("data-variant", "success");
        await expect(
          list.getByText("OwnSand", { exact: true }),
        ).toHaveAttribute("data-variant", "neutral");
        await expect(
          list.getByText("suspended-team", { exact: true }),
        ).toBeVisible();
        await expect(list.getByRole("link", labels.link)).toHaveAttribute(
          "href",
          "https://console.delino.io/orgs/suspended-team-id/ownsand/settings",
        );

        const listSelector = `ul.list[aria-label="${labels.list}"]`;
        await scrollToCenter(browser, listSelector);
        const overflow = await browser.evaluate(
          async ({ listSelector, ending }) => {
            await document.fonts.ready;
            const list = document.querySelector(listSelector)!;
            const badge = list.querySelector('[data-variant="danger-subtle"]')!;
            const listRect = list.getBoundingClientRect();
            const badgeRect = badge.getBoundingClientRect();
            const left = Math.max(0, listRect.left, badgeRect.left);
            const right = Math.min(innerWidth, listRect.right, badgeRect.right);
            const top = Math.max(0, listRect.top, badgeRect.top);
            const bottom = Math.min(
              innerHeight,
              listRect.bottom,
              badgeRect.bottom,
            );
            const range = document.createRange();
            range.selectNodeContents(badge);
            const clippedPixels = () => {
              const rects = [...range.getClientRects()];
              if (rects.length === 0) throw new Error("Missing badge text");
              return Math.max(
                0,
                ...rects.map((rect) =>
                  Math.max(
                    left - rect.left,
                    rect.right - right,
                    top - rect.top,
                    rect.bottom - bottom,
                  ),
                ),
              );
            };
            const fullText = clippedPixels();
            const text = badge.firstChild as Text;
            range.setStart(text, text.length - ending.length);
            return { fullText, ending: clippedPixels() };
          },
          { listSelector, ending: labels.ending },
        );
        await app.screenshot(`organization-suspension-${language}-${width}px`);
        await test.step(`Full label overflows by ${overflow.fullText} CSS px and the ending by ${overflow.ending} CSS px`, () => {
          expect(overflow.fullText).toBeLessThanOrEqual(0.5);
          expect(overflow.ending).toBeLessThanOrEqual(0.5);
        });
        await expect.poll(() => pageOverflow(browser)).toBe(0);
      });
    }
  }

  test("shows how to unlink personal billing before deletion", async ({
    app,
    browser,
    screen,
  }) => {
    await intercept(browser, app.baseUrl, true);
    await browser.setViewport({ width: 320, height: 640 });
    await app.open("/account/danger");
    await expect(
      screen.getByText("Personal organization billing"),
    ).toBeVisible();
    await expect(
      screen.getByText("unlink services for your personal organization", {
        exact: false,
      }),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Delete account")).toBeDisabled();
    await expect(screen.getByText("Team ownership")).toHaveCount(0);
    await expect.poll(() => pageOverflow(browser)).toBe(0);
  });

  test("keeps the billing ownership blocker inside the deletion checklist", async ({
    app,
    browser,
    screen,
  }) => {
    await intercept(browser, app.baseUrl);
    await browser.setViewport({ width: 320, height: 640 });
    await app.open("/account/danger");
    const open = screen.getByRole("link", `Open ${LONG_NAME} →`);
    await expect(open).toBeVisible();
    const layout = () =>
      browser.evaluate(() => {
        const row = document.querySelector(".deletion-checklist .list-row")!;
        const bounds = row.getBoundingClientRect();
        const inside = [".list-main > .muted", ".service-card-link"].every(
          (selector) => {
            const range = document.createRange();
            range.selectNodeContents(row.querySelector(selector)!);
            return [...range.getClientRects()].every(
              (rect) =>
                rect.left >= bounds.left - 0.5 &&
                rect.right <= bounds.right + 0.5,
            );
          },
        );
        return inside;
      });
    await expect.poll(layout).toBe(true);
    await expect.poll(() => pageOverflow(browser)).toBe(0);
    await scrollToCenter(browser, ".deletion-checklist");
    await app.screenshot("deletion-blocker-320px");

    await open.click();
    await expect(
      screen.getByRole("textbox", "Billing account name"),
    ).toBeVisible();
  });

  for (const [language, label] of [
    ["English", "Security alerts"],
    ["Deutsch", "Sicherheitswarnungen"],
  ] as const) {
    test(`shows the ${language} security alert label once`, async ({
      app,
      browser,
      screen,
    }) => {
      await intercept(browser, app.baseUrl);
      await app.open("/account/preferences");
      if (language !== "English") {
        await screen.getByRole("combobox", "Language").first().click();
        await screen.getByRole("option", language).click();
      }
      await expect(screen.getByRole("switch", label)).toBeDisabled();

      for (const width of [320, 1280]) {
        await browser.setViewport({ width, height: 800 });
        const layout = () =>
          browser.evaluate((label) => {
            const rows = [
              ...document.querySelectorAll(".preferences-switch-row"),
            ];
            const alertRow = rows[0]!;
            // Count rendered copies of the label. The copy that names the
            // switch for assistive technology is clipped to 1 px.
            const visibleLabels = [...alertRow.querySelectorAll("*")].filter(
              (element) =>
                element.childElementCount === 0 &&
                element.textContent === label &&
                !element.closest(".dui-switch-text"),
            ).length;
            const hidden = alertRow
              .querySelector(".dui-switch-text")!
              .getBoundingClientRect();
            const text = alertRow
              .querySelector(".list-main")!
              .getBoundingClientRect();
            const control = alertRow
              .querySelector("[role=switch]")!
              .getBoundingClientRect();
            const rights = rows.map(
              (row) =>
                row.querySelector("[role=switch]")!.getBoundingClientRect()
                  .right,
            );
            return {
              visibleLabels,
              hiddenWidth: hidden.width,
              overlaps: text.right > control.left + 0.5,
              aligned: Math.max(...rights) - Math.min(...rights) < 1,
              overflow:
                document.documentElement.scrollWidth -
                document.documentElement.clientWidth,
            };
          }, label);
        await expect.poll(layout).toEqual({
          visibleLabels: 1,
          hiddenWidth: 1,
          overlaps: false,
          aligned: true,
          overflow: 0,
        });
        await scrollToCenter(browser, ".preferences-switches");
        await app.screenshot(
          `preferences-${language === "Deutsch" ? "de" : "en"}-${width}px`,
        );
      }
    });
  }
});
