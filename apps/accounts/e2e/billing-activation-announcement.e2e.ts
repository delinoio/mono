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
import { ListLinkedOrganizationsResponseSchema } from "@delino/accounts-protos/v1/usage_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const ACCOUNT_ID = "0193a1b2-0000-7000-8000-000000000001";
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;
const PENDING_MESSAGE =
  "Waiting for Paddle to confirm the first payment. This page updates when the payment is confirmed. If you closed the checkout before paying, continue the checkout.";

/**
 * Serves an owner account with no linked organizations whose first
 * GetSubscription read is PENDING and whose later reads are ACTIVE. The first
 * two GetBalance reads return zero and the third returns 12,500 credits.
 */
async function interceptActivation(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin);
  let subscriptionReads = 0;
  let balanceReads = 0;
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
    let body: Uint8Array | undefined;
    switch (method) {
      case "GetBillingAccount":
        body = toBinary(
          GetBillingAccountResponseSchema,
          create(GetBillingAccountResponseSchema, {
            billingAccount: {
              billingAccountId: ACCOUNT_ID,
              name: "Acme Robotics",
              callerRole: BillingAccountRole.OWNER,
            },
          }),
        );
        break;
      case CreditService.method.getSubscription.name:
        subscriptionReads += 1;
        body = toBinary(
          GetSubscriptionResponseSchema,
          create(GetSubscriptionResponseSchema, {
            subscription: {
              status:
                subscriptionReads === 1
                  ? SubscriptionStatus.PENDING
                  : SubscriptionStatus.ACTIVE,
            },
          }),
        );
        break;
      case CreditService.method.getBalance.name:
        balanceReads += 1;
        body = toBinary(
          GetBalanceResponseSchema,
          create(GetBalanceResponseSchema, {
            balanceUsdMicros: balanceReads <= 2 ? 0n : 12_500_000n,
          }),
        );
        break;
      case "ListLinkedOrganizations":
        body = toBinary(
          ListLinkedOrganizationsResponseSchema,
          create(ListLinkedOrganizationsResponseSchema, {}),
        );
        break;
      default:
        break;
    }
    if (body === undefined) {
      await route.fulfill({ status: 404, headers });
      return;
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
}

describe("billing Overview activation announcements", () => {
  for (const width of [1280, 320]) {
    test(`announces activation and the late credit at ${width} CSS px without moving focus`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      await interceptActivation(browser, app.baseUrl);
      await app.open(ACCOUNT_PATH);

      const subscription = screen.getByRole("region", {
        name: "Subscription",
        exact: true,
      });
      const balance = screen.getByRole("region", {
        name: "Balance",
        exact: true,
      });
      const liveTexts = () =>
        browser.evaluate(() =>
          Array.from(
            document.querySelectorAll('[role="status"], [role="alert"]'),
          ).map((element) => element.textContent?.trim() ?? ""),
        );
      await expect(
        subscription.getByText(PENDING_MESSAGE, { exact: true }),
      ).toBeVisible();
      await expect(subscription.getByText("Waiting for payment")).toBeVisible();
      await expect(balance).toContainText("0 credits");
      expect(await liveTexts()).toContain(PENDING_MESSAGE);
      await app.screenshot(`activation-pending-${width}`);

      const navigation = screen.getByRole(
        "navigation",
        "Billing account sections",
      );
      await navigation.getByRole("link", "Usage").focus();
      const focused = await browser.evaluate(() => ({
        tag: document.activeElement?.tagName ?? "",
        text: document.activeElement?.textContent?.trim() ?? "",
      }));
      expect(focused).toEqual({ tag: "A", text: "Usage" });

      await expect(
        subscription.getByText("Active", { exact: true }),
      ).toBeVisible({
        timeout: 10_000,
      });
      await expect(balance).toContainText("12,500 credits", {
        timeout: 10_000,
      });
      await expect(
        subscription.getByText(PENDING_MESSAGE, { exact: true }),
      ).toHaveCount(0);
      expect(await liveTexts()).toContain("Subscription activated.");
      expect(await liveTexts()).toContain("Balance updated to 12,500 credits.");
      expect(
        await browser.evaluate(() => ({
          tag: document.activeElement?.tagName ?? "",
          text: document.activeElement?.textContent?.trim() ?? "",
        })),
      ).toEqual(focused);
      expect(
        await browser.evaluate(
          () =>
            document.documentElement.scrollWidth -
            document.documentElement.clientWidth,
        ),
      ).toBe(0);
      await app.screenshot(`activation-complete-${width}`);
    });
  }
});
