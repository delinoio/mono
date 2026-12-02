// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import {
  BillingAccountRole,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { API_ORIGIN, seedFixtureSession } from "./fixture-session.ts";

/**
 * The create-account dialog names the default monthly subscription price,
 * formatted for the selected language.
 */
const languages = [
  { lang: "en", create: "Create billing account", price: "$10.00" },
  { lang: "fr", create: "Créer un compte de facturation", price: "10,00 $US" },
  { lang: "es", create: "Crear cuenta de facturación", price: "10,00 US$" },
];

describe("billing account creation price", () => {
  for (const { lang, create: createLabel, price } of languages) {
    test(`formats the subscription price for ${lang}`, async ({
      app,
      browser,
      screen,
    }) => {
      await seedFixtureSession(browser, app.baseUrl);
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
        const body = toBinary(
          ListBillingAccountsResponseSchema,
          create(ListBillingAccountsResponseSchema, {
            billingAccounts: [
              {
                billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
                name: "Acme Robotics",
                callerRole: BillingAccountRole.OWNER,
              },
            ],
          }),
        );
        await route.fulfill({
          contentType: "application/proto",
          headers,
          body,
        });
      });
      await app.open("/billing");
      await browser.evaluate(
        (selected) => localStorage.setItem("delino.language", selected),
        lang,
      );
      await browser.reload();
      await screen.getByRole("button", createLabel).click();
      const dialog = screen.getByRole("dialog");
      await expect(dialog).toBeVisible();
      // `Intl` separates the amount and the currency symbol with a no-break
      // space in French and Spanish; compare ignoring that character.
      const text = ((await dialog.textContent()) ?? "").replace(/[  ]/gu, " ");
      expect(text).toContain(price.replace(/[  ]/gu, " "));
      expect(text).not.toContain("{price}");
      await app.screenshot(`create-dialog-${lang}`);
    });
  }
});
