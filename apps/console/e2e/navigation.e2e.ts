// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("Console navigation", () => {
  test("keeps the selected organization across product switches", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/ownsand");
    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
    const documentStart = await browser.evaluate(() => performance.timeOrigin);
    await screen.getByRole("button", "Switch product: OwnSand").tap();
    await screen.getByRole("menuitem", "SandRun", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/orgs/acme/sandrun");
    await screen.getByRole("button", "Switch product: SandRun").tap();
    await screen.getByRole("menuitem", "SandCrew", { exact: true }).tap();
    await expect(screen.getByRole("list", "Sessions")).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/orgs/acme/sandcrew");
    expect(await browser.evaluate(() => performance.timeOrigin)).toBe(
      documentStart,
    );
    await browser.back();
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    await browser.forward();
    await expect(screen.getByRole("list", "Sessions")).toBeVisible();
    await expect(
      screen.getByRole("button", "Organization: Acme Robotics"),
    ).toBeVisible();
  });

  test("navigates through settings and the catalog in one document", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/");
    await expect(
      screen.getByRole("heading", "Acme Robotics", { level: 1 }),
    ).toBeVisible();
    const start = await browser.evaluate(() => performance.timeOrigin);
    for (const page of ["Members", "Permissions", "Billing"]) {
      await screen.getByRole("link", page, { exact: true }).tap();
      await expect(
        screen.getByRole("heading", page, { level: 1 }),
      ).toBeVisible();
    }
    await browser.back();
    await expect(
      screen.getByRole("heading", "Permissions", { level: 1 }),
    ).toBeVisible();
    await screen.getByRole("link", "Overview", { exact: true }).tap();
    await screen.getByRole("link", "Open SandRun", { exact: true }).tap();
    await expect(
      screen.getByRole("button", "Switch product: SandRun"),
    ).toBeVisible();
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    const productGap = () =>
      browser.evaluate(() =>
        getComputedStyle(document.documentElement).getPropertyValue(
          "--app-gap",
        ),
      );
    expect(await productGap()).not.toBe("");
    await screen.getByRole("link", "Delino Console", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Acme Robotics", { level: 1 }),
    ).toBeVisible();
    expect(await productGap()).toBe("");
    expect(await browser.evaluate(() => performance.timeOrigin)).toBe(start);
  });

  test("opens the new organization without carrying over the previous product", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/orgs/acme/ownsand/sandboxes");
    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
    const beforeSwitch = await browser.evaluate(() => performance.timeOrigin);
    await screen.getByRole("button", "Organization: Acme Robotics").tap();
    await screen.getByRole("menuitem", /Northwind Labs/).tap();
    await expect(
      screen.getByRole("heading", "Northwind Labs", { level: 1 }),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/orgs/northwind/");
    expect(await browser.evaluate(() => performance.timeOrigin)).not.toBe(
      beforeSwitch,
    );
    await expect(screen.getByRole("heading", "Sandboxes")).toHaveCount(0);
  });

  test("signs out from a product and signs back in through the shared header", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun");
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    await screen.getByRole("button", "Sign out").tap();
    await expect(
      screen.getByRole("heading", "Sign in to Delino Console"),
    ).toBeVisible();
    await expect(screen.getByRole("heading", "Overview")).toHaveCount(0);
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("button", "Organization: Personal"),
    ).toBeVisible();
    await app.open("/orgs/acme/ownsand/sandboxes");
    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
  });

  test("rechecks a grant on reload before mounting a product", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandcrew/sessions");
    await expect(screen.getByRole("list", "Sessions")).toBeVisible();
    await browser.evaluate(() => {
      sessionStorage.setItem("console.revoked", "1");
      return true;
    });
    await browser.reload();
    await expect(
      screen.getByText("You do not have access to this page."),
    ).toBeVisible();
    await expect(screen.getByRole("list", "Sessions")).toHaveCount(0);
  });

  test("leaves an old slug link on the access-denied page", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/acme/sandrun");
    await expect(
      screen.getByText("You do not have access to this page."),
    ).toBeVisible();
    await expect(browser).toHaveURL("/acme/sandrun");
  });

  test("rejects an unknown organization without opening the personal workspace", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/missing/sandrun");
    await expect(
      screen.getByText("You do not have access to this page."),
    ).toBeVisible();
    await expect(screen.getByRole("heading", "Overview")).toHaveCount(0);
  });
});
