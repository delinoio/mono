// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  GetBillingAccountResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import {
  GetBalanceResponseSchema,
  GetSubscriptionResponseSchema,
  StartSubscriptionResponseSchema,
  SubscriptionStatus,
} from "@delino/accounts-protos/v1/credit_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const TRANSACTION_ID = "txn_checkout_fixture";

describe("subscription checkout", () => {
  test("opens checkout while balance refreshes and refreshes again on close", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);
    // Load the real checkout adapter with a local stand-in for Paddle.js.
    await browser.route("https://cdn.paddle.com/paddle/v2/paddle.js", (route) =>
      route.fulfill({
        contentType: "text/javascript",
        body: `
          let emit;
          window.PaddleBillingV1 = {
            Environment: { set() {} },
            Initialize({ eventCallback }) { emit = eventCallback; },
            Checkout: {
              open({ transactionId }) {
                const dialog = document.createElement("dialog");
                dialog.setAttribute("aria-label", "Paddle checkout fixture");
                const transaction = document.createElement("p");
                transaction.textContent = transactionId;
                const button = document.createElement("button");
                button.textContent = "Close checkout";
                button.onclick = () => dialog.close();
                dialog.onclose = () => {
                  dialog.remove();
                  emit({ name: "checkout.closed" });
                };
                dialog.append(transaction, button);
                document.body.appendChild(dialog);
                dialog.showModal();
              }
            }
          };
        `,
      }),
    );
    let started = false;
    let balanceReads = 0;
    let releaseBalance!: () => void;
    const heldBalance = new Promise<void>((resolve) => {
      releaseBalance = resolve;
    });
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
      let body: Uint8Array;
      switch (new URL(route.request.url).pathname.split("/").at(-1)) {
        case "GetBillingAccount":
          body = toBinary(
            GetBillingAccountResponseSchema,
            create(GetBillingAccountResponseSchema, {
              billingAccount: {
                billingAccountId: ACCOUNT_ID,
                name: "Fixture account",
                callerRole: BillingAccountRole.OWNER,
              },
            }),
          );
          break;
        case "GetBalance": {
          const read = ++balanceReads;
          if (read === 2) await heldBalance;
          body = toBinary(
            GetBalanceResponseSchema,
            create(GetBalanceResponseSchema, {
              balanceUsdMicros: BigInt(read) * 1_000_000n,
            }),
          );
          break;
        }
        case "GetSubscription":
          body = toBinary(
            GetSubscriptionResponseSchema,
            create(GetSubscriptionResponseSchema, {
              subscription: {
                status: started
                  ? SubscriptionStatus.PENDING
                  : SubscriptionStatus.NONE,
              },
            }),
          );
          break;
        case "StartSubscription":
          started = true;
          body = toBinary(
            StartSubscriptionResponseSchema,
            create(StartSubscriptionResponseSchema, {
              paddleTransactionId: TRANSACTION_ID,
              subscription: { status: SubscriptionStatus.PENDING },
            }),
          );
          break;
        default:
          await route.fulfill({ status: 404, headers });
          return;
      }
      await route.fulfill({ contentType: "application/proto", headers, body });
    });

    await app.open(`/billing/${ACCOUNT_ID}`);
    const balance = browser.locator(
      'section[aria-labelledby="balance-title"] > .balance',
    );
    await expect(balance).toHaveText("$1.00");
    const dialog = screen.getByRole("dialog", "Paddle checkout fixture");
    try {
      await screen.getByRole("button", "Start subscription").click();
      await expect.poll(() => balanceReads).toBe(2);
      await expect(dialog.getByText(TRANSACTION_ID)).toBeVisible();
      await app.screenshot("checkout-during-balance-refresh");
    } finally {
      releaseBalance();
    }

    await expect(balance).toHaveText("$2.00");
    await dialog.getByRole("button", "Close checkout").click();
    await expect(dialog).toHaveCount(0);
    await expect(balance).toHaveText("$3.00");
    await expect(screen.getByText("Waiting for payment")).toBeVisible();
  });
});
