// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountRequestSchema,
  GetBillingAccountResponseSchema,
  ListBillingAccountsRequestSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { waitForDialogExit } from "./dialog-exit.ts";
import {
  API_ORIGIN,
  captureFixtureRequestBytes,
  fixtureRequestBytes,
  seedFixtureSession,
} from "./fixture-session.ts";
import {
  trackFixtureRequests,
  waitForHandledRequest,
} from "./request-settlement.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const ACCOUNT_NAME = "Acme Robotics";
const READ_ERROR = "Something went wrong. Try again.";
const LONG_SWITCHER_NAME = `QA Demo ${"Z".repeat(92)}`;

async function interceptAccount(
  browser: Browser,
  appOrigin: string,
  incompleteRead: number,
) {
  await seedFixtureSession(browser, appOrigin);
  let reads = 0;
  const accountResponse = toBinary(
    GetBillingAccountResponseSchema,
    create(GetBillingAccountResponseSchema, {
      billingAccount: {
        billingAccountId: ACCOUNT_ID,
        name: ACCOUNT_NAME,
        callerRole: BillingAccountRole.ADMIN,
      },
    }),
  );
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
    const isAccountRead = route.request.url.endsWith("/GetBillingAccount");
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body:
        isAccountRead && ++reads !== incompleteRead
          ? accountResponse
          : new Uint8Array(),
    });
  });
  return () => reads;
}

describe("billing account detail replies", () => {
  test("shows a retry and billing list link for an incomplete first read", async ({
    app,
    browser,
    screen,
  }) => {
    const reads = await interceptAccount(browser, app.baseUrl, 1);
    await app.open(ACCOUNT_PATH);
    const retry = screen.getByRole("button", "Try again");

    await expect(screen.getByText(READ_ERROR)).toBeVisible();
    await expect(
      screen.getByRole("link", "Go to your billing accounts"),
    ).toHaveAttribute("href", "/billing");
    await app.screenshot("incomplete-first-read");

    await retry.click();
    await expect(screen.getByRole("heading", ACCOUNT_NAME)).toBeVisible();
    await expect(screen.getByText(READ_ERROR)).toHaveCount(0);
    expect(reads()).toBe(2);
    await app.screenshot("first-read-recovered");
  });

  test("preserves the selected section and open dialog after an incomplete refresh", async ({
    app,
    browser,
    screen,
  }) => {
    const reads = await interceptAccount(browser, app.baseUrl, 2);
    await app.open(ACCOUNT_PATH);
    const nav = screen.getByRole("navigation", "Billing account sections");
    const members = nav.getByRole("link", "Members");
    await members.click();
    await screen.getByRole("button", "Invite by email").click();
    const dialog = screen.getByRole("dialog", "Invite by email");
    const email = dialog.getByRole("textbox", "Email");
    await email.fill("new@example.com");

    await browser.evaluate(async () => {
      const now = Date.now;
      // Make the cached account stale for the window-focus refetch.
      Date.now = () => now() + 11_000;
      try {
        window.dispatchEvent(new Event("visibilitychange"));
        await Promise.resolve();
      } finally {
        Date.now = now;
      }
      return null;
    });

    await expect(screen.getByText(READ_ERROR)).toBeVisible();
    await expect(screen.getByRole("link", ACCOUNT_NAME)).toBeVisible();
    await expect(dialog).toBeVisible();
    await expect(email).toHaveValue("new@example.com");
    await app.screenshot("incomplete-refresh-open-dialog");

    await browser.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await waitForDialogExit(browser);
    await expect(members).toHaveAttribute("aria-current", "page");
    await screen.getByRole("button", "Try again").click();
    await expect.poll(reads).toBe(3);
    await expect(screen.getByText(READ_ERROR)).toHaveCount(0);
    await expect(screen.getByRole("link", ACCOUNT_NAME)).toBeVisible();
    await expect(members).toHaveAttribute("aria-current", "page");
    await app.screenshot("refresh-recovered");
  });
});

const OTHER_ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000002";
const OTHER_ACCOUNT_NAME = "Bravo Systems";

async function interceptSwitcherAccounts(
  browser: Browser,
  appOrigin: string,
  {
    held = false,
    failFirst = false,
    failContinuation = false,
    longSecondName = false,
    holdOtherAccount = false,
  }: {
    held?: boolean;
    failFirst?: boolean;
    failContinuation?: boolean;
    longSecondName?: boolean;
    holdOtherAccount?: boolean;
  },
) {
  await seedFixtureSession(browser, appOrigin);
  await captureFixtureRequestBytes(browser, appOrigin, [
    "GetBillingAccount",
    "ListBillingAccounts",
  ]);
  let release!: () => void;
  const responseGate = new Promise<void>((resolve) => {
    release = resolve;
  });
  let releaseOtherAccount!: () => void;
  const otherAccountGate = new Promise<void>((resolve) => {
    releaseOtherAccount = resolve;
  });
  const tokens: string[] = [];
  const billingAccounts = [
    { billingAccountId: ACCOUNT_ID, name: ACCOUNT_NAME },
    {
      billingAccountId: OTHER_ACCOUNT_ID,
      name: longSecondName ? LONG_SWITCHER_NAME : OTHER_ACCOUNT_NAME,
    },
  ].map((account) => ({ ...account, callerRole: BillingAccountRole.OWNER }));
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
    let body = new Uint8Array();
    if (route.request.url.endsWith("/GetBillingAccount")) {
      const { billingAccountId } = fromBinary(
        GetBillingAccountRequestSchema,
        fixtureRequestBytes(route.request),
      );
      if (holdOtherAccount && billingAccountId === OTHER_ACCOUNT_ID) {
        await otherAccountGate;
      }
      body = toBinary(
        GetBillingAccountResponseSchema,
        create(GetBillingAccountResponseSchema, {
          billingAccount: billingAccounts.find(
            (account) => account.billingAccountId === billingAccountId,
          ),
        }),
      );
    } else if (route.request.url.endsWith("/ListBillingAccounts")) {
      const { pageToken } = fromBinary(
        ListBillingAccountsRequestSchema,
        fixtureRequestBytes(route.request),
      );
      const reads = tokens.push(pageToken);
      if (held && reads === (failFirst || failContinuation ? 2 : 1)) {
        await responseGate;
      }
      if ((failFirst && reads === 1) || (failContinuation && reads === 2)) {
        await route.fulfill({
          status: 400,
          contentType: "application/json",
          headers,
          body: JSON.stringify({ code: "invalid_argument" }),
        });
        return;
      }
      body = toBinary(
        ListBillingAccountsResponseSchema,
        create(ListBillingAccountsResponseSchema, {
          billingAccounts: failContinuation
            ? pageToken
              ? billingAccounts.slice(1)
              : billingAccounts.slice(0, 1)
            : billingAccounts,
          nextPageToken: failContinuation && !pageToken ? "next-page" : "",
        }),
      );
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
  return {
    tokens,
    reads: () => tokens.length,
    release,
    releaseOtherAccount,
  };
}

test("keeps the language load alert when opening a billing account", async ({
  app,
  browser,
  screen,
}) => {
  await interceptSwitcherAccounts(browser, app.baseUrl, {});
  let japaneseRequests = 0;
  await browser.route("**/i18n_messages_ja_json.js", async (route) => {
    if (++japaneseRequests === 1) {
      await route.abort();
      return;
    }
    await route.continue();
  });
  await app.open("/billing");
  const menu = screen.getByRole("combobox", "Language");
  const alert = browser.locator('[role="alert"].topbar-language-error');
  await menu.click();
  await screen.getByRole("option", "日本語").click();
  await expect(alert).toHaveText("Could not load 日本語.");

  await screen.getByRole("link", `${ACCOUNT_NAME} Owner`).click();
  await expect(screen.getByRole("heading", ACCOUNT_NAME)).toBeVisible();
  await expect(menu).toHaveText("English");
  await expect(alert).toHaveText("Could not load 日本語.");
  expect(japaneseRequests).toBe(1);

  await menu.click();
  await screen.getByRole("option", "日本語").click();
  await expect(alert).toHaveCount(0);
  await expect(browser.locator("html")).toHaveAttribute("lang", "ja");
  expect(japaneseRequests).toBe(2);
});

describe("billing account switcher layout", () => {
  test("includes the visible current account name in the switcher's accessible name", async ({
    app,
    browser,
    screen,
  }) => {
    await interceptSwitcherAccounts(browser, app.baseUrl, {});
    await app.open(ACCOUNT_PATH);

    await expect(
      screen.getByRole("button", `${ACCOUNT_NAME}, Switch billing account`),
    ).toBeVisible();
  });

  test("wraps a long billing account name inside the menu at 320px", async ({
    app,
    browser,
    screen,
  }) => {
    await interceptSwitcherAccounts(browser, app.baseUrl, {
      longSecondName: true,
    });
    await browser.setViewport({ width: 320, height: 640 });
    await app.open(ACCOUNT_PATH);
    await screen
      .getByRole("button", `${ACCOUNT_NAME}, Switch billing account`)
      .click();
    const item = screen.getByRole("menuitem", LONG_SWITCHER_NAME);
    await expect(item).toBeVisible();

    const layout = await browser.evaluate((name) => {
      const item = [
        ...document.querySelectorAll<HTMLElement>('[role="menuitem"]'),
      ].find((candidate) => candidate.textContent?.includes(name));
      if (item === undefined)
        throw new Error("Long account menu item was not found");
      const range = document.createRange();
      range.selectNodeContents(item);
      const menu = item.closest<HTMLElement>("[role='menu']");
      if (menu === null) throw new Error("Account menu was not found");
      return {
        itemWidth: item.clientWidth,
        itemScrollWidth: item.scrollWidth,
        itemRight: item.getBoundingClientRect().right,
        menuRight: menu.getBoundingClientRect().right,
        viewportWidth: document.documentElement.clientWidth,
        textLines: range.getClientRects().length,
        pageWidth: document.documentElement.scrollWidth,
      };
    }, LONG_SWITCHER_NAME);
    expect(layout.textLines).toBeGreaterThan(1);
    expect(layout.itemScrollWidth).toBeLessThanOrEqual(layout.itemWidth);
    expect(layout.itemRight).toBeLessThanOrEqual(layout.viewportWidth);
    expect(layout.menuRight).toBeLessThanOrEqual(layout.viewportWidth);
    expect(layout.pageWidth).toBe(layout.viewportWidth);
  });
});

describe("billing account switcher keyboard focus", () => {
  for (const width of [375, 1280]) {
    for (const held of [false, true]) {
      test(`selects another account on the first open at ${width}px (${held ? "held" : "immediate"})`, async ({
        app,
        browser,
        screen,
      }) => {
        const list = await interceptSwitcherAccounts(browser, app.baseUrl, {
          held,
        });
        await browser.setViewport({ width, height: 844 });
        await app.open(ACCOUNT_PATH);
        const trigger = screen.getByRole(
          "button",
          `${ACCOUNT_NAME}, Switch billing account`,
        );
        const loading = screen.getByRole(
          "menuitem",
          "Loading billing accounts",
        );
        const other = screen.getByRole("menuitem", OTHER_ACCOUNT_NAME);
        await screen.getByRole("link", "Delino Accounts").focus();
        await browser.keyboard.press("Tab");
        await expect(trigger).toBeFocused();
        expect(list.reads()).toBe(0);
        await browser.keyboard.press("Enter");
        try {
          if (held) await expect(loading).toBeFocused();
        } finally {
          list.release();
        }
        await expect(other).toBeVisible();
        await browser.keyboard.press(held ? "ArrowDown" : "End");
        await expect(other).toBeFocused();
        await app.screenshot(
          `switcher-first-open-${width}-${held ? "held" : "immediate"}`,
        );
        await browser.keyboard.press("Enter");
        await expect(browser).toHaveURL(
          `${app.baseUrl}/billing/${OTHER_ACCOUNT_ID}`,
        );
        await expect(
          screen.getByRole("heading", OTHER_ACCOUNT_NAME),
        ).toBeVisible();
      });
    }
  }

  test("focuses the new heading after switching to an account that is still loading", async ({
    app,
    browser,
    screen,
  }) => {
    const accounts = await interceptSwitcherAccounts(browser, app.baseUrl, {
      holdOtherAccount: true,
    });
    await app.open(ACCOUNT_PATH);
    const trigger = screen.getByRole(
      "button",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    const other = screen.getByRole("menuitem", OTHER_ACCOUNT_NAME);
    await trigger.focus();
    await browser.keyboard.press("Enter");
    await expect(other).toBeVisible();
    await browser.keyboard.press("End");
    await expect(other).toBeFocused();
    await browser.keyboard.press("Enter");
    try {
      await expect(browser).toHaveURL(
        `${app.baseUrl}/billing/${OTHER_ACCOUNT_ID}`,
      );
      await expect(screen.getByRole("heading", OTHER_ACCOUNT_NAME)).toHaveCount(
        0,
      );
    } finally {
      accounts.releaseOtherAccount();
    }
    const heading = screen.getByRole("heading", OTHER_ACCOUNT_NAME);
    await expect(heading).toBeVisible();
    await expect(heading).toBeFocused();
    await app.screenshot("switcher-uncached-heading-focus");
  });

  test("does not move focus after Escape dismisses the loading menu", async ({
    app,
    browser,
    screen,
  }) => {
    await trackFixtureRequests(browser, app.baseUrl);
    const list = await interceptSwitcherAccounts(browser, app.baseUrl, {
      held: true,
    });
    await app.open(ACCOUNT_PATH);
    const trigger = screen.getByRole(
      "button",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    const menu = screen.getByRole(
      "menu",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    const language = screen.getByRole("combobox", "Language");
    await trigger.focus();
    await browser.keyboard.press("Enter");
    try {
      await expect(
        screen.getByRole("menuitem", "Loading billing accounts"),
      ).toBeFocused();
      await browser.keyboard.press("Escape");
      await expect(trigger).toBeFocused();
      await expect(menu).toBeHidden();
      await browser.keyboard.press("Tab");
      await expect(language).toBeFocused();
    } finally {
      list.release();
    }
    await waitForHandledRequest(browser, "ListBillingAccounts");
    await expect(language).toBeFocused();
    await expect(menu).toBeHidden();
    await app.screenshot("switcher-dismissed-after-load");
    await trigger.focus();
    await browser.keyboard.press("Enter");
    await browser.keyboard.press("End");
    await expect(
      screen.getByRole("menuitem", OTHER_ACCOUNT_NAME),
    ).toBeFocused();
  });

  test("keeps retry and selection reachable by keyboard after a failed first read", async ({
    app,
    browser,
    screen,
  }) => {
    const list = await interceptSwitcherAccounts(browser, app.baseUrl, {
      held: true,
      failFirst: true,
    });
    await app.open(ACCOUNT_PATH);
    const trigger = screen.getByRole(
      "button",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    const retry = screen.getByRole("menuitem", "Try again");
    const menu = screen.getByRole(
      "menu",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    await trigger.focus();
    await browser.keyboard.press("Enter");
    try {
      await expect(retry).toBeVisible();
      await browser.keyboard.press("End");
      await expect(retry).toBeFocused();
      await browser.keyboard.press("Enter");
      await expect.poll(list.reads).toBe(2);
      await expect(menu).toBeFocused();
    } finally {
      list.release();
    }
    const other = screen.getByRole("menuitem", OTHER_ACCOUNT_NAME);
    await expect(other).toBeVisible();
    await browser.keyboard.press("End");
    await expect(other).toBeFocused();
    await app.screenshot("switcher-retry-selection");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(
      `${app.baseUrl}/billing/${OTHER_ACCOUNT_ID}`,
    );
  });

  test("preserves a focused account while paging and recovers focus after a continuation retry", async ({
    app,
    browser,
    screen,
  }) => {
    const list = await interceptSwitcherAccounts(browser, app.baseUrl, {
      held: true,
      failContinuation: true,
    });
    await app.open(ACCOUNT_PATH);
    const trigger = screen.getByRole(
      "button",
      `${ACCOUNT_NAME}, Switch billing account`,
    );
    const current = screen.getByRole("menuitem", ACCOUNT_NAME);
    const retry = screen.getByRole("menuitem", "Try again");
    await trigger.focus();
    await browser.keyboard.press("Enter");
    try {
      await expect.poll(list.reads).toBe(2);
      await expect(current).toBeFocused();
    } finally {
      list.release();
    }
    await expect(retry).toBeVisible();
    await expect(current).toBeFocused();
    await browser.keyboard.press("End");
    await expect(retry).toBeFocused();
    await browser.keyboard.press("Enter");
    const other = screen.getByRole("menuitem", OTHER_ACCOUNT_NAME);
    await expect(other).toBeVisible();
    expect(list.tokens).toEqual(["", "next-page", "next-page"]);
    await browser.keyboard.press("End");
    await expect(other).toBeFocused();
    await app.screenshot("switcher-continuation-retry-selection");
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL(
      `${app.baseUrl}/billing/${OTHER_ACCOUNT_ID}`,
    );
  });
});
