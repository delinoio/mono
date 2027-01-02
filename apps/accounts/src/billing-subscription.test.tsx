// SPDX-License-Identifier: Apache-2.0
import { describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { SubscriptionStatus } from "@delino/accounts-protos/v1/credit_pb";
import { toast } from "delino-ui/toast";
import {
  ACCOUNT_PATH,
  calls,
  click,
  openTab,
  pageTokens,
  renderAccount,
  setupBillingTest,
  type,
} from "./testing/billing-harness.ts";
import {
  ACCOUNT_ID,
  ADMIN,
  addBillingAccounts,
  checkoutUrl,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { fakeCheckout, renderApp, settle } from "./testing/render.tsx";

const UUID_V7 =
  /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

setupBillingTest();

describe("subscription", () => {
  test.each([
    {
      scenario: "the default active subscription",
      price: "$10.00",
    },
    {
      scenario: "a different API plan price",
      subscriptionResponse: {
        subscription: {
          status: SubscriptionStatus.ACTIVE,
          priceUsdMicros: 12_000_000n,
        },
      },
      price: "$12.00",
    },
    {
      scenario: "no subscription",
      subscriptionResponse: {},
      price: "$10.00",
    },
  ])(
    "explains the credit cap with $scenario",
    async ({ price, subscriptionResponse }) => {
      const api = createFakeApi({ subscriptionResponse });
      await renderAccount(undefined, { api });
      const card = await screen.findByRole("region", { name: "Subscription" });
      expect(
        await within(card).findByText(
          `${price} per month. Each payment adds up to 10,000 credits, based on the amount paid after discounts and before tax. Services need an active subscription.`,
        ),
      ).toBeTruthy();
    },
  );

  test("opens the checkout page from StartSubscription and shows the pending state", async () => {
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.NONE,
      cancelAtPeriodEnd: false,
    };
    const checkout = fakeCheckout();
    await renderAccount(undefined, { api, checkout });
    await click(
      await screen.findByRole("button", { name: "Start subscription" }),
    );
    await settle(60);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Continue checkout" }),
    ).toBeTruthy();
    // Top-ups need an active subscription.
    expect(
      (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  test("cancels at the period end and resumes", async () => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 24, 12) });
    const { api } = await renderAccount(ADMIN);
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
    await click(screen.getByRole("button", { name: "Cancel subscription" }));
    const dialog = await screen.findByRole("alertdialog");
    await click(
      within(dialog).getByRole("button", { name: "Cancel subscription" }),
    );
    await settle(60);
    expect(calls(api, "CancelSubscription")).toHaveLength(1);
    expect(await screen.findByText(/Ends on Dec 1, 2026/)).toBeTruthy();
    await click(screen.getByRole("button", { name: "Resume subscription" }));
    await settle(60);
    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
    expect(await screen.findByText(/Renews on Dec 1, 2026/)).toBeTruthy();
  });

  test.each([
    {
      status: SubscriptionStatus.ACTIVE,
      name: "an active subscription",
      badge: "Active",
    },
    {
      status: SubscriptionStatus.PAST_DUE,
      name: "a past-due subscription",
      badge: "Subscription inactive",
    },
  ] as const)(
    "disables resuming a scheduled cancellation after the paid period ends for $name",
    async ({ status, badge }) => {
      rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 27, 12) });
      const api = createFakeApi();
      api.accounts.get(ACCOUNT_ID)!.subscription = {
        status,
        periodEnd: new Date(2026, 6, 7, 12),
        cancelAtPeriodEnd: true,
      };
      await renderAccount(ADMIN, { api });

      const card = await screen.findByRole("region", { name: "Subscription" });
      expect(within(card).getByText(badge)).toBeTruthy();
      expect(
        within(card).getByText("The paid period ended on Jul 7, 2026."),
      ).toBeTruthy();
      expect(
        within(card).getByText(
          "Linked organizations can no longer use paid features.",
        ),
      ).toBeTruthy();
      expect(within(card).queryByText(/^Ends on /)).toBeNull();
      expect(within(card).queryByText(/^Renews on /)).toBeNull();
      const resumeButton = within(card).getByRole("button", {
        name: "Resume subscription",
      }) as HTMLButtonElement;
      expect(resumeButton.disabled).toBe(true);
      await click(resumeButton);
      expect(calls(api, "ResumeSubscription")).toEqual([]);
    },
  );

  test("disables new top-ups when a scheduled cancellation period has ended", async () => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 27, 12) });
    const api = createFakeApi();
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.balance = 0n;
    account.subscription = {
      status: SubscriptionStatus.ACTIVE,
      periodEnd: new Date(2026, 6, 7, 12),
      cancelAtPeriodEnd: true,
    };
    await renderAccount(OWNER, { api });

    const balanceCard = await screen.findByRole("region", { name: "Balance" });
    const subscriptionCard = screen.getByRole("region", {
      name: "Subscription",
    });
    expect(within(subscriptionCard).getByText("Active")).toBeTruthy();
    expect(
      within(balanceCard).getByText("Top-ups need an active subscription."),
    ).toBeTruthy();
    const topUp = within(balanceCard).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(topUp.disabled).toBe(true);
    await click(topUp);
    expect(calls(api, "CreateTopUp")).toEqual([]);
  });

  test("a resume of a past-due subscription removes its cancellation without announcing an active subscription", async () => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 27, 12) });
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: new Date(2026, 11, 28, 12),
      cancelAtPeriodEnd: true,
    };
    await renderAccount(OWNER, { api });

    const card = await screen.findByRole("region", { name: "Subscription" });
    expect(within(card).getByText("Subscription inactive")).toBeTruthy();
    expect(await within(card).findByText(/Ends on Dec 28, 2026/)).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);

    toast.dismiss();
    await click(screen.getByRole("button", { name: "Resume subscription" }));
    await settle(60);

    expect(calls(api, "ResumeSubscription")).toHaveLength(1);
    expect(calls(api, "GetSubscription")).toHaveLength(2);
    const toastTitle = await screen.findByText(
      "Scheduled cancellation removed. The subscription is still inactive while a renewal payment is overdue.",
    );
    expect(toastTitle.getAttribute("data-slot")).toBe("toast-title");
    expect(
      screen
        .queryAllByText("Subscription resumed.")
        .some((el) => el.getAttribute("data-slot") === "toast-title"),
    ).toBe(false);

    // The refreshed card agrees with the toast: the cancellation is gone, but
    // the past-due subscription is still inactive for billing.
    expect(within(card).getByText("Subscription inactive")).toBeTruthy();
    expect(
      within(card).getByText(
        "Your subscription is paused or a renewal payment is overdue.",
      ),
    ).toBeTruthy();
    expect(within(card).queryByText(/^Ends on /)).toBeNull();
    expect(within(card).getByText(/Renews on Dec 28, 2026/)).toBeTruthy();
    expect(
      within(card).queryByRole("button", { name: "Resume subscription" }),
    ).toBeNull();
    expect(
      (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  test.each([
    {
      scenario: "reports when the paid period ended",
      periodEnd: new Date(2026, 6, 7, 12),
      cancelAtPeriodEnd: false,
      message: "The paid period ended on Jul 7, 2026.",
    },
    {
      scenario: "reports the completed period with cancellation scheduled",
      periodEnd: new Date(2026, 11, 27, 12),
      cancelAtPeriodEnd: true,
      message: "The paid period ended on Dec 27, 2026.",
    },
    {
      scenario: "shows the scheduled end of a period still in progress",
      periodEnd: new Date(2026, 11, 28, 12),
      cancelAtPeriodEnd: true,
      message: "Ends on Dec 28, 2026.",
    },
  ])("$scenario for a past-due subscription", async (scenario) => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 27, 12) });
    const api = createFakeApi();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: scenario.periodEnd,
      cancelAtPeriodEnd: scenario.cancelAtPeriodEnd,
    };

    await renderAccount(ADMIN, { api });

    const card = await screen.findByRole("region", { name: "Subscription" });
    await within(card).findByText(
      "Your subscription is paused or a renewal payment is overdue.",
    );
    expect(within(card).getByText(scenario.message)).toBeTruthy();
    expect(within(card).queryByText(/^Renews on /)).toBeNull();
  });

  test.each([
    {
      scenario: "an active subscription",
      status: SubscriptionStatus.ACTIVE,
      badge: "Active",
      overdue: false,
      paidFeaturesEnded: false,
    },
    {
      scenario: "a past-due subscription",
      status: SubscriptionStatus.PAST_DUE,
      badge: "Subscription inactive",
      overdue: true,
      paidFeaturesEnded: true,
    },
  ] as const)(
    "identifies an elapsed paid period as historical for $scenario",
    async ({ status, badge, overdue, paidFeaturesEnded }) => {
      rs.useFakeTimers({
        toFake: ["Date"],
        now: new Date("2026-12-16T12:00:00Z"),
      });
      const api = createFakeApi();
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.linked = [];
      account.subscription = {
        status,
        periodEnd: new Date("2026-12-01T00:00:00Z"),
        cancelAtPeriodEnd: false,
      };
      await renderAccount(OWNER, { api });

      const card = await screen.findByRole("region", { name: "Subscription" });
      expect(within(card).getByText(badge)).toBeTruthy();
      expect(
        within(card).getByText("The paid period ended on Dec 1, 2026."),
      ).toBeTruthy();
      expect(within(card).queryByText(/^Renews on /)).toBeNull();
      expect(
        within(card).queryByText(
          "Your subscription is paused or a renewal payment is overdue.",
        ) !== null,
      ).toBe(overdue);
      expect(
        within(card).queryByText(
          "Linked organizations can no longer use paid features.",
        ) !== null,
      ).toBe(paidFeaturesEnded);
    },
  );

  test.each([
    {
      scenario: "an active subscription with a period end",
      status: SubscriptionStatus.ACTIVE,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
      description:
        "It stays active until Dec 1, 2026. After that, linked organizations cannot use paid features. You can resume it before then.",
    },
    {
      scenario: "an active subscription without a period end",
      status: SubscriptionStatus.ACTIVE,
      periodEnd: undefined,
      description:
        "It stays active until the end of the paid period. After that, linked organizations cannot use paid features.",
    },
    {
      scenario: "a past-due subscription with a period end",
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
      description:
        "This sends a request to cancel the subscription at the end of the paid period. After that, linked organizations cannot use paid features.",
    },
    {
      scenario: "a past-due subscription without a period end",
      status: SubscriptionStatus.PAST_DUE,
      periodEnd: undefined,
      description:
        "This sends a request to cancel the subscription at the end of the paid period. After that, linked organizations cannot use paid features.",
    },
  ])(
    "describes the cancellation of $scenario",
    async ({ status, periodEnd, description }) => {
      const api = createFakeApi();
      api.accounts.get(ACCOUNT_ID)!.subscription = {
        status,
        cancelAtPeriodEnd: false,
        periodEnd,
      };
      await renderAccount(ADMIN, { api });
      await click(
        await screen.findByRole("button", { name: "Cancel subscription" }),
      );
      const dialog = await screen.findByRole("alertdialog");
      expect(dialog.textContent).toContain(description);
      // A past-due subscription lacks active standing, so only an active
      // subscription may promise that it stays active.
      expect(dialog.textContent?.includes("stays active")).toBe(
        status === SubscriptionStatus.ACTIVE,
      );
    },
  );

  test("a viewer sees the subscription without actions", async () => {
    rs.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 24, 12) });
    await renderAccount(VIEWER);
    expect(await screen.findByText(/Renews on/)).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Cancel subscription" }),
    ).toBeNull();
    expect(screen.queryByRole("button", { name: "Top up" })).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Start subscription" }),
    ).toBeNull();
  });
});

describe("paid period boundary", () => {
  const PERIOD_END = new Date(2026, 11, 27, 12);
  const NOW = new Date(PERIOD_END.getTime() - 10_000);
  const SETTLE_MS = 100;

  async function advance(ms: number) {
    await act(async () => {
      await rs.advanceTimersByTimeAsync(ms);
      await new Promise((resolve) =>
        rs.getRealTimers().setTimeout(resolve, 20),
      );
    });
  }

  async function renderBeforePeriodEnd() {
    rs.useFakeTimers({
      now: NOW,
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    const api = createFakeApi();
    api.now = () => Date.now();
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.ACTIVE,
      periodEnd: PERIOD_END,
      cancelAtPeriodEnd: true,
    };
    renderApp(ACCOUNT_PATH, { api });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    return api;
  }

  test("updates the subscription when the paid period ends while mounted", async () => {
    const api = await renderBeforePeriodEnd();
    const card = screen.getByRole("region", { name: "Subscription" });
    expect(within(card).getByText("Ends on Dec 27, 2026.")).toBeTruthy();
    expect(within(card).queryByText(/^The paid period ended on /)).toBeNull();
    const resume = within(card).getByRole("button", {
      name: "Resume subscription",
    }) as HTMLButtonElement;
    expect(resume.disabled).toBe(false);
    const balanceCard = screen.getByRole("region", { name: "Balance" });
    const topUp = within(balanceCard).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(topUp.disabled).toBe(false);
    expect(
      within(balanceCard).queryByText("Top-ups need an active subscription."),
    ).toBeNull();

    const remaining = PERIOD_END.getTime() - Date.now();
    expect(remaining).toBeGreaterThan(0);
    await advance(remaining - 1);
    expect(within(card).getByText("Ends on Dec 27, 2026.")).toBeTruthy();
    expect(resume.disabled).toBe(false);

    await advance(1);
    expect(
      within(card).getByText("The paid period ended on Dec 27, 2026."),
    ).toBeTruthy();
    expect(
      within(card).getByText(
        "Linked organizations can no longer use paid features.",
      ),
    ).toBeTruthy();
    expect(within(card).queryByText("Ends on Dec 27, 2026.")).toBeNull();
    expect(resume.disabled).toBe(true);
    expect(topUp.disabled).toBe(true);
    expect(
      within(balanceCard).getByText("Top-ups need an active subscription."),
    ).toBeTruthy();
    expect(calls(api, "ResumeSubscription")).toEqual([]);
  });

  test("rechecks the paid period deadline before opening a new top-up", async () => {
    const api = await renderBeforePeriodEnd();
    const balanceCard = screen.getByRole("region", { name: "Balance" });
    const topUp = within(balanceCard).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(topUp.disabled).toBe(false);

    // The browser clock passes the deadline before the boundary timer runs.
    rs.setSystemTime(PERIOD_END.getTime() + 1_000);
    await act(async () => {
      fireEvent.click(topUp);
    });

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(calls(api, "CreateTopUp")).toEqual([]);
    expect(topUp.disabled).toBe(true);
    expect(
      within(balanceCard).getByText("Top-ups need an active subscription."),
    ).toBeTruthy();
  });

  test("rechecks the paid period deadline before sending a new top-up", async () => {
    const api = await renderBeforePeriodEnd();
    const balanceCard = screen.getByRole("region", { name: "Balance" });
    const topUp = within(balanceCard).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(topUp.disabled).toBe(false);

    await act(async () => {
      fireEvent.click(topUp);
    });
    await advance(SETTLE_MS);
    const dialog = screen.getByRole("dialog");
    const submit = within(dialog).getByRole("button", {
      name: "Top up",
    }) as HTMLButtonElement;
    expect(submit.disabled).toBe(false);

    // The browser clock passes the deadline before the boundary timer runs.
    rs.setSystemTime(PERIOD_END.getTime() + 1_000);
    await act(async () => {
      fireEvent.click(submit);
    });

    expect(calls(api, "CreateTopUp")).toEqual([]);
    expect(
      (
        within(dialog).getByRole("button", {
          name: "Top up",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    expect(within(dialog).getByRole("status").textContent).toBe(
      "Top-ups need an active subscription.",
    );
  });

  test("rechecks the paid period deadline before sending ResumeSubscription", async () => {
    const api = await renderBeforePeriodEnd();
    const card = screen.getByRole("region", { name: "Subscription" });
    const resume = within(card).getByRole("button", {
      name: "Resume subscription",
    }) as HTMLButtonElement;
    expect(resume.disabled).toBe(false);

    // The browser clock passes the deadline before the boundary timer runs.
    rs.setSystemTime(PERIOD_END.getTime() + 1_000);
    await act(async () => {
      fireEvent.click(resume);
    });

    expect(calls(api, "ResumeSubscription")).toEqual([]);
    expect(
      within(card).getByText("The paid period ended on Dec 27, 2026."),
    ).toBeTruthy();
    expect(
      within(card).getByText(
        "Linked organizations can no longer use paid features.",
      ),
    ).toBeTruthy();
    expect(resume.disabled).toBe(true);
  });
});

describe("pending subscription polling", () => {
  /** The subscription poll interval of the overview. */
  const POLL_MS = 2000;
  /** How long the overview reads the balance after an activation. */
  const CREDIT_WAIT_MS = 2 * 60 * 1000;
  /** Enough fake time for the loading skeleton delay and the first reads. */
  const SETTLE_MS = 100;

  /** Runs the fake clock forward inside `act`, flushing pending requests. */
  async function advance(ms: number) {
    await act(async () => {
      await rs.advanceTimersByTimeAsync(ms);
      await new Promise((resolve) =>
        rs.getRealTimers().setTimeout(resolve, 20),
      );
    });
  }

  /** Renders the overview under fake timers and lets the first reads finish. */
  async function renderPending(
    status: SubscriptionStatus,
    options: {
      userId?: string;
      checkout?: ReturnType<typeof fakeCheckout>;
    } = {},
  ) {
    const api = createFakeApi();
    api.userId = options.userId ?? OWNER;
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status,
      cancelAtPeriodEnd: false,
    };
    rs.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    renderApp(ACCOUNT_PATH, { api, checkout: options.checkout });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    return api;
  }

  /** Activates the subscription like `subscription.created` does. */
  function activate(api: ReturnType<typeof createFakeApi>) {
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.ACTIVE,
      cancelAtPeriodEnd: false,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
    };
  }

  /** Posts the payment credit like `transaction.completed` does. */
  function postCredit(api: ReturnType<typeof createFakeApi>) {
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.balance += 10_000_000n;
    account.grants = [
      ...account.grants,
      {
        ...account.grants[0]!,
        creditGrantId: "0193a1b2-0000-7000-8000-0000000000g3",
        originalUsdMicros: 10_000_000n,
        remainingUsdMicros: 10_000_000n,
        paddleTransactionId: "txn_sub2",
      },
    ];
  }

  /** Confirms the payment on the server like the verified webhooks do. */
  function confirm(api: ReturnType<typeof createFakeApi>) {
    activate(api);
    postCredit(api);
  }

  const grantCount = () =>
    screen.getByRole("list", { name: "Credit grants" }).children.length;

  /** The balance text without `waitFor`, which cannot run on fake timers. */
  const balanceNow = () =>
    screen.getByRole("region", { name: "Balance" }).querySelector(".balance")
      ?.textContent;

  const topUpDisabled = () =>
    (screen.getByRole("button", { name: "Top up" }) as HTMLButtonElement)
      .disabled;

  test("a delayed confirmation updates the page without a reload and then stops polling", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(topUpDisabled()).toBe(true);
    expect(balanceNow()).toBe("12,345.678 credits");

    // Still PENDING: the page reads the subscription every 2 s and nothing else.
    api.calls.length = 0;
    await advance(POLL_MS);
    await advance(POLL_MS);
    expect(calls(api, "GetSubscription")).toHaveLength(2);
    // Every read stays on the account of the page.
    expect(
      calls(api, "GetSubscription").map((r) => r.billingAccountId),
    ).toEqual([ACCOUNT_ID, ACCOUNT_ID]);
    expect(calls(api, "GetBalance")).toHaveLength(0);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();

    // The webhook confirms the payment between two polls.
    confirm(api);
    api.calls.length = 0;
    await advance(POLL_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(calls(api, "GetBalance").length).toBeGreaterThan(0);

    // The wait for late credit ends, and no timer remains.
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("credit posted after the activation appears without a reload", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(balanceNow()).toBe("12,345.678 credits");
    expect(grantCount()).toBe(2);

    // The page keeps reading the balance of this account only.
    api.calls.length = 0;
    await advance(POLL_MS * 3);
    expect(api.calls.map((call) => call.method)).toContain("GetBalance");
    for (const call of api.calls) {
      expect(call.method).toBe("GetBalance");
      expect(call.request.billingAccountId).toBe(ACCOUNT_ID);
    }
    expect(balanceNow()).toBe("12,345.678 credits");

    postCredit(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(grantCount()).toBe(3);
  });

  test("announces activation and the late credit without moving focus", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    const account = api.accounts.get(ACCOUNT_ID)!;
    account.balance = 0n;
    account.linked = [];
    account.subscription = {
      status: SubscriptionStatus.PENDING,
      cancelAtPeriodEnd: false,
    };
    rs.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    renderApp(ACCOUNT_PATH, { api });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);

    const card = screen.getByRole("region", { name: "Subscription" });
    const statusTexts = () =>
      within(card)
        .getAllByRole("status")
        .map((element) => element.textContent ?? "");
    const pending =
      "Waiting for Paddle to confirm the first payment. This page updates when the payment is confirmed. If you closed the checkout before paying, continue the checkout.";
    expect(statusTexts()).toContain(pending);
    expect(balanceNow()).toBe("0 credits");
    expect(calls(api, "GetSubscription")).toHaveLength(1);
    expect(calls(api, "GetBalance")).toHaveLength(1);

    const navigation = screen.getByRole("navigation", {
      name: "Accounts navigation",
    });
    const focusTarget = within(navigation).getByRole("link", {
      name: "Usage",
    });
    focusTarget.focus();
    expect(document.activeElement).toBe(focusTarget);

    // The second subscription read reports ACTIVE, and the refreshed balance
    // still has no credit.
    account.subscription = {
      status: SubscriptionStatus.ACTIVE,
      cancelAtPeriodEnd: false,
      periodEnd: new Date("2026-12-01T00:00:00Z"),
    };
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "GetSubscription").length).toBeGreaterThan(1);
    expect(calls(api, "GetBalance")).toHaveLength(2);
    expect(balanceNow()).toBe("0 credits");
    expect(statusTexts()).toContain("Subscription activated.");
    expect(statusTexts().some((text) => text.includes("Balance updated"))).toBe(
      false,
    );
    expect(document.activeElement).toBe(focusTarget);

    // The third balance read returns the payment credit.
    account.balance = 12_500_000n;
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "GetBalance")).toHaveLength(3);
    expect(balanceNow()).toBe("12,500 credits");
    expect(statusTexts()).toContain("Subscription activated.");
    expect(statusTexts()).toContain("Balance updated to 12,500 credits.");
    expect(document.activeElement).toBe(focusTarget);
  });

  test("the wait for credit ends when a payment adds none", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
    expect(balanceNow()).toBe("12,345.678 credits");
  });

  test("the wait for credit does not follow the user to another account", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    addBillingAccounts(api, 1);
    const secondId = [...api.accounts.keys()].find((id) => id !== ACCOUNT_ID)!;
    activate(api);
    await advance(POLL_MS);
    await act(async () => {
      window.history.pushState(null, "", `/billing/${secondId}`);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("unmounting stops the wait for credit", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    activate(api);
    await advance(POLL_MS);
    cleanup();
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("a first balance read from before the confirmation cannot satisfy the refresh", async () => {
    const api = createFakeApi();
    api.userId = OWNER;
    api.accounts.get(ACCOUNT_ID)!.subscription = {
      status: SubscriptionStatus.PENDING,
      cancelAtPeriodEnd: false,
    };
    // Hold the first GetBalance of the page: its response is computed before
    // the payment, and no balance is cached while it is held.
    const unary = api.transport.unary.bind(api.transport);
    let releaseFirst!: () => void;
    const gate = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    let held = false;
    api.transport.unary = async (method, ...args) => {
      const response = await unary(method, ...args);
      if (method.name === "GetBalance" && !held) {
        held = true;
        await gate;
      }
      return response;
    };
    rs.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
      ],
    });
    renderApp(ACCOUNT_PATH, { api });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "GetBalance")).toHaveLength(1);
    expect(balanceNow()).toBeUndefined();

    confirm(api);
    api.calls.length = 0;
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    // The transition started a new read instead of reusing the held one.
    expect(calls(api, "GetBalance").length).toBeGreaterThan(0);
    expect(balanceNow()).toBe("22,345.678 credits");

    // The old response arrives late and does not replace the fresh balance.
    releaseFirst();
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
  });

  test("an admin can top up after the confirmation", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING, {
      userId: ADMIN,
    });
    expect(topUpDisabled()).toBe(true);
    confirm(api);
    await advance(POLL_MS);
    expect(topUpDisabled()).toBe(false);
  });

  test("a reload while PENDING polls from the initial load", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    expect(calls(api, "GetSubscription")).toHaveLength(1);
    await advance(POLL_MS);
    expect(calls(api, "GetSubscription")).toHaveLength(2);
    confirm(api);
    await advance(POLL_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
  });

  test("a pending checkout tells a viewer to ask an owner or admin who can continue it", async () => {
    for (const [userId, message, hasAction] of [
      [
        OWNER,
        "Waiting for Paddle to confirm the first payment. This page updates when the payment is confirmed. If you closed the checkout before paying, continue the checkout.",
        true,
      ],
      [
        VIEWER,
        "Waiting for Paddle to confirm the first payment. This page updates when the payment is confirmed. If you closed the checkout before paying, ask an owner or admin of the billing account to continue the checkout.",
        false,
      ],
    ] as const) {
      const api = await renderPending(SubscriptionStatus.PENDING, { userId });
      const card = screen.getByRole("region", { name: "Subscription" });
      expect(
        within(card).getByText(
          "$10.00 per month. Each payment adds up to 10,000 credits, based on the amount paid after discounts and before tax. Services need an active subscription.",
        ),
      ).toBeTruthy();
      expect(within(card).getByText("Waiting for payment")).toBeTruthy();
      expect(
        within(card)
          .getAllByRole("status")
          .map((element) => element.textContent),
      ).toContain(message);
      expect(
        within(card).queryByRole("button", { name: "Continue checkout" }) !==
          null,
      ).toBe(hasAction);

      api.calls.length = 0;
      await advance(POLL_MS);
      expect(calls(api, "GetSubscription")).toHaveLength(1);
      expect(
        within(card)
          .getAllByRole("status")
          .map((element) => element.textContent),
      ).toContain(message);
      expect(calls(api, "StartSubscription")).toEqual([]);
      cleanup();
      rs.useRealTimers();
    }
  });

  test("no timer is scheduled for a subscription that is not PENDING", async () => {
    for (const status of [
      SubscriptionStatus.ACTIVE,
      SubscriptionStatus.NONE,
      SubscriptionStatus.CANCELED,
    ]) {
      const api = await renderPending(status);
      api.calls.length = 0;
      await advance(POLL_MS * 5);
      expect(api.calls).toEqual([]);
      cleanup();
      rs.useRealTimers();
    }
  });

  test("a return from the hosted checkout to an ACTIVE subscription waits for late credit once", async () => {
    // The checkout leaves the app, so the return is a new first load.
    const checkout = fakeCheckout();
    await renderPending(SubscriptionStatus.NONE, { checkout });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    cleanup();
    rs.useRealTimers();

    const api = await renderPending(SubscriptionStatus.ACTIVE);
    expect(balanceNow()).toBe("12,345.678 credits");
    postCredit(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(balanceNow()).toBe("22,345.678 credits");
    expect(grantCount()).toBe(3);
    await advance(CREDIT_WAIT_MS);
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
    cleanup();
    rs.useRealTimers();

    // The return is settled: another load of the page starts no wait.
    const later = await renderPending(SubscriptionStatus.ACTIVE);
    later.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(later.calls).toEqual([]);
  });

  test("a payment in the open checkout updates the page that started it", async () => {
    const checkout = fakeCheckout();
    const api = await renderPending(SubscriptionStatus.NONE, { checkout });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    confirm(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
    await advance(CREDIT_WAIT_MS);
    const settledOffset = api.calls.length;
    await advance(POLL_MS * 5);
    expect(api.calls.slice(settledOffset)).toEqual([]);
  });

  test("an unpaid checkout stays pending with reads only", async () => {
    const checkout = fakeCheckout();
    const api = await renderPending(SubscriptionStatus.NONE, { checkout });
    const startingBalance = balanceNow();
    expect(startingBalance).toBe("12,345.678 credits");

    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Start subscription" }),
      );
    });
    await advance(SETTLE_MS);
    await advance(SETTLE_MS);
    expect(calls(api, "StartSubscription")).toEqual([
      expect.objectContaining({ billingAccountId: ACCOUNT_ID }),
    ]);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);

    api.calls.length = 0;
    for (let interval = 0; interval < 5; interval++) {
      await advance(POLL_MS);
      expect(api.calls).toHaveLength(interval + 1);
      expect(api.calls[interval]).toEqual({
        method: "GetSubscription",
        request: expect.objectContaining({ billingAccountId: ACCOUNT_ID }),
      });
    }
    expect(screen.getByText("Waiting for payment")).toBeTruthy();
    expect(topUpDisabled()).toBe(true);
    expect(balanceNow()).toBe(startingBalance);
    expect(checkout.opened).toEqual([checkoutUrl(ACCOUNT_ID)]);
  });

  test("a failed continue checkout retires when polling confirms activation", async () => {
    const checkout = fakeCheckout();
    const api = await renderPending(SubscriptionStatus.PENDING, { checkout });
    const card = screen.getByRole("region", { name: "Subscription" });
    api.failNext.set(
      "StartSubscription",
      new ConnectError("try again", Code.Unavailable),
    );
    await act(async () => {
      fireEvent.click(
        within(card).getByRole("button", { name: "Continue checkout" }),
      );
    });
    await advance(SETTLE_MS);
    expect(within(card).getByRole("alert").textContent).toContain(
      "Delino Accounts is not available right now. Try again in a moment.",
    );
    expect(
      within(card).getByRole("button", { name: "Continue checkout" }),
    ).toBeTruthy();
    expect(checkout.opened).toEqual([]);

    confirm(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(within(card).getByText("Active")).toBeTruthy();
    expect(
      within(card).queryByRole("button", { name: "Continue checkout" }),
    ).toBeNull();
    expect(within(card).queryByRole("alert")).toBeNull();

    // A later settled poll does not bring the failure back.
    await advance(POLL_MS + 200);
    expect(within(card).queryByRole("alert")).toBeNull();
  });

  test("unmounting stops the polling", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    await advance(POLL_MS);
    cleanup();
    api.calls.length = 0;
    await advance(POLL_MS * 5);
    expect(api.calls).toEqual([]);
  });

  test("a transient Unavailable during polling does not stop it", async () => {
    const api = await renderPending(SubscriptionStatus.PENDING);
    api.failNext.set(
      "GetSubscription",
      new ConnectError("try again", Code.Unavailable),
    );
    await advance(POLL_MS);
    // The next poll succeeds and sees the confirmation.
    confirm(api);
    await advance(POLL_MS);
    await advance(SETTLE_MS);
    expect(screen.queryByText("Waiting for payment")).toBeNull();
    expect(topUpDisabled()).toBe(false);
    expect(balanceNow()).toBe("22,345.678 credits");
  });
});

describe("top-up", () => {
  async function openTopUp() {
    await click(await screen.findByRole("button", { name: "Top up" }));
    await settle(60);
    return screen.getByRole("textbox", { name: "Amount (credits)" });
  }

  test("tells the accepted amount syntax with an example the field accepts", async () => {
    await renderAccount();
    const input = await openTopUp();
    const dialog = screen.getByRole("dialog");
    const guidance = /Enter credits in multiples of 10, for example 25,000\./;
    expect(within(dialog).getByText(guidance)).toBeTruthy();
    await type(input, "25,000");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(screen.queryByText(/Enter at (least|most)/)).toBeNull();
  });

  test("focuses the amount and checks the minimum, maximum and whole cents before sending", async () => {
    const { api } = await renderAccount();
    const input = await openTopUp();
    expect(document.activeElement).toBe(input);
    for (const [value, message] of [
      ["24990", "Enter at least 25,000."],
      ["10000010", "Enter at most 10,000,000."],
      ["25001", "Enter a multiple of 10 credits."],
      ["abc", "Enter a credit amount, for example 10,000,000."],
    ] as const) {
      await type(input, value);
      await click(
        within(screen.getByRole("dialog")).getByRole("button", {
          name: "Top up",
        }),
      );
      expect(screen.getByText(message)).toBeTruthy();
    }
    expect(calls(api, "CreateTopUp")).toHaveLength(0);
  });

  test("sends bigint micro-USD and reuses the idempotency key for retries of one top-up", async () => {
    const { api } = await renderAccount();
    const input = await openTopUp();
    await type(input, "25500");
    api.failNext.set(
      "CreateTopUp",
      new ConnectError("Paddle is unavailable", Code.Unavailable),
    );
    const dialog = screen.getByRole("dialog");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(within(dialog).getByRole("alert")).toBeTruthy();
    await click(within(dialog).getByRole("button", { name: "Retry top-up" }));
    await settle(60);
    const requests = calls(api, "CreateTopUp");
    expect(requests).toHaveLength(2);
    expect(requests[0]).toEqual(
      expect.objectContaining({
        billingAccountId: ACCOUNT_ID,
        amountUsdMicros: 25_500_000n,
        idempotencyKey: expect.stringMatching(UUID_V7),
      }),
    );
    // The API rejects a reused key with another payload, so a retry must send
    // the same account, amount and key.
    expect({
      billingAccountId: requests[1]!.billingAccountId,
      amountUsdMicros: requests[1]!.amountUsdMicros,
      idempotencyKey: requests[1]!.idempotencyKey,
    }).toEqual({
      billingAccountId: requests[0]!.billingAccountId,
      amountUsdMicros: requests[0]!.amountUsdMicros,
      idempotencyKey: requests[0]!.idempotencyKey,
    });
    expect(screen.queryByRole("dialog")).toBeNull();
    // A new top-up of the same amount gets a new key.
    await type(await openTopUp(), "25500");
    await click(
      within(screen.getByRole("dialog")).getByRole("button", {
        name: "Top up",
      }),
    );
    await settle(60);
    const third = calls(api, "CreateTopUp")[2]!;
    expect(third.amountUsdMicros).toBe(25_500_000n);
    expect(third.idempotencyKey).toMatch(UUID_V7);
    expect(third.idempotencyKey).not.toBe(requests[0]!.idempotencyKey);
  });

  test("an empty top-up response confirms acceptance without another request", async () => {
    const { api } = await renderAccount();
    await type(await openTopUp(), "26750");
    const dialog = screen.getByRole("dialog");
    await click(within(dialog).getByRole("button", { name: "Top up" }));
    await settle(60);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      screen.getByText(/Paddle accepted the 26,750 credits top-up/),
    ).toBeTruthy();
    expect(calls(api, "CreateTopUp")).toHaveLength(1);
  });
});

describe("usage", () => {
  test("shows the monthly summary with sub-cent costs and the ledger", async () => {
    // Pin only the clock, at the first day of a UTC month that follows a
    // different year, so the component, the fake API and the assertions agree
    // on the month. Timers stay real so requests and effects settle normally;
    // the file-level afterEach restores the real clock, also on a failure.
    rs.useFakeTimers({
      now: new Date("2027-01-01T12:00:00Z"),
      toFake: ["Date"],
    });
    const { api } = await renderAccount(VIEWER);
    await openTab("Usage");
    expect((await screen.findByLabelText("Usage total")).textContent).toBe(
      "1,254.567 credits",
    );
    const table = screen.getByRole("table");
    expect(table.textContent).toContain("Relay egress");
    expect(table.textContent).toContain("1,048,576 bytes");
    expect(table.textContent).toContain("4.567 credits");
    expect(table.textContent).toContain("12,000 calls");
    const ledger = screen.getByRole("list", { name: "Ledger entries" });
    expect(ledger.textContent).toContain("-0.123 credits");
    expect(ledger.textContent).toContain("OwnSand · org-1 · Relay egress");
    expect(ledger.textContent).toContain("+10,000 credits");
    // An earlier month.
    expect(
      (screen.getByRole("button", { name: "Next month" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    await click(screen.getByRole("button", { name: "Previous month" }));
    await settle(60);
    expect(await screen.findByText("No usage in this month")).toBeTruthy();
    expect(screen.getByLabelText("Usage total").textContent).toBe("0 credits");
    expect(pageTokens(api, "ListUsageSummary")).toEqual(["", ""]);
    const months = calls(api, "ListUsageSummary");
    expect(months[0]).toEqual(
      expect.objectContaining({ year: 2027, month: 1 }),
    );
    expect(months.at(-1)).toEqual(
      expect.objectContaining({ year: 2026, month: 12 }),
    );
  });
});
