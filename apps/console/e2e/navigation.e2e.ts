// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("Console navigation", () => {
  test("keeps the selected organization across product switches", async ({
    app,
    screen,
    browser,
  }) => {
    await app.open("/acme/ownsand");
    await expect(
      screen.getByRole("heading", "Sandboxes", { level: 1 }),
    ).toBeVisible();
    await screen.getByRole("button", "Switch product: OwnSand").tap();
    await screen.getByRole("menuitem", "SandRun", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Overview", { level: 1 }),
    ).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/acme/sandrun");
    await screen.getByRole("button", "Switch product: SandRun").tap();
    await screen.getByRole("menuitem", "SandCrew", { exact: true }).tap();
    await expect(screen.getByRole("list", "Sessions")).toBeVisible();
    expect(new URL(await browser.url()).pathname).toBe("/acme/sandcrew");
    await expect(
      screen.getByRole("button", "Organization: Acme Robotics"),
    ).toBeVisible();
  });

  test("rechecks a grant on reload before mounting a product", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/acme/sandcrew/sessions");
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

  test("rejects an unknown organization without opening the personal workspace", async ({
    app,
    screen,
  }) => {
    await app.open("/missing/sandrun");
    await expect(
      screen.getByText("You do not have access to this page."),
    ).toBeVisible();
    await expect(screen.getByRole("heading", "Overview")).toHaveCount(0);
  });
});
