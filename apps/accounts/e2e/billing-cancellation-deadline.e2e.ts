// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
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
const DAY_MS = 24 * 60 * 60 * 1000;

async function interceptOverview(
  browser: Browser,
  appOrigin: string,
  state: { periodEnd: Date },
) {
  await seedFixtureSession(browser, appOrigin);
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
    const responses = new Map<string, Uint8Array>([
      [
        "GetBillingAccount",
        toBinary(
          GetBillingAccountResponseSchema,
          create(GetBillingAccountResponseSchema, {
            billingAccount: {
              billingAccountId: ACCOUNT_ID,
              name: "Acme Robotics",
              callerRole: BillingAccountRole.OWNER,
            },
          }),
        ),
      ],
      [
        CreditService.method.getBalance.name,
        toBinary(
          GetBalanceResponseSchema,
          create(GetBalanceResponseSchema, { balanceUsdMicros: 0n }),
        ),
      ],
      [
        CreditService.method.getSubscription.name,
        toBinary(
          GetSubscriptionResponseSchema,
          create(GetSubscriptionResponseSchema, {
            subscription: {
              status: SubscriptionStatus.ACTIVE,
              cancelAtPeriodEnd: true,
              currentPeriodEnd: timestampFromDate(state.periodEnd),
            },
          }),
        ),
      ],
      [
        "ListLinkedOrganizations",
        toBinary(
          ListLinkedOrganizationsResponseSchema,
          create(ListLinkedOrganizationsResponseSchema, {}),
        ),
      ],
    ]);
    const body = responses.get(method);
    if (body === undefined) {
      await route.fulfill({ status: 404, headers });
      return;
    }
    await route.fulfill({ contentType: "application/proto", headers, body });
  });
}

describe("billing subscription cancellation deadline", () => {
  for (const width of [1280, 320]) {
    test(`disables resume and new top-ups after a scheduled cancellation ends at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 900 });
      const state = { periodEnd: new Date(Date.now() + DAY_MS) };
      await interceptOverview(browser, app.baseUrl, state);
      await app.open(ACCOUNT_PATH);

      await expect(screen.getByText("Your role: Owner")).toBeVisible();
      const subscriptionCard = screen.getByRole("region", {
        name: "Subscription",
        exact: true,
      });
      await expect(subscriptionCard.getByText("Active")).toBeVisible();
      await expect(
        screen.getByRole("button", { name: "Resume subscription" }),
      ).toBeEnabled();
      await expect(
        screen.getByRole("button", { name: "Top up" }),
      ).toBeEnabled();

      // The stored status stays ACTIVE after a delayed provider event while
      // the recorded cancellation deadline has passed.
      state.periodEnd = new Date(Date.now() - DAY_MS);
      await browser.reload();

      await expect(screen.getByText("Your role: Owner")).toBeVisible();
      const reloadedCard = screen.getByRole("region", {
        name: "Subscription",
        exact: true,
      });
      await expect(reloadedCard.getByText("Active")).toBeVisible();
      await expect(
        screen.getByText(/^The paid period ended on /),
      ).toBeVisible();
      await expect(
        screen.getByRole("button", { name: "Resume subscription" }),
      ).toBeDisabled();
      await expect(
        screen.getByRole("button", { name: "Top up" }),
      ).toBeDisabled();
      await expect(
        screen.getByText("Top-ups need an active subscription."),
      ).toBeVisible();
    });
  }
});
