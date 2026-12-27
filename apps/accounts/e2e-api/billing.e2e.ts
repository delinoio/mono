// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { newUser, signIn } from "../../../scripts/dev/e2e-api/session.ts";

describe("billing accounts", () => {
  test("keeps a new billing account after a reload", async ({
    app,
    browser,
    screen,
  }) => {
    await signIn(browser, await newUser());
    await app.open("/billing");
    await screen.getByRole("button", "Create billing account").first().tap();
    await screen.getByRole("textbox", "Name").fill("Fabrikam");
    await screen.getByRole("button", "Create", { exact: true }).tap();
    await expect(
      screen.getByRole("heading", "Fabrikam", { level: 1 }),
    ).toBeVisible();
    await app.open("/billing");
    await expect(screen.getByRole("link", /Fabrikam/)).toBeVisible();
  });
});
