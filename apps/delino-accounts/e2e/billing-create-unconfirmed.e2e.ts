// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  CreateBillingAccountResponseSchema,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

const existingAccount = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Acme Robotics",
  callerRole: BillingAccountRole.OWNER,
};

describe("billing account creation without a usable account ID", () => {
  for (const [label, billingAccount] of [
    ["no account", undefined],
    [
      "an empty account ID",
      { ...existingAccount, billingAccountId: "", name: "Northwind" },
    ],
  ] as const) {
    test(`keeps the dialog and shows a notice for a response with ${label}`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
      let creates = 0;
      let reads = 0;
      await browser.route(API_ORIGIN + "/**", async (route) => {
        const headers = {
          "access-control-allow-origin": "*",
          "access-control-allow-methods": "POST",
          "access-control-allow-headers": "*",
        };
        if (route.request.method === "OPTIONS") {
          await route.fulfill({ status: 204, headers });
          return;
        }
        const method = new URL(route.request.url).pathname.split("/").pop();
        let body: Uint8Array<ArrayBufferLike> = new Uint8Array();
        if (method === "CreateBillingAccount") {
          creates += 1;
          body = toBinary(
            CreateBillingAccountResponseSchema,
            create(CreateBillingAccountResponseSchema, { billingAccount }),
          );
        } else if (method === "ListBillingAccounts") {
          reads += 1;
          body = toBinary(
            ListBillingAccountsResponseSchema,
            create(ListBillingAccountsResponseSchema, {
              billingAccounts: [existingAccount],
            }),
          );
        }
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body,
        });
      });

      await app.open("/billing");
      await expect(screen.getByRole("link", /Acme Robotics/)).toBeVisible();
      await screen.getByRole("button", "Create billing account").click();
      await screen.getByRole("textbox", "Name").fill("Northwind");
      await screen.getByRole("button", "Create", { exact: true }).click();

      await expect(
        screen
          .getByRole("dialog")
          .getByText(/could not confirm that the billing account was created/),
      ).toBeVisible();
      await expect(browser).toHaveURL(app.baseUrl + "/billing");
      await app.screenshot("create-unconfirmed-notice");
      expect(creates).toBe(1);
      expect(reads).toBe(2);
    });
  }
});
