// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

const billingGuidance =
  "Follow the steps in the billing notice or change the filters.";
const creationGuidance = "Create a sandbox, or change the filters.";

describe("sandbox empty-state billing guidance", () => {
  for (const { width, phase } of [
    { width: 390, phase: "blocked" },
    { width: 1280, phase: "blocked" },
    { width: 1280, phase: "suspended" },
  ]) {
    test(`shows billing guidance after reload when ${phase} at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      if (phase === "blocked") {
        await app.open("/");
        await browser.evaluate(() => {
          sessionStorage.setItem(
            "ownsand-e2e-billing-status-seed",
            "northwind-blocked",
          );
          return true;
        });
      }
      await app.open("/orgs/northwind/ownsand/sandboxes");
      await expect(screen.getByText("No sandboxes match")).toBeVisible();
      await browser.reload();

      const banner = screen.getByRole(
        "region",
        `This organization is ${phase}`,
      );
      await expect(banner).toContainText("You cannot create sandboxes");
      await expect(
        banner.getByRole("link", "Manage billing at accounts.delino.io"),
      ).toBeVisible();
      await expect(screen.getByText("No sandboxes match")).toBeVisible();
      await expect(screen.getByText(creationGuidance)).toHaveCount(0);
      await expect(screen.getByText(billingGuidance)).toBeVisible();
    });
  }

  test("offers creation guidance when billing allows creation", async ({
    app,
    screen,
  }) => {
    await app.open("/orgs/acme/ownsand/sandboxes");
    await screen
      .getByRole("searchbox", "Search sandboxes")
      .fill("no-such-sandbox");
    await expect(screen.getByText(creationGuidance)).toBeVisible();
    await expect(screen.getByText(billingGuidance)).toHaveCount(0);
  });
});
