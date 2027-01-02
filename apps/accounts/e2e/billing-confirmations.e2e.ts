// SPDX-License-Identifier: Apache-2.0
import { setTimeout as delay } from "node:timers/promises";
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { SubscriptionStatus } from "@delino/accounts-protos/v1/credit_pb";
import { describe, test, type WebFixtures } from "@e2e-dev/web";
import { expect, type TestFixtures } from "e2e";
import {
  ACCOUNT_ID,
  ADMIN,
  checkoutUrl,
  OWNER,
} from "../src/testing/fake-api.ts";
import de from "../i18n/messages/de.json";
import fr from "../i18n/messages/fr.json";
import ptBR from "../i18n/messages/pt-BR.json";
import type {} from "./billing-confirmations.fixture.tsx";
import { waitForDialogExit } from "./dialog-exit.ts";

const FIXTURE = "/billing-confirmations";
const UUID_V7 =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
// The first generated account, which `?second-account` adds to the fixture.
const SECOND_ACCOUNT_ID = "0193a1b2-0001-7000-8000-000000000001";
const FIRST_CHECKOUT = checkoutUrl(ACCOUNT_ID);
const SECOND_CHECKOUT = checkoutUrl(SECOND_ACCOUNT_ID);
const toViewer = { [ADMIN]: BillingAccountRole.VIEWER };
const toAdmin = { [ADMIN]: BillingAccountRole.ADMIN };
const transferToAdmin = {
  [ADMIN]: BillingAccountRole.OWNER,
  [OWNER]: BillingAccountRole.ADMIN,
};
const transferBack = {
  [ADMIN]: BillingAccountRole.ADMIN,
  [OWNER]: BillingAccountRole.OWNER,
};

describe("billing confirmations after a role refresh", () => {
  for (const scenario of [
    {
      tab: "Overview",
      launch: "Cancel subscription",
      title: "Cancel the subscription?",
      rpc: "CancelSubscription",
      path: FIXTURE,
      revoke: toViewer,
      restore: toAdmin,
      revokedRole: "Viewer",
    },
    {
      tab: "Members",
      launch: "Remove Vera Viewer",
      title: "Remove Vera Viewer?",
      rpc: "RemoveMember",
      path: FIXTURE,
      revoke: toViewer,
      restore: toAdmin,
      revokedRole: "Viewer",
    },
    {
      tab: "Members",
      launch: "Make owner Vera Viewer",
      title: "Make Vera Viewer the owner?",
      rpc: "TransferOwnership",
      path: `${FIXTURE}?owner`,
      revoke: transferToAdmin,
      restore: transferBack,
      revokedRole: "Admin",
    },
    {
      tab: "Members",
      launch: "Leave billing account",
      title: "Leave this billing account?",
      rpc: "RemoveMember",
      action: "Leave as an Admin",
      path: FIXTURE,
      revoke: transferToAdmin,
      restore: transferBack,
      revokedRole: "Owner",
    },
    {
      tab: "Members",
      launch: "Leave billing account",
      title: "Leave this billing account?",
      rpc: "RemoveMember",
      action: "Leave as a Viewer",
      path: FIXTURE,
      startAsViewer: true,
      revoke: transferToAdmin,
      restore: { ...transferBack, ...toViewer },
      revokedRole: "Owner",
    },
  ]) {
    test(`dismisses ${scenario.action ?? scenario.rpc} after permission is revoked`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(scenario.path);
      if (scenario.startAsViewer) {
        await expect(screen.getByText("Your role: Admin")).toBeVisible();
        await browser.evaluate(
          (roles) =>
            window.billingConfirmations.setRoles(roles).then(() => null),
          toViewer,
        );
        await expect(screen.getByText("Your role: Viewer")).toBeVisible();
      }
      await screen.getByRole("link", scenario.tab).click();
      const launch = screen.getByRole("button", scenario.launch);
      await launch.last().click();
      await expect(
        screen.getByRole("alertdialog", scenario.title),
      ).toBeVisible();
      await app.screenshot("confirmation-open");

      await browser.evaluate(
        (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
        scenario.revoke,
      );
      await expect(
        screen.getByText(`Your role: ${scenario.revokedRole}`),
      ).toBeVisible();
      await expect(screen.getByRole("alertdialog")).toBeHidden();
      await expect(launch).toBeHidden();
      await app.screenshot("permission-revoked");

      await browser.evaluate(
        (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
        scenario.restore,
      );
      await expect(launch.last()).toBeVisible();
      await expect(screen.getByRole("alertdialog")).toBeHidden();
      await app.screenshot("permission-restored");
      await launch.last().click();
      await expect(
        screen.getByRole("alertdialog", scenario.title),
      ).toBeVisible();
      await browser.keyboard.press("Escape");
      await expect(screen.getByRole("alertdialog")).toBeHidden();
      expect(
        await browser.evaluate(
          (rpc) => window.billingConfirmations.actionRequests(rpc),
          scenario.rpc,
        ),
      ).toEqual([]);
    });
  }

  test("keeps Leave open when an Admin becomes a Viewer", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await screen.getByRole("link", "Members").click();
    await screen.getByRole("button", "Leave billing account").click();
    const dialog = screen.getByRole(
      "alertdialog",
      "Leave this billing account?",
    );
    await expect(dialog).toBeVisible();

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      toViewer,
    );
    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", "Leave billing account").click();

    await expect(browser).toHaveURL(app.baseUrl + "/billing");
    await expect(screen.getByText("No billing accounts yet")).toBeVisible();
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.actionRequests("RemoveMember"),
      ),
    ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: ADMIN }]);
  });

  test("keeps cancellation open when the last loaded role still permits it", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?owner`);
    await browser.evaluate(() => {
      window.billingConfirmations.moveClocks({
        wall: Date.parse("2026-11-24T00:00:00Z") - Date.now(),
        monotonic: 0,
      });
      return null;
    });
    await screen.getByRole("button", "Cancel subscription").click();
    const dialog = screen.getByRole("alertdialog", "Cancel the subscription?");
    await expect(dialog).toBeVisible();

    await browser.evaluate(() =>
      window.billingConfirmations.failAccountRefresh().then(() => null),
    );
    await expect(
      screen.getByText(/Delino Accounts is not available/),
    ).toBeVisible();
    await expect(dialog).toBeVisible();
    await app.screenshot("transient-refresh-failure");

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      transferToAdmin,
    );
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(dialog).toBeVisible();
    await app.screenshot("permission-retained");
    await dialog.getByRole("button", "Cancel subscription").click();
    await expect(screen.getByText(/Ends on/)).toBeVisible();
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.actionRequests("CancelSubscription"),
      ),
    ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: null }]);
  });
});

describe("manual top-up after a role refresh", () => {
  test("requires a new opening when payment access returns", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    const launch = screen.getByRole("button", "Top up", { exact: true });
    const dialog = screen.getByRole("dialog", "Top up credit");
    const amount = dialog.getByRole("textbox", "Amount (credits)");
    await launch.click();
    await amount.fill("40000");

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      toViewer,
    );
    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(dialog).toBeHidden();
    await expect(launch).toBeHidden();
    await app.screenshot("top-up-access-revoked");

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      toAdmin,
    );
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(dialog).toBeHidden();
    await expect(launch).toBeEnabled();
    await app.screenshot("top-up-access-restored");

    await launch.click();
    await expect(amount).toHaveValue("25000");
    await app.screenshot("top-up-opened-again");
    expect(
      await browser.evaluate(() => window.billingConfirmations.topUpRequests()),
    ).toEqual([]);
  });

  test("keeps the submitted amount and retry key when an Owner becomes an Admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?owner`);
    await expect(screen.getByText("Your role: Owner")).toBeVisible();
    await screen.getByRole("button", "Top up", { exact: true }).click();
    const dialog = screen.getByRole("dialog", "Top up credit");
    const amount = dialog.getByRole("textbox", "Amount (credits)");
    const submit = dialog.getByRole("button", "Top up", { exact: true });
    await amount.fill("40000");
    await browser.evaluate(() => {
      window.billingConfirmations.failNextTopUp();
      return null;
    });
    await submit.click();
    await expect(dialog.getByRole("alert")).toBeVisible();

    const beforeRefresh = await browser.evaluate(() =>
      window.billingConfirmations.topUpRequests(),
    );
    expect(beforeRefresh).toHaveLength(1);
    const first = beforeRefresh[0]!;
    expect(first.amount).toBe("40000000");
    expect(first.key).toMatch(UUID_V7);

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      transferToAdmin,
    );
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(dialog).toBeVisible();
    await expect(
      dialog.getByText("Submitted top-up: 40,000 credits."),
    ).toBeVisible();
    await app.screenshot("top-up-recovery-retained");
    await dialog.getByRole("button", "Retry top-up").click();
    await expect(dialog).toBeHidden();
    expect(
      await browser.evaluate(() => window.billingConfirmations.topUpRequests()),
    ).toEqual([first, first]);
  });
});

describe("manual top-up recovery", () => {
  test("reopens a held request and replays its original account, amount and key", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    const launch = screen.getByRole("button", "Top up", { exact: true });
    const dialog = screen.getByRole("dialog", "Top up credit");
    const retry = dialog.getByRole("button", "Retry top-up");
    const requests = () =>
      browser.evaluate(() => window.billingConfirmations.topUpRequests());

    const held = await browser.evaluate(() =>
      window.billingConfirmations.holdTopUp(),
    );
    await launch.click();
    await dialog.getByRole("textbox", "Amount (credits)").fill("30000");
    await dialog.getByRole("button", "Top up", { exact: true }).click();
    await expect(
      dialog.getByText("Waiting for the top-up response."),
    ).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await launch.click();
    await expect(
      dialog.getByText("Submitted top-up: 30,000 credits."),
    ).toBeVisible();
    await expect(retry).toBeDisabled();
    const [first] = await requests();
    expect(first).toEqual({
      billingAccountId: ACCOUNT_ID,
      amount: "30000000",
      key: expect.stringMatching(UUID_V7),
    });
    expect(await requests()).toEqual([first]);
    await app.screenshot("top-up-reopened-pending");

    await browser.evaluate(
      (index) => window.billingConfirmations.settleTopUp(index, true),
      held,
    );
    await expect(retry).toBeEnabled();
    await app.screenshot("top-up-reopened-retry");
    await retry.click();
    await expect(dialog).toBeHidden();
    expect(await requests()).toEqual([first, first]);
  });

  test("keeps an unresolved top-up reviewable while entering another amount", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    await screen.getByRole("button", { name: "Top up", exact: true }).click();
    const dialog = screen.getByRole("dialog", "Top up credit");
    const input = dialog.getByRole("textbox", "Amount (credits)");
    const submit = dialog.getByRole("button", { name: "Top up", exact: true });
    await input.fill("30000");
    await browser.evaluate(() => {
      window.billingConfirmations.failNextTopUp();
      return null;
    });
    await submit.click();
    await expect(
      dialog.getByText(
        "The payment result is unknown. Retry this top-up to check its result.",
      ),
    ).toBeVisible();

    const review = dialog.getByRole("button", {
      name: "Review 30,000 credits top-up from",
      exact: false,
    });
    await dialog.getByRole("button", { name: "Make another top-up" }).click();
    await expect(input).toHaveValue("25000");
    await expect(review).toBeVisible();
    await input.fill("45000");
    await expect(review).toBeVisible();

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("button", { name: "Top up", exact: true }).click();
    await expect(
      dialog.getByText("Submitted top-up: 30,000 credits."),
    ).toBeVisible();
    await dialog.getByRole("button", { name: "Make another top-up" }).click();
    await expect(input).toHaveValue("25000");
    await expect(review).toBeVisible();
    await review.click();
    await expect(
      dialog.getByText("Submitted top-up: 30,000 credits."),
    ).toBeVisible();
    await expect(
      dialog.getByText(
        "The payment result is unknown. Retry this top-up to check its result.",
      ),
    ).toBeVisible();

    const requests = await browser.evaluate(() =>
      window.billingConfirmations.topUpRequests(),
    );
    expect(requests).toHaveLength(1);
    expect(requests[0]!.amount).toBe("30000000");
    expect(requests[0]!.key).toMatch(UUID_V7);
  });

  for (const dismiss of [false, true]) {
    test(`replaces a first balance read from before an accepted top-up${dismiss ? " after the dialog was dismissed" : ""}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${FIXTURE}?first-balance=held`);
      await browser.evaluate(async () => {
        await window.billingConfirmations.waitForFirstBalanceRead();
        return null;
      });
      const reads = () =>
        browser.evaluate(() => window.billingConfirmations.balanceReadCount());
      expect(await reads()).toBe(1);
      const dialog = screen.getByRole("dialog", "Top up credit");
      const held = await browser.evaluate(() =>
        window.billingConfirmations.holdTopUp(),
      );
      await screen.getByRole("button", "Top up", { exact: true }).click();
      await dialog.getByRole("button", "Top up", { exact: true }).click();
      if (dismiss) {
        await browser.keyboard.press("Escape");
        await expect(dialog).toBeHidden();
      }
      await browser.evaluate((index) => {
        window.billingConfirmations.creditPayment();
        window.billingConfirmations.settleTopUp(index);
        return null;
      }, held);
      // The accepted top-up starts a replacement read; the held one is dropped.
      await expect.poll(reads).toBe(2);
      await expect(screen.getByText("22,345.678 credits")).toBeVisible();
      // Release the held read and wait for its stale response (12,345.678 credits) to
      // reach the page, so the assertions below run after it was delivered.
      const aborted = await browser.evaluate(() => {
        window.billingConfirmations.releaseFirstBalanceRead();
        return window.billingConfirmations.waitForFirstBalanceSettled();
      });
      expect(aborted).toBe(true);
      await expect(screen.getByText("22,345.678 credits")).toBeVisible();
      await expect(screen.getByText("12,345.678 credits")).toBeHidden();
      expect(await reads()).toBe(2);
      await app.screenshot("balance-after-top-up-replaced-first-read");
    });
  }

  test("keeps an additional payment pending when an earlier request is accepted", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    const launch = screen.getByRole("button", "Top up", { exact: true });
    const dialog = screen.getByRole("dialog", "Top up credit");
    const input = dialog.getByRole("textbox", "Amount (credits)");
    const submit = dialog.getByRole("button", "Top up", { exact: true });
    const readCount = () =>
      browser.evaluate(() => window.billingConfirmations.balanceReadCount());

    const first = await browser.evaluate(() =>
      window.billingConfirmations.holdTopUp(),
    );
    await launch.click();
    await input.fill("30000");
    await submit.click();
    await expect(
      dialog.getByText("Waiting for the top-up response."),
    ).toBeVisible();
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await launch.click();
    await dialog.getByRole("button", "Make another top-up").click();
    await expect(input).toHaveValue("25000");
    const additional = await browser.evaluate(() =>
      window.billingConfirmations.holdTopUp(),
    );
    await input.fill("30000");
    await submit.click();
    await expect(
      dialog.getByText("Waiting for the top-up response."),
    ).toBeVisible();
    const requests = await browser.evaluate(() =>
      window.billingConfirmations.topUpRequests(),
    );
    expect(requests).toHaveLength(2);
    expect(requests[0]!.amount).toBe(requests[1]!.amount);
    expect(requests[0]!.key).not.toBe(requests[1]!.key);
    const earlier = dialog.getByRole(
      "button",
      "Review 30,000 credits top-up from",
      {
        exact: false,
      },
    );
    await expect(earlier).toBeVisible();
    const reads = await readCount();

    await browser.evaluate(
      (index) => window.billingConfirmations.settleTopUp(index),
      first,
    );
    await expect.poll(readCount).toBeGreaterThan(reads);
    await expect(earlier).toBeHidden();
    await expect(
      dialog.getByText("Waiting for the top-up response."),
    ).toBeVisible();
    await expect(dialog.getByRole("button", "Retry top-up")).toBeDisabled();
    await expect(
      screen.getByText("Paddle accepted the 30,000 credits top-up.", {
        exact: false,
      }),
    ).toBeHidden();
    await app.screenshot("additional-top-up-after-late-acceptance");

    await browser.evaluate(
      (index) => window.billingConfirmations.settleTopUp(index),
      additional,
    );
    await expect(dialog).toBeHidden();
  });

  test("blocks an expired replay and opens a fresh draft on another account", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?two-accounts`);
    const launch = screen.getByRole("button", "Top up", { exact: true });
    const dialog = screen.getByRole("dialog", "Top up credit");
    const input = dialog.getByRole("textbox", "Amount (credits)");
    const submit = dialog.getByRole("button", "Top up", { exact: true });
    const requests = () =>
      browser.evaluate(() => window.billingConfirmations.topUpRequests());

    await launch.click();
    await input.fill("30000");
    await browser.evaluate(() => {
      window.billingConfirmations.failNextTopUp();
      return null;
    });
    await submit.click();
    const retry = dialog.getByRole("button", "Retry top-up");
    await expect(retry).toBeEnabled();
    // Move the clock without running the timer, then try to submit with the
    // old button still visible. The submit handler must check the deadline.
    await browser.evaluate(() =>
      window.billingConfirmations.advanceTopUpClock(),
    );
    await retry.click();
    await expect(
      dialog.getByText("The safe retry period has ended.", { exact: false }),
    ).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
    await app.screenshot("top-up-expired");

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("link", "Billing accounts", { exact: true }).click();
    await screen.getByRole("link", /Account 0001.*Owner/).click();
    await expect(
      screen.getByRole("heading", "Account 0001", { level: 1 }),
    ).toBeVisible();
    await launch.click();
    await expect(input).toHaveValue("25000");
    await expect(retry).toBeHidden();
    await submit.click();
    await expect(dialog).toBeHidden();
    const [first, second] = await requests();
    expect(first!.billingAccountId).toBe(ACCOUNT_ID);
    expect(second!.billingAccountId).toBe(
      "0193a1b2-0001-7000-8000-000000000001",
    );
    expect(first!.key).not.toBe(second!.key);
  });
});

describe("manual top-up review identifiers", () => {
  test("distinguishes same-amount attempts submitted within a second and selects each by keyboard", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    await browser.evaluate(() => window.billingConfirmations.freezeClocks());
    await screen.getByRole("button", "Top up", { exact: true }).click();
    const dialog = screen.getByRole("dialog", "Top up credit");
    const submit = dialog.getByRole("button", "Top up", { exact: true });
    for (let attempt = 1; attempt <= 3; attempt++) {
      if (attempt > 1) {
        await dialog.getByRole("button", "Make another top-up").click();
      }
      await browser.evaluate(() => {
        window.billingConfirmations.failNextTopUp();
        return null;
      });
      await submit.click();
      await expect(dialog.getByRole("button", "Retry top-up")).toBeEnabled();
    }
    const requests = await browser.evaluate(() =>
      window.billingConfirmations.topUpRequests(),
    );
    expect(requests).toHaveLength(3);
    expect(new Set(requests.map(({ key }) => key)).size).toBe(3);
    expect(requests.map(({ amount }) => amount)).toEqual([
      "25000000",
      "25000000",
      "25000000",
    ]);
    const reviews = dialog.getByRole("button", {
      name: /^Review 25,000 credits top-up from /,
    });
    await expect(reviews).toHaveCount(2);
    const labels = await reviews.allTextContents();
    expect(labels).toHaveLength(2);
    expect(new Set(labels).size).toBe(2);
    const references = [requests[0]!, requests[1]!].map(({ key }) =>
      key.slice(-8).toUpperCase(),
    );
    expect(labels[0]).toContain(references[0]!);
    expect(labels[1]).toContain(references[1]!);
    const unlabeled = labels.map((label, index) =>
      label.replace(`(reference ${references[index]!})`, "").trim(),
    );
    expect(unlabeled[0]).toBe(unlabeled[1]);

    for (const [index, reference] of references.entries()) {
      const review = dialog.getByRole("button", {
        name: new RegExp(`\\(reference ${reference}\\)$`),
      });
      await expect(review).toHaveCount(1);
      await review.focus();
      await expect(review).toBeFocused();
      await browser.keyboard.press("Enter");
      // Selecting an attempt makes it current, so its review button disappears
      // and the previously current attempt becomes reviewable.
      await expect(review).toHaveCount(0);
      await browser.evaluate(() => {
        window.billingConfirmations.failNextTopUp();
        return null;
      });
      await dialog.getByRole("button", "Retry top-up").click();
      await expect(dialog.getByRole("button", "Retry top-up")).toBeEnabled();
      const after = await browser.evaluate(() =>
        window.billingConfirmations.topUpRequests(),
      );
      expect(after).toHaveLength(4 + index);
      expect(after.at(-1)!.key).toBe(requests[index]!.key);
    }
    await expect(screen.getByRole("dialog", "Top up credit")).toBeVisible();
  });
});

describe("dialog and drawer action rows", () => {
  // Measures each element matching the selector: whether it lies inside the
  // dialog panel and the viewport, whether a center hit test reaches it, and
  // its row (top) so the test can tell a wrapped row from a single line.
  const measure = (browser: WebFixtures["browser"], selector: string) =>
    browser.evaluate((selector) => {
      const panel = document.querySelector(selector)!.closest("[role=dialog]")!;
      const bounds = panel.getBoundingClientRect();
      return [...document.querySelectorAll(selector + " > *")].map((item) => {
        const rect = item.getBoundingClientRect();
        const hit = document.elementFromPoint(
          rect.left + rect.width / 2,
          rect.top + rect.height / 2,
        );
        return {
          inside:
            rect.left >= bounds.left - 0.5 &&
            rect.right <= bounds.right + 0.5 &&
            rect.left >= 0 &&
            rect.right <= window.innerWidth,
          hit: hit !== null && item.contains(hit),
          top: Math.round(rect.top),
          text: item.textContent,
        };
      });
    }, selector);

  for (const [lang, messages] of Object.entries({
    de,
    fr,
    "pt-BR": ptBR,
  })) {
    test(`keeps every pending top-up action reachable at 320px in ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(
        ({ origin, language }) => {
          if (location.origin === origin) {
            localStorage.setItem(
              "delino.language.selection",
              JSON.stringify({ lang: language, generation: 1 }),
            );
          }
        },
        { origin: new URL(app.baseUrl).origin, language: lang },
      );
      await browser.setViewport({ width: 320, height: 900 });
      await app.open(FIXTURE);
      await expect(browser.locator("html")).toHaveAttribute("lang", lang);
      const held = await browser.evaluate(() =>
        window.billingConfirmations.holdTopUp(),
      );
      await screen.getByRole("button", messages["balance.topUp"]).click();
      const dialog = browser.locator("[role=dialog]");
      await dialog.getByRole("textbox", messages["topUp.amount"]).fill("30000");
      await dialog
        .getByRole("button", messages["topUp.submit"], { exact: true })
        .click();
      await browser.keyboard.press("Escape");
      await expect(dialog).toBeHidden();
      await waitForDialogExit(browser);
      await screen.getByRole("button", messages["balance.topUp"]).click();

      const labels = [
        messages["common.cancel"],
        messages["topUp.additional"],
        messages["topUp.retry"],
      ];
      await expect(
        dialog.getByRole("button", messages["topUp.retry"]),
      ).toBeVisible();
      const items = await measure(browser, ".dui-dialog-actions");
      expect(items.map((item) => item.text)).toEqual(labels);
      for (const item of items) {
        expect(item).toMatchObject({ inside: true, hit: true });
      }
      // The row wraps: not every action shares one line at this width.
      expect(new Set(items.map((item) => item.top)).size).toBeGreaterThan(1);
      await app.screenshot(`top-up-actions-320px-${lang}`);

      // Wrapping keeps DOM order: once the held request is settled and Retry
      // is enabled, Tab moves Cancel, another top-up, then Retry.
      await browser.evaluate(
        (index) => window.billingConfirmations.settleTopUp(index, true),
        held,
      );
      await expect(
        dialog.getByRole("button", messages["topUp.retry"]),
      ).toBeEnabled();
      await browser.evaluate(() => {
        document
          .querySelector<HTMLElement>(".dui-dialog-actions > :first-child")!
          .focus();
        return null;
      });
      const focused = [
        await browser.evaluate(
          () => document.activeElement?.textContent ?? null,
        ),
      ];
      for (let index = 1; index < labels.length; index += 1) {
        await browser.keyboard.press("Tab");
        focused.push(
          await browser.evaluate(
            () => document.activeElement?.textContent ?? null,
          ),
        );
      }
      expect(focused).toEqual(labels);
    });
  }

  test("keeps a fitting action row on one line on a wide viewport", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 1280, height: 900 });
    await app.open(FIXTURE);
    await screen.getByRole("button", "Top up", { exact: true }).click();
    const items = await measure(browser, ".dui-dialog-actions");
    expect(items).toHaveLength(2);
    expect(new Set(items.map((item) => item.top)).size).toBe(1);
    for (const item of items) {
      expect(item).toMatchObject({ inside: true, hit: true });
    }
  });

  test("wraps a synthetic Drawer action row at 320px and keeps a fitting one on a line", async ({
    app,
    browser,
  }) => {
    await browser.setViewport({ width: 320, height: 900 });
    await app.open(FIXTURE);
    const rows = await browser.evaluate(() => {
      const build = (labels: string[], width: number) => {
        const panel = document.createElement("div");
        panel.setAttribute("role", "dialog");
        panel.style.cssText = `width:${width}px;position:fixed;left:0;top:0;`;
        const row = document.createElement("div");
        row.className = "dui-drawer-actions";
        for (const label of labels) {
          const button = document.createElement("button");
          button.textContent = label;
          row.append(button);
        }
        panel.append(row);
        document.body.append(panel);
        const tops = [...row.children].map((item) =>
          Math.round(item.getBoundingClientRect().top),
        );
        const rects = [...row.children].map((item) =>
          item.getBoundingClientRect(),
        );
        panel.remove();
        return {
          lines: new Set(tops).size,
          inside: rects.every((rect) => rect.left >= 0 && rect.right <= width),
          end: rects[rects.length - 1].right,
        };
      };
      return {
        narrow: build(
          ["Weitere Aufladung vornehmen", "Aufladung erneut versuchen"],
          288,
        ),
        fitting: build(["Cancel", "Save"], 288),
      };
    });
    expect(rows.narrow).toMatchObject({ inside: true });
    expect(rows.narrow.lines).toBeGreaterThan(1);
    expect(rows.fitting).toMatchObject({ lines: 1, inside: true, end: 288 });
  });
});

describe("top-up retry window on the monotonic clock", () => {
  const HOUR = 60 * 60 * 1000;
  const MINUTE = 60 * 1000;
  const EXPIRED = "The safe retry period has ended.";

  // Submits 30,000 credits, makes the first request end with an ambiguous error and
  // leaves the dialog open on the Retry action.
  // With `freezeClocks`, both clocks stop before the submission, so the retry
  // window ends exactly 24 hours after the clock readings that `moveClocks`
  // then offsets.
  async function submitAmbiguousTopUp({
    app,
    browser,
    screen,
    freezeClocks = false,
  }: Pick<TestFixtures & WebFixtures, "app" | "browser" | "screen"> & {
    freezeClocks?: boolean;
  }) {
    await app.open(FIXTURE);
    await screen.getByRole("button", "Top up", { exact: true }).click();
    const dialog = screen.getByRole("dialog", "Top up credit");
    await dialog.getByRole("textbox", "Amount (credits)").fill("30000");
    if (freezeClocks) {
      await browser.evaluate(() => window.billingConfirmations.freezeClocks());
    }
    await browser.evaluate(() => {
      window.billingConfirmations.failNextTopUp();
      return null;
    });
    await dialog.getByRole("button", "Top up", { exact: true }).click();
    const retry = dialog.getByRole("button", "Retry top-up");
    await expect(retry).toBeEnabled();
    return {
      dialog,
      retry,
      requests: () =>
        browser.evaluate(() => window.billingConfirmations.topUpRequests()),
      moveClocks: (wall: number, monotonic: number) =>
        browser.evaluate(
          (clocks: { wall: number; monotonic: number }) =>
            window.billingConfirmations.moveClocks(clocks),
          { wall, monotonic },
        ),
    };
  }

  test("blocks a delayed-timer retry after the monotonic cutoff despite a wall-clock rollback", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
    });
    // Monotonic time passes 24 hours and one minute while the wall clock reads
    // only 23 hours and one minute. The expiry callback never runs.
    await moveClocks(23 * HOUR + MINUTE, 24 * HOUR + MINUTE);
    await retry.click();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
    await app.screenshot("top-up-expired-after-clock-rollback");
    await expect(screen.getByRole("dialog", "Top up credit")).toBeVisible();
  });

  test("expires after more than 24 monotonic hours and stays expired after a reopen", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
      freezeClocks: true,
    });
    // The one pending timer ends exactly at the cutoff, not after it.
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.expiryTimerDelays(),
      ),
    ).toEqual([24 * HOUR]);
    await moveClocks(23 * HOUR, 24 * HOUR);
    await browser.evaluate(() => window.billingConfirmations.runExpiryTimers());
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await screen.getByRole("button", "Top up", { exact: true }).click();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
  });

  test("stays expired after the wall clock returns inside the retry window", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
      freezeClocks: true,
    });
    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);

    // Only the wall clock passes the cutoff; the monotonic clock is unchanged.
    await moveClocks(25 * HOUR, 0);
    await screen.getByRole("button", { name: "Top up", exact: true }).click();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);

    await browser.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    await moveClocks(-25 * HOUR, 0);
    await screen.getByRole("button", { name: "Top up", exact: true }).click();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
  });

  test("keeps the retry one millisecond before the monotonic cutoff and expires it exactly at 24 hours", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
      freezeClocks: true,
    });
    // The wall clock stays inside the window, so the monotonic clock decides.
    await moveClocks(0, 24 * HOUR - 1);
    await expect(retry).toBeEnabled();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeHidden();
    // Exactly 24 hours after the submission leaves zero milliseconds, which
    // counts as ended. A strict `< 0` comparison would keep the retry.
    await moveClocks(0, 1);
    await browser.evaluate(() => window.billingConfirmations.runExpiryTimers());
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
  });

  test("delivers the expiry timer one millisecond early and expires when the clock reaches the cutoff", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
      freezeClocks: true,
    });
    await moveClocks(0, 24 * HOUR - 1);
    await browser.evaluate(() => window.billingConfirmations.runExpiryTimers());
    // One millisecond remains: the retry stays and the timer reschedules itself
    // with a short real timer instead of expiring.
    await expect(retry).toBeEnabled();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeHidden();
    await moveClocks(0, 1);
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
  });

  test("reschedules a timer that fires before the monotonic cutoff", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
      freezeClocks: true,
    });
    await moveClocks(HOUR, 20 * HOUR);
    await browser.evaluate(() => window.billingConfirmations.runExpiryTimers());
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeHidden();
    await expect(retry).toBeEnabled();
    // The replacement timer covers only the rest of the window.
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.expiryTimerDelays(),
      ),
    ).toEqual([4 * HOUR]);
    await moveClocks(0, 4 * HOUR);
    await browser.evaluate(() => window.billingConfirmations.runExpiryTimers());
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
  });

  test("still applies the wall-clock cutoff when it comes first", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
    });
    await moveClocks(24 * HOUR + MINUTE, HOUR);
    await retry.click();
    await expect(dialog.getByText(EXPIRED, { exact: false })).toBeVisible();
    await expect(retry).toBeHidden();
    expect(await requests()).toHaveLength(1);
  });

  test("reuses the account, amount and key for an eligible retry and uses a fresh key for another top-up", async ({
    app,
    browser,
    screen,
  }) => {
    const { dialog, retry, requests, moveClocks } = await submitAmbiguousTopUp({
      app,
      browser,
      screen,
    });
    await moveClocks(23 * HOUR, 23 * HOUR);
    await retry.click();
    await expect(dialog).toBeHidden();
    const [first, second] = await requests();
    expect(second).toEqual(first);
    expect(first!.billingAccountId).toBe(ACCOUNT_ID);
    expect(first!.amount).toBe("30000000");

    await browser.evaluate(() => {
      window.billingConfirmations.failNextTopUp();
      return null;
    });
    const launch = screen.getByRole("button", "Top up", { exact: true });
    await launch.click();
    await dialog.getByRole("textbox", "Amount (credits)").fill("30000");
    await dialog.getByRole("button", "Top up", { exact: true }).click();
    await expect(retry).toBeEnabled();
    await dialog.getByRole("button", "Make another top-up").click();
    await dialog.getByRole("textbox", "Amount (credits)").fill("30000");
    await dialog.getByRole("button", "Top up", { exact: true }).click();
    await expect.poll(async () => (await requests()).length).toBe(4);
    const [, , third, fourth] = await requests();
    expect(fourth!.amount).toBe(third!.amount);
    expect(fourth!.key).not.toBe(third!.key);
  });
});

describe("cancellation confirmation after a subscription refresh", () => {
  for (const scenario of [
    {
      name: "scheduled cancellation",
      subscription: {
        status: SubscriptionStatus.ACTIVE,
        cancelAtPeriodEnd: true,
      },
      refreshedState: "Resume subscription",
    },
    {
      name: "completed cancellation",
      subscription: {
        status: SubscriptionStatus.CANCELED,
        cancelAtPeriodEnd: false,
      },
      refreshedState: "Canceled",
    },
  ]) {
    test(`dismisses and clears the dialog after ${scenario.name}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(FIXTURE);
      await browser.evaluate(() => {
        window.billingConfirmations.moveClocks({
          wall: Date.parse("2026-11-24T00:00:00Z") - Date.now(),
          monotonic: 0,
        });
        return null;
      });
      await expect(screen.getByText("Your role: Admin")).toBeVisible();
      const launch = screen.getByRole("button", "Cancel subscription");
      const dialog = screen.getByRole(
        "alertdialog",
        "Cancel the subscription?",
      );
      await launch.click();
      await expect(dialog).toBeVisible();

      await browser.evaluate(
        (next) =>
          window.billingConfirmations.setSubscription(next).then(() => null),
        scenario.subscription,
      );
      await expect(
        screen.getByText(scenario.refreshedState, { exact: true }),
      ).toBeVisible();
      await expect(dialog).toBeHidden();
      await expect(launch).toBeHidden();
      await app.screenshot("cancellation-unavailable");

      await browser.evaluate(
        (next) =>
          window.billingConfirmations.setSubscription(next).then(() => null),
        { status: SubscriptionStatus.ACTIVE, cancelAtPeriodEnd: false },
      );
      await expect(launch).toBeVisible();
      await expect(dialog).toBeHidden();
      await app.screenshot("cancellation-available-again");
      await launch.click();
      await expect(dialog).toBeVisible();
      expect(
        await browser.evaluate(() =>
          window.billingConfirmations.actionRequests("CancelSubscription"),
        ),
      ).toEqual([]);
    });
  }

  for (const scenario of [
    {
      period: "a completed paid period",
      now: "2026-12-08T00:00:00Z",
      beforeCancellation: "The paid period ended on",
      afterCancellation: "The paid period ended on",
    },
    {
      period: "a paid period still in progress",
      now: "2026-11-24T00:00:00Z",
      beforeCancellation: "Renews on",
      afterCancellation: "Ends on",
    },
  ]) {
    test(`keeps the dialog open through a retryable subscription refresh error with ${scenario.period}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(FIXTURE);
      const periodEnd = await browser.evaluate((now) => {
        window.billingConfirmations.freezeClocks();
        window.billingConfirmations.moveClocks({
          wall: Date.parse(now) - Date.now(),
          monotonic: 0,
        });
        // Format the fake API's period end in the browser's time zone.
        return new Date("2026-12-01T00:00:00Z").toLocaleDateString("en", {
          dateStyle: "medium",
        });
      }, scenario.now);
      await screen.getByRole("button", "Cancel subscription").click();
      const dialog = screen.getByRole(
        "alertdialog",
        "Cancel the subscription?",
      );
      await expect(dialog).toBeVisible();
      const activeWarning = dialog.getByText(
        `It stays active until ${periodEnd}. After that, linked organizations cannot use paid features. You can resume it before then.`,
      );
      const pastDueWarning = dialog.getByText(
        "This sends a request to cancel the subscription at the end of the paid period. After that, linked organizations cannot use paid features.",
      );
      await expect(activeWarning).toBeVisible();
      await expect(pastDueWarning).toBeHidden();
      const inactiveNotice = screen.getByText(
        "Your subscription is paused or a renewal payment is overdue.",
      );
      await expect(inactiveNotice).toBeHidden();

      await browser.evaluate(() =>
        window.billingConfirmations.failSubscriptionRefresh().then(() => null),
      );
      const retryNotice = screen.getByText(/Delino Accounts is not available/);
      await expect(retryNotice).toBeVisible();
      await expect(dialog).toBeVisible();
      await app.screenshot("subscription-refresh-failed");

      await browser.evaluate(
        (next) =>
          window.billingConfirmations.setSubscription(next).then(() => null),
        { status: SubscriptionStatus.PAST_DUE, cancelAtPeriodEnd: false },
      );
      await expect(screen.getByText("Subscription inactive")).toBeVisible();
      await expect(inactiveNotice).toBeVisible();
      await expect(retryNotice).toBeHidden();
      await expect(dialog).toBeVisible();
      await expect(pastDueWarning).toBeVisible();
      await expect(activeWarning).toBeHidden();
      await expect(
        screen.getByText(`${scenario.beforeCancellation} ${periodEnd}.`, {
          exact: true,
        }),
      ).toBeVisible();
      await app.screenshot("cancellation-past-due-warning");
      await dialog.getByRole("button", "Cancel subscription").click();
      await expect(dialog).toBeHidden();
      await expect(
        screen.getByRole("button", "Resume subscription"),
      ).toBeVisible();
      await expect(
        screen.getByText(`${scenario.afterCancellation} ${periodEnd}.`, {
          exact: true,
        }),
      ).toBeVisible();
      expect(
        await browser.evaluate(() =>
          window.billingConfirmations.actionRequests("CancelSubscription"),
        ),
      ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: null }]);
    });
  }
});

describe("subscription Resume pending announcement", () => {
  for (const [locale, language, resume, pending, cancel] of [
    ["en", "English", "Resume subscription", "Loading", "Cancel subscription"],
    ["ko", "한국어", "구독 재개", "불러오는 중", "구독 취소"],
  ] as const) {
    test(`announces a delayed Resume in ${language}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(FIXTURE);
      await browser.evaluate(() => {
        window.billingConfirmations.moveClocks({
          wall: Date.parse("2026-11-24T00:00:00Z") - Date.now(),
          monotonic: 0,
        });
        return null;
      });
      await screen.getByRole("combobox", "Language").click();
      await screen.getByRole("option", language).click();
      await browser.evaluate(
        (status) =>
          window.billingConfirmations
            .setSubscription({ status, cancelAtPeriodEnd: true })
            .then(() => null),
        SubscriptionStatus.ACTIVE,
      );
      await browser.evaluate(() => {
        window.billingConfirmations.holdResume();
        return null;
      });

      const action = screen.getByRole("button", resume);
      const announcement = browser.locator(
        '[data-ui-sdk-announcer][role="status"][aria-live="polite"]',
      );
      await expect(announcement).toHaveText("");
      await action.click();
      await expect(action).toHaveAttribute("aria-busy", "true");
      await expect(announcement).toHaveText(pending);
      await app.screenshot(`resume-pending-${locale}`);

      await browser.evaluate(() => {
        window.billingConfirmations.releaseResume();
        return null;
      });
      await expect(action).toHaveCount(0);
      await expect(screen.getByRole("button", cancel)).toBeEnabled();
      await app.screenshot(`resume-settled-${locale}`);
    });
  }
});

describe("direct top-up", () => {
  test("accepts the charge after one request and closes the dialog", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    const dialog = screen.getByRole("dialog", "Top up credit");
    await screen.getByRole("button", "Top up", { exact: true }).click();
    await dialog.getByRole("button", "Top up", { exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(
      screen
        .getByRole("listitem")
        .getByText("Paddle accepted the 25,000 credits top-up.", {
          exact: false,
        }),
    ).toBeVisible();
    expect(
      await browser.evaluate(() => window.billingConfirmations.topUpRequests()),
    ).toHaveLength(1);
  });
});

describe("subscription checkout launch", () => {
  async function holdCheckout(
    browser: WebFixtures["browser"],
    noContent = false,
  ) {
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    let navigations = 0;
    await browser.route(`${FIRST_CHECKOUT}*`, async (route) => {
      if (++navigations === 1) {
        await held;
        if (noContent) {
          await route.fulfill({ status: 204 });
          return;
        }
      }
      await route.fulfill({
        status: 200,
        contentType: "text/html",
        body: "<h1>Hosted checkout</h1>",
      });
    });
    return { release, count: () => navigations };
  }

  test("keeps checkout guarded when Overview pushes a history entry", async ({
    app,
    browser,
    screen,
  }) => {
    const checkout = await holdCheckout(browser, true);
    await app.open(`${FIXTURE}?checkout=hosted&owner`);
    await browser.evaluate(() => {
      history.replaceState(null, "", "?source=link");
      window.addEventListener("keydown", (event) => {
        if (event.key !== "o") return;
        const action = document.activeElement as HTMLElement;
        document
          .querySelector<HTMLAnchorElement>(`a[href="${location.pathname}"]`)!
          .click();
        action.focus();
      });
      return null;
    });
    await screen.getByRole("button", "Start subscription").focus();
    try {
      await browser.keyboard.press("Enter");
      await expect.poll(checkout.count).toBe(1);
      await browser.keyboard.press("o");
      await delay(750);
      await browser.keyboard.press("Enter");
    } finally {
      checkout.release();
    }
    expect(await browser.evaluate(() => location.search)).toBe("");
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.actionRequests("StartSubscription"),
      ),
    ).toHaveLength(1);
    expect(checkout.count()).toBe(1);
    const continuation = screen.getByRole("button", "Continue checkout");
    await expect(continuation).toBeFocused();
    await expect(continuation).toBeDisabled();
    await browser.keyboard.press("Escape");
    await expect(continuation).toBeEnabled();
  });

  test("stops the hosted load when payment access ends before a retry", async ({
    app,
    browser,
    screen,
  }) => {
    const checkout = await holdCheckout(browser);
    await app.open(`${FIXTURE}?checkout=hosted`);
    await browser.evaluate((roles) => {
      window.addEventListener("keydown", (event) => {
        if (event.key === "v") void window.billingConfirmations.setRoles(roles);
      });
      return null;
    }, toViewer);
    await screen.getByRole("button", "Start subscription").focus();
    try {
      await browser.keyboard.press("Enter");
      await expect.poll(checkout.count).toBe(1);
      await browser.keyboard.press("v");
      await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    } finally {
      checkout.release();
    }
    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      toAdmin,
    );
    const continuation = screen.getByRole("button", "Continue checkout");
    await expect(continuation).toBeEnabled();
    await continuation.click();
    await expect(screen.getByRole("heading", "Hosted checkout")).toBeVisible();
    expect(checkout.count()).toBe(2);
  });

  for (const [width, stop] of [
    [320, true],
    [1280, false],
  ] as const) {
    test(`blocks a second Enter during hosted checkout navigation at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      const checkout = await holdCheckout(browser, true);
      await app.open(`${FIXTURE}?checkout=hosted&owner`);
      const start = screen.getByRole("button", "Start subscription");
      const continuation = screen.getByRole("button", "Continue checkout");
      await start.focus();
      // Stop the navigation in the page. The browser driver waits for
      // navigation to settle before it can evaluate another script.
      await browser.evaluate((stop) => {
        let presses = 0;
        window.addEventListener("keyup", (event) => {
          if (event.key !== "Enter" || ++presses !== 2) return;
          const action = document.activeElement;
          document.body.dataset.checkoutDisabled =
            action?.getAttribute("aria-disabled") ?? "false";
          if (stop) window.stop();
        });
        return null;
      }, stop);
      try {
        await browser.keyboard.press("Enter");
        await expect.poll(checkout.count).toBe(1);
        // Repeat the reported key press while the destination is still loading.
        await delay(750);
        await browser.keyboard.press("Enter");
      } finally {
        checkout.release();
      }
      expect(
        await browser.evaluate(
          () => document.body.dataset.checkoutDisabled ?? null,
        ),
      ).toBe("true");
      if (!stop) {
        // A 204 response leaves the document in place without an abort event.
        await expect(continuation).toBeDisabled();
        await browser.keyboard.press("Escape");
      }
      await expect(continuation).toBeEnabled();
      expect(
        await browser.evaluate(() =>
          window.billingConfirmations.actionRequests("StartSubscription"),
        ),
      ).toHaveLength(1);
      expect(checkout.count()).toBe(1);
      await continuation.click();
      await expect(
        screen.getByRole("heading", "Hosted checkout"),
      ).toBeVisible();
      expect(checkout.count()).toBe(2);
    });

    test(`stops loading on Escape and allows checkout again after Back at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      const checkout = await holdCheckout(browser);
      await app.open(`${FIXTURE}?checkout=hosted&owner`);
      await screen.getByRole("button", "Start subscription").focus();
      const continuation = screen.getByRole("button", "Continue checkout");
      try {
        await browser.keyboard.press("Enter");
        await expect.poll(checkout.count).toBe(1);
        await browser.keyboard.press("Escape");
        await expect(continuation).toBeEnabled();
      } finally {
        checkout.release();
      }
      // Back may reload the fixture instead of restoring it from memory.
      await browser.evaluate((path) => {
        history.replaceState(null, "", path);
        return null;
      }, `${FIXTURE}?checkout=hosted&owner&pending`);
      await continuation.click();
      const hosted = screen.getByRole("heading", "Hosted checkout");
      await expect(hosted).toBeVisible();
      await browser.back();
      await expect(continuation).toBeEnabled();
      await continuation.click();
      await expect(hosted).toBeVisible();
      expect(checkout.count()).toBe(3);
    });
  }

  test("opens the checkout while a post-start credit read is pending", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=response`);
    const action = screen.getByRole("button", "Start subscription");
    await expect(action).toBeEnabled();
    await browser.evaluate(() => {
      window.billingConfirmations.holdBalanceReads();
      [...document.querySelectorAll("button")]
        .find((button) => button.textContent?.trim() === "Start subscription")!
        .click();
      return null;
    });
    await browser.evaluate(async () => {
      await window.billingConfirmations.waitForStartResponse();
      window.billingConfirmations.releaseStartResponse();
      await window.billingConfirmations.waitForHeldBalanceRead();
      return null;
    });
    // The credit read is still held, yet the checkout opened.
    await expect
      .poll(
        async () =>
          (
            await browser.evaluate(() =>
              window.billingConfirmations.checkoutState(),
            )
          ).openedCheckouts,
      )
      .toEqual([FIRST_CHECKOUT]);
    await app.screenshot("checkout-opened-while-credit-read-pending");
    await browser.evaluate(() => {
      window.billingConfirmations.releaseBalanceReads();
      return null;
    });
  });

  for (const scenario of [
    "rearming before the release",
    "waiting before rearming",
  ] as const) {
    test(`settles a held credit read when ${scenario}`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${FIXTURE}?checkout=response`);
      await expect(
        screen.getByRole("button", "Start subscription"),
      ).toBeEnabled();
      const balanceReads = () =>
        browser.evaluate(
          () => window.billingConfirmations.checkoutState().balanceReads,
        );
      const readsBefore = await balanceReads();
      await browser.evaluate(async (scenario) => {
        const fixture = window.billingConfirmations;
        fixture.holdBalanceReads();
        let started: Promise<void> | undefined;
        if (scenario === "waiting before rearming") {
          started = fixture.waitForHeldBalanceRead();
          fixture.holdBalanceReads();
        }
        [...document.querySelectorAll("button")]
          .find(
            (button) => button.textContent?.trim() === "Start subscription",
          )!
          .click();
        await fixture.waitForStartResponse();
        fixture.releaseStartResponse();
        await (started ?? fixture.waitForHeldBalanceRead());
        return null;
      }, scenario);
      // A held read does not reach the fake API until its release.
      expect(await balanceReads()).toBe(readsBefore);
      await browser.evaluate((scenario) => {
        if (scenario === "rearming before the release") {
          window.billingConfirmations.holdBalanceReads();
        }
        window.billingConfirmations.releaseBalanceReads();
        return null;
      }, scenario);
      await expect.poll(balanceReads).toBeGreaterThan(readsBefore);
    });
  }

  test("holds a rejected start response until its release", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=response`);
    const start = screen.getByRole("button", "Start subscription");
    const error = screen.getByText(/Delino Accounts is not available/);
    await expect(start).toBeEnabled();
    await browser.evaluate(() => {
      window.billingConfirmations.failNextSubscriptionStart();
      return null;
    });
    await start.click();
    await browser.evaluate(() =>
      window.billingConfirmations.waitForStartResponse().then(() => null),
    );
    await expect(start).toBeDisabled();
    await expect(error).toHaveCount(0);

    await browser.evaluate(() => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    // The app shows this message for the injected `Unavailable` error.
    await expect(error).toBeVisible();
    await expect(start).toBeEnabled();
    await app.screenshot("checkout-held-request-rejected");
  });

  for (const [locale, language, delay] of [
    ["ko", "한국어", "the start request"],
    ["en", "English", "none"],
  ] as const) {
    test(`opens the checkout in ${language} after a language choice (${delay})`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${FIXTURE}?checkout=response`);
      const action = screen.getByRole("button", "Start subscription");
      await expect(action).toBeEnabled();
      await action.click();
      await browser.evaluate(async () => {
        await window.billingConfirmations.waitForStartResponse();
        return null;
      });
      if (locale === "ko") {
        await screen.getByRole("combobox", "Language").click();
        await screen.getByRole("option", language).click();
        // The language select shows the pending language while the catalog
        // chunk loads, and checkout reads the committed language. Wait for
        // the committed Korean catalog before releasing the start response.
        await expect(browser.locator("html")).toHaveAttribute("lang", "ko");
        await expect(screen.getByRole("combobox", "언어")).toBeVisible();
      }
      await browser.evaluate(async () => {
        window.billingConfirmations.releaseStartResponse();
        return null;
      });
      await expect
        .poll(
          async () =>
            (
              await browser.evaluate(() =>
                window.billingConfirmations.checkoutState(),
              )
            ).openedLocales,
        )
        .toEqual([locale]);
    });
  }

  for (const [label, query] of [
    ["Start subscription", ""],
    ["Continue checkout", "&pending"],
  ] as const) {
    test(`accepts one ${label} activation while the request is pending`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${FIXTURE}?checkout=response${query}`);
      const action = screen.getByRole("button", label);
      const continuation = screen.getByRole("button", "Continue checkout");
      const startRequests = () =>
        browser.evaluate(() =>
          window.billingConfirmations.actionRequests("StartSubscription"),
        );
      const openedCheckouts = () =>
        browser.evaluate(
          () => window.billingConfirmations.checkoutState().openedCheckouts,
        );

      await expect(action).toBeEnabled();
      await browser.evaluate((label) => {
        const button = [...document.querySelectorAll("button")].find(
          (candidate) => candidate.textContent?.trim() === label,
        )!;
        button.click();
        button.click();
        return null;
      }, label);
      await browser.evaluate(async () => {
        await window.billingConfirmations.waitForStartResponse();
        return null;
      });
      await expect(action).toBeDisabled();
      expect(await startRequests()).toHaveLength(1);
      await app.screenshot(`checkout-request-${label}`);

      // A status refresh can hide and then recreate the button while the
      // request is pending. The new button belongs to the same attempt.
      for (const status of [
        SubscriptionStatus.ACTIVE,
        SubscriptionStatus.PENDING,
      ]) {
        await browser.evaluate(
          (status) =>
            window.billingConfirmations
              .setSubscription({ status, cancelAtPeriodEnd: false })
              .then(() => null),
          status,
        );
        if (status === SubscriptionStatus.ACTIVE) {
          await expect(continuation).toBeHidden();
        }
      }
      await expect(continuation).toBeDisabled();
      await browser.evaluate(() => {
        [...document.querySelectorAll("button")]
          .find((button) => button.textContent?.trim() === "Continue checkout")!
          .click();
        return null;
      });
      expect(await startRequests()).toHaveLength(1);
      expect(await openedCheckouts()).toEqual([]);

      await browser.evaluate(() => {
        window.billingConfirmations.releaseStartResponse();
        return null;
      });
      await expect(continuation).toBeEnabled();
      expect(await openedCheckouts()).toEqual([FIRST_CHECKOUT]);
      await continuation.click();
      await expect
        .poll(openedCheckouts)
        .toEqual([FIRST_CHECKOUT, FIRST_CHECKOUT]);
      await expect(continuation).toBeEnabled();
      expect(await startRequests()).toHaveLength(2);
    });
  }

  test("discards a delayed checkout after polling confirms activation", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?owner&checkout=response&pending`);
    const continuation = screen.getByRole("button", "Continue checkout");
    const topUp = screen.getByRole("button", "Top up", { exact: true });
    await continuation.click();
    await browser.evaluate(async () => {
      const fixture = window.billingConfirmations;
      await fixture.waitForStartResponse();
      fixture.activateOnNextPoll();
      return null;
    });
    await expect(continuation).toBeHidden();
    await expect(topUp).toBeEnabled();

    // The successful start still refreshes the subscription. Wait for that
    // read before checking that the held response did not open checkout.
    const readState = () =>
      browser.evaluate(() => window.billingConfirmations.checkoutState());
    const before = await readState();
    await browser.evaluate(() => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    await expect
      .poll(async () => (await readState()).subscriptionReads)
      .toBeGreaterThan(before.subscriptionReads);
    const after = await readState();
    expect(after.openedCheckouts).toEqual([]);
    expect(after.rememberedCheckout).toBe(false);
    await expect(topUp).toBeEnabled();
  });

  test("allows another launch after a request or the checkout fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=open`);
    const start = screen.getByRole("button", "Start subscription");
    const continuation = screen.getByRole("button", "Continue checkout");
    await browser.evaluate(() => {
      window.billingConfirmations.failNextSubscriptionStart();
      return null;
    });
    await start.click();
    await expect(
      screen.getByText(/Delino Accounts is not available/),
    ).toBeVisible();
    await expect(start).toBeEnabled();
    await app.screenshot("checkout-request-rejected");

    await browser.evaluate(() =>
      window.billingConfirmations.failNextCheckout(),
    );
    await start.click();
    const error = screen.getByText("Something went wrong. Try again.");
    await expect(error).toBeVisible();
    await expect(
      screen.getByText("Fixture checkout error details"),
    ).toHaveCount(0);
    await expect(continuation).toBeEnabled();
    await app.screenshot("checkout-open-rejected");

    await continuation.click();
    await expect(error).toHaveCount(0);
    await expect(continuation).toBeEnabled();
    expect(
      await browser.evaluate(
        () => window.billingConfirmations.checkoutState().openedCheckouts,
      ),
    ).toEqual([FIRST_CHECKOUT]);
  });

  test("leaves the app for the hosted checkout page in the app language", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.route(`${FIRST_CHECKOUT}*`, (route) =>
      route.fulfill({
        status: 200,
        contentType: "text/html",
        body: "<h1>Hosted checkout</h1>",
      }),
    );
    await app.open(`${FIXTURE}?checkout=hosted`);
    await screen.getByRole("button", "Start subscription").click();
    await expect(screen.getByRole("heading", "Hosted checkout")).toBeVisible();
    expect(await browser.evaluate(() => window.location.href)).toBe(
      `${FIRST_CHECKOUT}&locale=en`,
    );
  });

  for (const [action, pending] of [
    [ptBR["subscription.start"], ""],
    [ptBR["subscription.continueCheckout"], "&pending"],
  ]) {
    test(`opens checkout without URL.parse from ${action}`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript((origin) => {
        if (location.origin === origin) {
          Reflect.deleteProperty(URL, "parse");
          localStorage.setItem(
            "delino.language.selection",
            JSON.stringify({ lang: "pt-BR", generation: 1 }),
          );
        }
      }, new URL(app.baseUrl).origin);
      const checkoutAddress = `${FIRST_CHECKOUT}&theme=dark&locale=en`;
      await browser.route(`${FIRST_CHECKOUT}*`, (route) =>
        route.fulfill({
          status: 200,
          contentType: "text/html",
          body: "<h1>Hosted checkout</h1>",
        }),
      );
      await app.open(
        `${FIXTURE}?checkout=hosted${pending}&checkout-url=${encodeURIComponent(checkoutAddress)}`,
      );
      await screen.getByRole("button", action).click();

      await expect(
        screen.getByRole("heading", "Hosted checkout"),
      ).toBeVisible();
      expect(await browser.evaluate(() => window.location.href)).toBe(
        `${FIRST_CHECKOUT}&theme=dark&locale=pt-BR`,
      );
    });
  }

  test("drops a settled start error when payment access ends and not when it returns", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=open`);
    const start = screen.getByRole("button", "Start subscription");
    const error = screen.getByText(/Delino Accounts is not available/);
    await browser.evaluate(() => {
      window.billingConfirmations.failNextSubscriptionStart();
      return null;
    });
    await start.click();
    await expect(error).toBeVisible();

    await browser.evaluate(async (roles) => {
      await window.billingConfirmations.setRoles(roles);
      return null;
    }, toViewer);
    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(error).toHaveCount(0);
    await app.screenshot("checkout-error-dropped-viewer");

    await browser.evaluate(async (roles) => {
      await window.billingConfirmations.setRoles(roles);
      return null;
    }, toAdmin);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(start).toBeEnabled();
    await expect(error).toHaveCount(0);

    // A new checkout can still show its own failure.
    await browser.evaluate(() => {
      window.billingConfirmations.failNextSubscriptionStart();
      return null;
    });
    await start.click();
    await expect(error).toBeVisible();
    await app.screenshot("checkout-error-new-attempt");
  });

  test("does not open the checkout of an old account after an account switch", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=response&second-account`);
    const start = screen.getByRole("button", "Start subscription");
    const continuation = screen.getByRole("button", "Continue checkout");
    const readState = () =>
      browser.evaluate(() => window.billingConfirmations.checkoutState());
    await start.click();
    await browser.evaluate(() =>
      window.billingConfirmations.waitForStartResponse().then(() => null),
    );

    await screen.getByRole("link", "Billing accounts", { exact: true }).click();
    await screen.getByRole("link", /Account 0001.*Owner/).click();
    await start.click();
    await expect(continuation).toBeEnabled();
    // The selected account has its own checkout, so a launch that reused the
    // page of the previous account would differ from it.
    expect(SECOND_CHECKOUT).not.toBe(FIRST_CHECKOUT);
    const before = await readState();
    expect(before.openedCheckouts).toEqual([SECOND_CHECKOUT]);
    await browser.evaluate(() => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    await expect
      .poll(async () => (await readState()).balanceReads)
      .toBeGreaterThan(before.balanceReads);
    await expect(continuation).toBeEnabled();
    expect((await readState()).openedCheckouts).toEqual([SECOND_CHECKOUT]);
    await app.screenshot("checkout-account-switched");
  });
});

describe("subscription checkout after a role refresh", () => {
  test("abandons checkout when payment access is revoked during the request", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=response`);
    const start = screen.getByRole("button", "Start subscription");
    const continueCheckout = screen.getByRole("button", "Continue checkout");
    const readState = () =>
      browser.evaluate(() => window.billingConfirmations.checkoutState());
    await expect(start).toBeEnabled();
    const initialBalanceReads = (await readState()).balanceReads;
    await start.click();
    await browser.evaluate(async (roles) => {
      await window.billingConfirmations.waitForStartResponse();
      await window.billingConfirmations.setRoles(roles);
      return null;
    }, toViewer);
    await expect(screen.getByText("Your role: Viewer")).toBeVisible();
    await expect(start).toBeHidden();
    await expect(continueCheckout).toBeHidden();
    await browser.evaluate(() => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    await expect(
      screen.getByText("Waiting for payment", { exact: true }),
    ).toBeVisible();
    await expect
      .poll(async () => (await readState()).balanceReads)
      .toBeGreaterThan(initialBalanceReads);
    expect((await readState()).openedCheckouts).toEqual([]);
    await app.screenshot("checkout-viewer-response");

    await browser.evaluate(async (roles) => {
      await window.billingConfirmations.setRoles(roles);
      return null;
    }, toAdmin);
    await expect(continueCheckout).toBeEnabled();
    expect((await readState()).openedCheckouts).toEqual([]);
    await continueCheckout.click();
    await expect
      .poll(async () => (await readState()).openedCheckouts)
      .toEqual([FIRST_CHECKOUT]);
    await expect(continueCheckout).toBeEnabled();
    await app.screenshot("checkout-fresh-attempt-response");
  });

  test("finishes a pending checkout when Owner becomes Admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?owner&checkout=response`);
    await screen.getByRole("button", "Start subscription").click();
    await browser.evaluate(async (roles) => {
      await window.billingConfirmations.waitForStartResponse();
      await window.billingConfirmations.setRoles(roles);
      return null;
    }, transferToAdmin);
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await browser.evaluate(async () => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    await expect(screen.getByRole("button", "Continue checkout")).toBeEnabled();
    expect(
      await browser.evaluate(
        () => window.billingConfirmations.checkoutState().openedCheckouts,
      ),
    ).toEqual([FIRST_CHECKOUT]);
    await app.screenshot("checkout-permission-retained");
  });
});
