// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  GetAccountDeletionStatusResponseSchema,
  GetPreferencesResponseSchema,
  GetProfileResponseSchema,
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
  calls?: string[],
  blockingAccounts?: { billingAccountId: string; name: string }[],
) {
  await seedFixtureSession(browser, appOrigin);
  const responses: Record<string, Uint8Array> = {
    GetProfile: toBinary(
      GetProfileResponseSchema,
      create(GetProfileResponseSchema, {
        profile: {
          userId: "fixture-user",
          displayName: "Alex Kim",
          username: "alexkim",
          avatarUrl: "",
          primaryEmail: "alex@delino.io",
          emailVerified: true,
        },
      }),
    ),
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
          : (blockingAccounts ?? [
              { billingAccountId: ACCOUNT_ID, name: LONG_NAME },
            ]),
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
    calls?.push(method);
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
        link: "OwnSand で開く suspended-team-id",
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
        link: "Open in OwnSand suspended-team-id",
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

  for (const [orientation, viewport] of [
    ["landscape", { width: 568, height: 320 }],
    ["portrait", { width: 390, height: 660 }],
  ] as const) {
    test(`brings the rejected display name error into view after saving in ${orientation}`, async ({
      app,
      browser,
      screen,
    }) => {
      const calls: string[] = [];
      await intercept(browser, app.baseUrl, false, calls);
      await browser.setViewport(viewport);
      await app.open("/account");

      const displayName = screen.getByRole("textbox", { name: "Display name" });
      await displayName.fill("   ");
      await scrollToCenter(
        browser,
        'form[aria-labelledby="account-public-title"] button[type="submit"]',
      );
      await screen.getByRole("button", { name: "Save changes" }).click();

      const error = screen.getByText("Enter a name.");
      await expect(error).toBeVisible();
      await expect(displayName).toBeFocused();
      await expect(displayName).toHaveAttribute("aria-invalid", "true");
      const layout = await browser.evaluate(() => {
        const field = document.querySelector<HTMLInputElement>(
          'input[aria-invalid="true"]',
        );
        const message = field
          ?.closest(".dui-text-field")
          ?.querySelector<HTMLElement>(".dui-text-field-error");
        if (!field || !message) return null;
        const fieldBounds = field.getBoundingClientRect();
        const messageBounds = message.getBoundingClientRect();
        return {
          fieldTop: fieldBounds.top,
          messageTop: messageBounds.top,
          messageBottom: messageBounds.bottom,
          viewportHeight: window.innerHeight,
        };
      });
      expect(layout).not.toBeNull();
      expect(layout!.fieldTop).toBeGreaterThanOrEqual(0);
      expect(layout!.messageTop).toBeGreaterThanOrEqual(layout!.fieldTop);
      expect(layout!.messageBottom).toBeLessThanOrEqual(layout!.viewportHeight);
      expect(calls).not.toContain("UpdateProfile");
    });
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

  test("distinguishes same-named billing accounts in the deletion checklist at 1280px and 320px", async ({
    app,
    browser,
    screen,
  }) => {
    const sharedName = "Workspace";
    const secondAccountId = "0193a1b2-0000-7000-8000-000000000002";
    const blockers = [
      { billingAccountId: ACCOUNT_ID, name: sharedName },
      { billingAccountId: secondAccountId, name: sharedName },
    ];
    await intercept(browser, app.baseUrl, false, undefined, blockers);
    for (const width of [1280, 320]) {
      await browser.setViewport({ width, height: 800 });
      await app.open("/account/danger");
      await expect(screen.getByText("2 blockers")).toBeVisible();
      for (const blocker of blockers) {
        const idLabel = `Account ID: ${blocker.billingAccountId}`;
        await expect(
          screen.getByText(
            `You are the owner of ${sharedName} (${idLabel}). Transfer ownership or delete the billing account first.`,
          ),
        ).toBeVisible();
        const link = screen.getByRole("link", {
          name: `Open ${sharedName} (${idLabel}) →`,
        });
        await expect(link).toBeVisible();
        await expect(link).toHaveAttribute(
          "href",
          `/billing/${blocker.billingAccountId}/settings`,
        );
      }
      await expect.poll(() => pageOverflow(browser)).toBe(0);
    }
    await expect(browser).toHaveURL(app.baseUrl + "/account/danger");
    await app.screenshot("deletion-blocker-same-named-320px");
  });
});
