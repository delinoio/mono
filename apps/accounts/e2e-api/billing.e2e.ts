// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect, type Screen, type TestFixtures } from "e2e";
import {
  newUser,
  requiredEnv,
  signIn,
} from "../../../scripts/dev/e2e-api/session.ts";

async function createAccount(
  app: TestFixtures["app"],
  screen: Screen,
  name: string,
) {
  await app.open("/billing");
  await screen.getByRole("button", "Create billing account").first().tap();
  await screen.getByRole("textbox", "Name").fill(name);
  await screen.getByRole("button", "Create", { exact: true }).tap();
  await expect(screen.getByRole("heading", name, { level: 1 })).toBeVisible();
}

describe("billing accounts", () => {
  test("keeps a new billing account after a reload", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await createAccount(app, screen, "Fabrikam");
    await app.open("/billing");
    await expect(screen.getByRole("link", /Fabrikam/)).toBeVisible();
  });

  test("persists a trimmed name and deletes only the selected account from an uppercase URL", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await createAccount(app, screen, "Contoso");
    await createAccount(app, screen, "Fabrikam");
    const accountId = await browser.evaluate(
      () => location.pathname.split("/")[2],
    );
    await screen.getByRole("link", "Settings").click();
    await screen
      .getByRole("textbox", "Billing account name")
      .fill("  Northwind  ");
    await screen
      .getByRole("form", "Name", { exact: true })
      .getByRole("button", "Save Name")
      .click();
    await expect(
      screen.getByRole("listitem", "Name saved for Northwind."),
    ).toBeVisible();
    await app.open(`/billing/${accountId.toUpperCase()}`);
    await expect(
      screen.getByRole("heading", "Northwind", { level: 1 }),
    ).toBeVisible();
    await screen.getByRole("link", "Settings").click();
    await screen.getByRole("button", "Delete billing account").click();
    await screen
      .getByRole("alertdialog", "Delete Northwind?")
      .getByRole("button", "Delete billing account")
      .click();
    await expect(browser).toHaveURL("/billing");
    await app.open("/billing");
    const list = screen.getByRole("list", "Billing accounts");
    await expect(list.getByRole("link", /Contoso/)).toBeVisible();
    await expect(list.getByRole("listitem")).toHaveCount(1);
  });

  test("searches the last account across the 200-row page boundary", async ({
    app,
    browser,
    screen,
  }) => {
    const user = await newUser();
    const url = `${requiredEnv("E2E_API_URL")}/delino.accounts.v1.BillingAccountService/CreateBillingAccount`;
    for (let index = 0; index <= 200; index++) {
      const response = await fetch(url, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "Connect-Protocol-Version": "1",
          Authorization: `Bearer ${user.accessToken}`,
        },
        body: JSON.stringify({ name: `Account ${index}` }),
      });
      await response.body?.cancel();
      expect(response.status).toBe(200);
    }
    await signIn(browser, user);
    await app.open("/billing");
    const rows = screen
      .getByRole("list", "Billing accounts")
      .getByRole("listitem");
    await expect(rows).toHaveCount(201);
    await expect(rows.nth(200)).toContainText("Account 200");
    const search = screen.getByLabel("Search billing accounts");
    await search.fill(" ACCOUNT 200 ");
    await expect(rows).toHaveCount(1);
    await rows.getByRole("link", /Account 200/).click();
    await expect(
      screen.getByRole("heading", "Account 200", { level: 1 }),
    ).toBeVisible();
  });
});

describe("billing account deletion requirements", () => {
  test("lists all three conditions before the confirmation opens", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await createAccount(app, screen, "Acme Robotics");
    await screen.getByRole("link", "Settings").click();
    const section = screen.getByRole("region", "Delete billing account");
    await expect(
      section.getByText(
        "You can delete the billing account only when it owes less than 10 credits, no organization is linked, and no top-up payment is awaiting confirmation. Deletion cancels the subscription at once, and the remaining credit is not refunded.",
      ),
    ).toBeVisible();
    await expect(
      screen.getByRole("alertdialog", "Delete Acme Robotics?"),
    ).toBeHidden();
    await browser.evaluate(() => {
      document.querySelector(".danger-zone")!.scrollIntoView({ block: "end" });
      return null;
    });
    await app.screenshot("billing-deletion-requirements");
  });
});

describe("low-balance alerts", () => {
  test("waits for the first submission and saves a corrected threshold", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await createAccount(app, screen, "Acme Robotics");
    await screen.getByRole("link", "Settings").click();
    await screen.getByRole("textbox", "Alert threshold (credits)").fill("-1");
    await screen.getByRole("combobox", "Language").click();
    await screen.getByRole("option", "Español").click();
    const alert = screen.getByRole("form", "Alerta de saldo bajo");
    const threshold = alert.getByRole("textbox", "Umbral de alerta (créditos)");
    const error = alert.getByText(
      "Introduzca un importe en créditos, por ejemplo, 10,000,000.",
    );
    await expect(threshold).toHaveValue("-1");
    await expect(error).toBeHidden();
    await alert.getByRole("button", "Guardar Alerta de saldo bajo").click();
    await expect(error).toBeVisible();

    await threshold.fill("10000");
    await alert.getByRole("button", "Guardar Alerta de saldo bajo").click();
    await expect(error).toBeHidden();
    await expect(
      screen.getByRole("listitem", "Se ha guardado la alerta."),
    ).toBeVisible();
    const settings = new URL(await browser.url());
    await app.open(settings.pathname + settings.search);
    await expect(threshold).toHaveValue("10000");
  });
});
