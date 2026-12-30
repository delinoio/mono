// SPDX-License-Identifier: Apache-2.0
import { test } from "@e2e-dev/web";
import { expect } from "e2e";
import { ACCOUNT_ID, checkoutUrl } from "../src/testing/fake-api.ts";

test("opens the transaction without signing in and returns to the billing account", async ({
  app,
  browser,
  screen,
}) => {
  const page = new URL(checkoutUrl(ACCOUNT_ID));
  await browser.route("https://cdn.paddle.com/paddle/v2/paddle.js", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/javascript",
      body: `
      let environment = "production";
      window.Paddle = {
        Environment: { set(value) { environment = value; } },
        Initialize({ token, checkout, eventCallback }) {
          const button = document.createElement("button");
          button.textContent = [environment, token, checkout.settings.locale].join(" ");
          button.onclick = () => eventCallback({ name: "checkout.completed" });
          document.body.append(button);
          eventCallback({ name: "checkout.loaded" });
        },
      };
    `,
    }),
  );
  await browser.route(`**/billing/${ACCOUNT_ID}`, (route) =>
    route.fulfill({
      status: 200,
      contentType: "text/html",
      body: "<h1>Billing account</h1>",
    }),
  );
  await app.open(`${page.pathname}${page.search}&locale=zh-Hans`);
  await screen.getByRole("button", "sandbox test_fixture zh-Hans").click();
  await expect(screen.getByRole("heading", "Billing account")).toBeVisible();
  expect(await browser.evaluate(() => location.pathname)).toBe(
    `/billing/${ACCOUNT_ID}`,
  );
});
