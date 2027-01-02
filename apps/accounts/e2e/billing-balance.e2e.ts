// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  CreditService,
  GetBalanceResponseSchema,
  GetSubscriptionResponseSchema,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  interceptAccount,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const DEBT_EXPLANATION =
  "The balance is negative. New credit pays off the debt first.";

async function interceptOverview(
  browser: Browser,
  appOrigin: string,
  balanceUsdMicros: bigint,
  callerRole = BillingAccountRole.ADMIN,
  status = SubscriptionStatus.ACTIVE,
) {
  await seedFixtureSession(browser, appOrigin);
  const responses = new Map([
    [
      "GetBillingAccount",
      toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, {
          billingAccount: {
            billingAccountId: ACCOUNT_ID,
            name: "Acme",
            callerRole,
          },
        }),
      ),
    ],
    [
      CreditService.method.getBalance.name,
      toBinary(
        GetBalanceResponseSchema,
        create(GetBalanceResponseSchema, { balanceUsdMicros }),
      ),
    ],
    [
      CreditService.method.getSubscription.name,
      toBinary(
        GetSubscriptionResponseSchema,
        create(GetSubscriptionResponseSchema, { subscription: { status } }),
      ),
    ],
  ]);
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
    const body = responses.get(method);
    if (route.request.method !== "POST" || body === undefined) {
      await route.fulfill({ status: 404, headers });
      return;
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
}

describe("billing account balance", () => {
  for (const width of [1280, 320]) {
    test(`shares balance recovery with Credit at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await interceptAccount(browser, app.baseUrl);
      let reads = 0;
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      await browser.route(`${API_ORIGIN}/**/GetBalance`, async (route) => {
        const headers = {
          "access-control-allow-origin": "*",
          "access-control-allow-methods": "POST",
          "access-control-allow-headers": "*",
        };
        if (route.request.method === "OPTIONS") {
          await route.fulfill({ status: 204, headers });
          return;
        }
        reads++;
        if (reads === 1 || reads === 3) {
          await route.fulfill({
            status: 500,
            contentType: "application/json",
            headers,
            body: JSON.stringify({ code: "internal" }),
          });
          return;
        }
        if (reads >= 4) await held;
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body: toBinary(
            GetBalanceResponseSchema,
            create(GetBalanceResponseSchema, { balanceUsdMicros: 500_000n }),
          ),
        });
      });
      await app.open(ACCOUNT_PATH);
      const alerts = browser.locator('main [role="alert"]');
      const retry = (name: string) =>
        screen
          .getByRole("region", name, { exact: true })
          .getByRole("button", "Try again");
      await expect(alerts).toHaveCount(1);
      await retry("Balance").click();
      const balance = screen.getByText("500 credits", { exact: true });
      await expect(balance).toBeVisible();
      await expect(alerts).toHaveCount(0);

      await browser.evaluate(async () => {
        const now = Date.now;
        Date.now = () => now() + 16_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          await Promise.resolve();
        } finally {
          Date.now = now;
        }
        return null;
      });
      await expect(alerts).toHaveCount(1);
      await expect(balance).toBeVisible();
      expect(reads).toBe(3);
      try {
        await retry("Balance").click();
        await expect(retry("Credit")).toHaveAttribute("aria-busy", "true");
        await expect(retry("Credit")).toBeDisabled();
      } finally {
        release();
      }
      await expect(alerts).toHaveCount(0);
      await expect(screen.getByRole("button", "Try again")).toHaveCount(0);
      expect(reads).toBe(4);
    });
  }

  for (const [width, micros, text, wraps] of [
    [320, 9223372036854775807n, "9,223,372,036,854,775.807 credits", true],
    [320, -9223372036854775808n, "-9,223,372,036,854,775.808 credits", true],
    [320, 25000000n, "25,000 credits", false],
    [1024, 9223372036854775807n, "9,223,372,036,854,775.807 credits", true],
    [1024, -9223372036854775808n, "-9,223,372,036,854,775.808 credits", true],
    [1024, 25000000n, "25,000 credits", false],
  ] as const) {
    test(`fits ${text} inside the Balance card at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await interceptOverview(browser, app.baseUrl, micros);
      await app.open(ACCOUNT_PATH);

      const card = screen.getByRole("region", "Balance", { exact: true });
      const amount = browser.locator(
        'section[aria-labelledby="balance-title"] > .balance',
      );
      await expect(amount).toHaveText(text);
      const debt = card.getByText(DEBT_EXPLANATION);
      if (micros < 0n) {
        await expect(browser).toHaveClass(amount, "balance balance-debt");
        await expect(debt).toBeVisible();
      } else {
        await expect(browser).toHaveClass(amount, "balance");
        await expect(debt).toHaveCount(0);
      }
      await expect(card.getByRole("button", "Top up")).toBeEnabled();

      const layout = await browser.evaluate(async () => {
        await document.fonts.ready;
        const card = document.querySelector<HTMLElement>(
          'section[aria-labelledby="balance-title"]',
        )!;
        const amount = card.querySelector(".balance")!;
        const bounds = card.getBoundingClientRect();
        const style = getComputedStyle(card);
        const left = bounds.left + Number.parseFloat(style.paddingLeft);
        const right = bounds.right - Number.parseFloat(style.paddingRight);
        const top = bounds.top + Number.parseFloat(style.paddingTop);
        const bottom = bounds.bottom - Number.parseFloat(style.paddingBottom);
        const range = document.createRange();
        range.selectNodeContents(amount);
        const rects = Array.from(range.getClientRects());
        const page = document.documentElement;
        return {
          width: page.clientWidth,
          wraps: rects.length > 1,
          // Allow CSS subpixel rounding at the content edges.
          containsText:
            rects.length > 0 &&
            rects.every(
              (rect) =>
                rect.left >= left - 0.5 &&
                rect.right <= right + 0.5 &&
                rect.top >= top - 0.5 &&
                rect.bottom <= bottom + 0.5,
            ),
          cardOverflow: card.scrollWidth - card.clientWidth,
          pageOverflow: page.scrollWidth - page.clientWidth,
        };
      });
      expect(layout).toEqual({
        width,
        wraps,
        containsText: true,
        cardOverflow: 0,
        pageOverflow: 0,
      });
    });
  }

  test("disables Top up for an admin without an active subscription", async ({
    app,
    browser,
    screen,
  }) => {
    await interceptOverview(
      browser,
      app.baseUrl,
      -9223372036854775808n,
      BillingAccountRole.ADMIN,
      SubscriptionStatus.NONE,
    );
    await app.open(ACCOUNT_PATH);

    const card = screen.getByRole("region", "Balance", { exact: true });
    await expect(
      card.getByText("Top-ups need an active subscription."),
    ).toBeVisible();
    await expect(card.getByRole("button", "Top up")).toBeDisabled();
  });

  test("hides Top up for a viewer with an active subscription", async ({
    app,
    browser,
    screen,
  }) => {
    await interceptOverview(
      browser,
      app.baseUrl,
      -9223372036854775808n,
      BillingAccountRole.VIEWER,
    );
    await app.open(ACCOUNT_PATH);

    const card = screen.getByRole("region", "Balance", { exact: true });
    await expect(card.getByText(DEBT_EXPLANATION)).toBeVisible();
    await expect(card.getByRole("button", "Top up")).toHaveCount(0);
  });
});

describe("localized billing navigation", () => {
  for (const [width, lang, mainNavLabel, languageLabel, signOutLabel] of [
    [320, "en", "Main", "Language", "Sign out"],
    [320, "fr", "Principal", "Langue", "Se déconnecter"],
    [320, "de", "Hauptbereich", "Sprache", "Abmelden"],
    [320, "es", "Principal", "Idioma", "Cerrar sesión"],
    [1024, "fr", "Principal", "Langue", "Se déconnecter"],
  ] as const) {
    test(`fits navigation in ${lang} at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await interceptOverview(browser, app.baseUrl, 25000000n);
      await browser.addInitScript(
        ({ origin, lang }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang, generation: 1 }),
            );
          }
        },
        { origin: app.baseUrl, lang },
      );
      const endSession = `${LOGTO_ENDPOINT}/oidc/session/end`;
      await browser.route(
        `${LOGTO_ENDPOINT}/oidc/.well-known/openid-configuration`,
        (route) =>
          route.fulfill({
            headers: { "access-control-allow-origin": "*" },
            json: { end_session_endpoint: endSession },
          }),
      );
      await browser.route(`${endSession}?*`, (route) =>
        route.fulfill({ contentType: "text/html", body: "Signed out" }),
      );
      await app.open(ACCOUNT_PATH);

      const nav = screen.getByRole("navigation", mainNavLabel);
      const language = nav.getByRole("combobox", languageLabel);
      const signOut = nav.getByRole("button", signOutLabel);
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);
      await expect(language).toBeVisible();
      await expect(signOut).toBeVisible();

      const layout = await browser.evaluate(async () => {
        await document.fonts.ready;
        const root = document.documentElement;
        const controls = Array.from(
          document.querySelectorAll(
            ".topbar-links :is(a, [role=combobox], button)",
          ),
        ).map((control) => control.getBoundingClientRect());
        return {
          clientWidth: root.clientWidth,
          scrollWidth: root.scrollWidth,
          allControlsFit:
            controls.length === 2 &&
            controls.every(
              ({ left, right, top, bottom }) =>
                left >= 0 &&
                right <= root.clientWidth &&
                top >= 0 &&
                bottom <= root.clientHeight,
            ),
        };
      });
      expect(layout).toEqual({
        clientWidth: width,
        scrollWidth: width,
        allControlsFit: true,
      });

      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Tab");
      await expect(screen.getByRole("link", "Delino Accounts")).toBeFocused();
      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Tab");
      await expect(language).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect(screen.getByRole("option", "English")).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(language).toBeFocused();
      await browser.keyboard.press("Tab");
      await expect(signOut).toBeFocused();
      await app.screenshot(`billing-navigation-${lang}-${width}`);
      await browser.keyboard.press("Enter");
      await expect(
        screen.getByText("Signed out", { exact: true }),
      ).toBeVisible();
    });
  }
});
