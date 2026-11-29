// SPDX-License-Identifier: Apache-2.0
import { BillingAccountRole } from "@delino/accounts-protos/v1/billing_account_pb";
import { SubscriptionStatus } from "@delino/accounts-protos/v1/credit_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { ACCOUNT_ID, ADMIN, OWNER } from "../src/testing/fake-api.ts";
import type {} from "./billing-confirmations.fixture.tsx";

const FIXTURE = "/billing-confirmations";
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
      launch: "Remove",
      title: "Remove Vera Viewer?",
      rpc: "RemoveMember",
      path: FIXTURE,
      revoke: toViewer,
      restore: toAdmin,
      revokedRole: "Viewer",
    },
    {
      tab: "Members",
      launch: "Make owner",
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
      await screen.getByRole("tab", scenario.tab).click();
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
    await screen.getByRole("tab", "Members").click();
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
    const amount = dialog.getByRole("textbox", "Amount (USD)");
    await launch.click();
    await amount.fill("40.00");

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
    await expect(amount).toHaveValue("25.00");
    await app.screenshot("top-up-opened-again");
    expect(
      await browser.evaluate(() => window.billingConfirmations.topUpRequests()),
    ).toEqual([]);
  });

  test("keeps the draft and retry key when an Owner becomes an Admin", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?owner`);
    await expect(screen.getByText("Your role: Owner")).toBeVisible();
    await screen.getByRole("button", "Top up", { exact: true }).click();
    const dialog = screen.getByRole("dialog", "Top up credit");
    const amount = dialog.getByRole("textbox", "Amount (USD)");
    const submit = dialog.getByRole("button", "Top up", { exact: true });
    await amount.fill("40.00");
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
    expect(first.key).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );

    await browser.evaluate(
      (roles) => window.billingConfirmations.setRoles(roles).then(() => null),
      transferToAdmin,
    );
    await expect(screen.getByText("Your role: Admin")).toBeVisible();
    await expect(dialog).toBeVisible();
    await expect(amount).toHaveValue("40.00");
    await app.screenshot("top-up-draft-retained");
    await submit.click();
    await expect(dialog).toBeHidden();
    expect(
      await browser.evaluate(() => window.billingConfirmations.topUpRequests()),
    ).toEqual([first, first]);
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

  test("keeps the dialog open through a retryable subscription refresh error", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(FIXTURE);
    await screen.getByRole("button", "Cancel subscription").click();
    const dialog = screen.getByRole("alertdialog", "Cancel the subscription?");
    await expect(dialog).toBeVisible();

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
    await expect(screen.getByText("Payment overdue")).toBeVisible();
    await expect(retryNotice).toBeHidden();
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", "Cancel subscription").click();
    await expect(dialog).toBeHidden();
    await expect(screen.getByText(/Ends on/)).toBeVisible();
    expect(
      await browser.evaluate(() =>
        window.billingConfirmations.actionRequests("CancelSubscription"),
      ),
    ).toEqual([{ billingAccountId: ACCOUNT_ID, userId: null }]);
  });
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

describe("subscription checkout launch", () => {
  for (const [label, query] of [
    ["Start subscription", ""],
    ["Continue checkout", "&pending"],
  ] as const) {
    test(`accepts one ${label} activation while the request and Paddle load`, async ({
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

      await browser.evaluate(async () => {
        window.billingConfirmations.releaseStartResponse();
        await window.billingConfirmations.waitForPaddleScript();
        return null;
      });
      await expect(continuation).toBeDisabled();

      // A status refresh can hide and then recreate the button while Paddle
      // is still loading. The new button belongs to the same checkout attempt.
      await browser.evaluate(
        (status) =>
          window.billingConfirmations
            .setSubscription({ status, cancelAtPeriodEnd: false })
            .then(() => null),
        SubscriptionStatus.ACTIVE,
      );
      await expect(continuation).toBeHidden();
      await browser.evaluate(
        (status) =>
          window.billingConfirmations
            .setSubscription({ status, cancelAtPeriodEnd: false })
            .then(() => null),
        SubscriptionStatus.PENDING,
      );
      await expect(continuation).toBeDisabled();
      await browser.evaluate(() => {
        [...document.querySelectorAll("button")]
          .find((button) => button.textContent?.trim() === "Continue checkout")!
          .click();
        return null;
      });
      expect(await startRequests()).toHaveLength(1);
      await app.screenshot(`checkout-paddle-${label}`);

      await browser.evaluate(() =>
        window.billingConfirmations.loadPaddle().then(() => null),
      );
      await expect(continuation).toBeEnabled();
      const readState = () =>
        browser.evaluate(() => window.billingConfirmations.checkoutState());
      expect((await readState()).openedTransactions).toEqual(["txn_checkout1"]);
      await browser.evaluate(() => {
        window.billingConfirmations.closeCheckout();
        return null;
      });
      await continuation.click();
      await expect(continuation).toBeEnabled();
      expect(await startRequests()).toHaveLength(2);
      expect((await readState()).openedTransactions).toEqual([
        "txn_checkout1",
        "txn_checkout1",
      ]);
    });
  }

  test("allows another launch after a request or Paddle load fails", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`${FIXTURE}?checkout=script`);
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

    await start.click();
    await browser.evaluate(() =>
      window.billingConfirmations.failPaddle().then(() => null),
    );
    await expect(
      screen.getByText("Something went wrong. Try again."),
    ).toBeVisible();
    await expect(continuation).toBeEnabled();
    await app.screenshot("checkout-paddle-rejected");

    await continuation.click();
    await browser.evaluate(() =>
      window.billingConfirmations.loadPaddle().then(() => null),
    );
    await expect(continuation).toBeEnabled();
    expect(
      await browser.evaluate(() => window.billingConfirmations.checkoutState()),
    ).toMatchObject({ openedTransactions: ["txn_checkout1"] });
  });

  test("keeps the new billing account guarded when an old request finishes", async ({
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
    await screen.getByRole("link", "Account 0001 Owner").click();
    await start.click();
    await browser.evaluate(() =>
      window.billingConfirmations.waitForPaddleScript().then(() => null),
    );
    await expect(continuation).toBeDisabled();
    const before = await readState();
    await browser.evaluate(() => {
      window.billingConfirmations.releaseStartResponse();
      return null;
    });
    await expect
      .poll(async () => (await readState()).balanceReads)
      .toBeGreaterThan(before.balanceReads);
    await expect(continuation).toBeDisabled();
    expect((await readState()).openedTransactions).toEqual([]);
    await app.screenshot("checkout-account-switched");

    await browser.evaluate(() =>
      window.billingConfirmations.loadPaddle().then(() => null),
    );
    await expect(continuation).toBeEnabled();
    expect((await readState()).openedTransactions).toEqual(["txn_checkout1"]);
  });
});

describe("subscription checkout after a role refresh", () => {
  for (const stage of ["response", "script"] as const) {
    test(`abandons checkout when payment access is revoked during the ${stage} wait`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(`${FIXTURE}?checkout=${stage}`);
      const start = screen.getByRole("button", "Start subscription");
      const continueCheckout = screen.getByRole("button", "Continue checkout");
      const readState = () =>
        browser.evaluate(() => window.billingConfirmations.checkoutState());
      await expect(start).toBeEnabled();
      const initialBalanceReads = (await readState()).balanceReads;
      await start.click();
      await browser.evaluate(async (stage) => {
        if (stage === "response") {
          await window.billingConfirmations.waitForStartResponse();
        } else {
          await window.billingConfirmations.waitForPaddleScript();
        }
        return null;
      }, stage);

      await browser.evaluate(async (roles) => {
        await window.billingConfirmations.setRoles(roles);
        return null;
      }, toViewer);
      await expect(screen.getByText("Your role: Viewer")).toBeVisible();
      await expect(start).toBeHidden();
      await expect(continueCheckout).toBeHidden();
      await browser.evaluate(async (stage) => {
        if (stage === "response") {
          window.billingConfirmations.releaseStartResponse();
        } else {
          await window.billingConfirmations.loadPaddle();
        }
        return null;
      }, stage);

      await expect(
        screen.getByText("Waiting for payment", { exact: true }),
      ).toBeVisible();
      if (stage === "script") {
        // Deliver an event through the real adapter's SDK callback. An
        // abandoned attempt must not have installed a callback to refresh.
        const beforeEvent = await readState();
        await browser.evaluate(() => {
          window.billingConfirmations.completeCheckout();
          return null;
        });
        expect(await readState()).toEqual(beforeEvent);
      }
      expect((await readState()).balanceReads).toBeGreaterThan(
        initialBalanceReads,
      );
      expect((await readState()).openedTransactions).toEqual([]);
      await app.screenshot(`checkout-viewer-${stage}`);

      await browser.evaluate(async (roles) => {
        await window.billingConfirmations.setRoles(roles);
        return null;
      }, toAdmin);
      await expect(continueCheckout).toBeEnabled();
      expect((await readState()).openedTransactions).toEqual([]);
      await continueCheckout.click();
      if (stage === "response") {
        await browser.evaluate(async () => {
          await window.billingConfirmations.loadPaddle();
          return null;
        });
      }
      await expect(continueCheckout).toBeEnabled();
      const openedState = await readState();
      expect(openedState.openedTransactions).toEqual(["txn_checkout1"]);
      await browser.evaluate(() => {
        window.billingConfirmations.completeCheckout();
        return null;
      });
      expect((await readState()).balanceReads).toBeGreaterThan(
        openedState.balanceReads,
      );
      await app.screenshot(`checkout-fresh-attempt-${stage}`);
    });
  }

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
      await window.billingConfirmations.loadPaddle();
      return null;
    });
    await expect(screen.getByRole("button", "Continue checkout")).toBeEnabled();
    expect(
      await browser.evaluate(
        () => window.billingConfirmations.checkoutState().openedTransactions,
      ),
    ).toEqual(["txn_checkout1"]);
    await app.screenshot("checkout-permission-retained");
  });
});
