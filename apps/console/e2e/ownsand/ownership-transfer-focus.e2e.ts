// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-ownsand/src/mock/mock-api.ts";

useModuleFixture("ownsand");

describe("ownership transfer focus", () => {
  test("the Settings heading takes the focus after the owner section unmounts", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await app.open(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`);
    const transfer = screen.getByRole("button", "Transfer");
    await screen.getByRole("combobox", "New owner").tap();
    await screen.getByRole("option", "Jun Park").tap();
    await transfer.tap();
    const dialog = screen.getByRole("alertdialog");
    await dialog.getByRole("button", "Transfer ownership").tap();
    await expect(transfer).toBeHidden();
    await expect
      .poll(() =>
        browser.evaluate(
          () => document.activeElement === document.querySelector("main h1"),
        ),
      )
      .toEqual(true);
    await app.screenshot("ownership-transfer-focus-heading");
  });
});
