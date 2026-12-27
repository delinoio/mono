// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { newUser, signIn } from "../../../scripts/dev/e2e-api/session.ts";

describe("organizations", () => {
  test("keeps a new organization after a reload", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/");
    await screen.getByRole("button", "Create organization").first().tap();
    const dialog = screen.getByRole("dialog", "Create an organization");
    await dialog.getByLabel("Organization name").fill("Fabrikam");
    await dialog.getByRole("button", "Create").tap();
    await expect(browser).toHaveURL(/\/orgs\/[0-9a-f-]+$/);
    await app.open("/");
    await expect(screen.getByRole("link", "Fabrikam Owner")).toBeVisible();
  });
});
