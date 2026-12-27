// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";
import { waitForDialogExit } from "./dialog-exit.ts";

// Only a real browser reads typed and pasted text into a field, so these cases
// cannot run in the happy-dom component tests.
describe("runner profile duration fields", () => {
  test("keeps the dialog open for text that is no number", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    await dialog.getByRole("combobox", "Workload kind").tap();
    await screen.getByRole("option", "Dev session", { exact: true }).tap();
    await dialog.getByLabel("Name").fill("unbounded-check");
    await dialog.getByLabel("Workspace path").fill("/work");
    const maxTtl = dialog.getByLabel("Maximum TTL (hours)");
    const message = dialog.getByText("Enter a maximum TTL greater than zero.");
    // Start from an empty field, so that the invalid character is the first
    // change after the clear.
    await maxTtl.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    for (const text of ["e", "-"]) {
      await maxTtl.tap();
      await browser.keyboard.press("ControlOrMeta+A");
      await browser.keyboard.type(text);
      await dialog.getByRole("button", "Create profile").tap();
      await expect(message).toBeVisible();
      await expect(maxTtl).toHaveAttribute("aria-invalid", "true");
      await app.screenshot(
        `create-rejects-max-ttl-${text === "e" ? "e" : "minus"}`,
      );
    }

    await maxTtl.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(dialog).toBeHidden();
    await waitForDialogExit(browser);
    const row = screen
      .getByRole("listitem")
      .filter({ hasText: "unbounded-check ·" });
    await expect(row).toContainText("no maximum lifetime");

    await row.getByRole("button", "Edit").tap();
    const edit = screen.getByRole("dialog", "Edit unbounded-check");
    await edit.getByLabel("Name").fill("unbounded-renamed");
    const editedTtl = edit.getByLabel("Maximum TTL (hours)");
    await editedTtl.tap();
    await browser.keyboard.type("-");
    await edit.getByRole("button", "Save changes").tap();
    await expect(
      edit.getByText("Enter a maximum TTL greater than zero."),
    ).toBeVisible();
    await app.screenshot("edit-rejects-max-ttl-minus");

    await editedTtl.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.type("2.5");
    await edit.getByRole("button", "Save changes").tap();
    await expect(edit).toBeHidden();
    await waitForDialogExit(browser);
    const renamed = screen
      .getByRole("listitem")
      .filter({ hasText: "unbounded-renamed ·" });
    await renamed.getByRole("button", "Edit").tap();
    await expect(
      screen
        .getByRole("dialog", "Edit unbounded-renamed")
        .getByLabel("Maximum TTL (hours)"),
    ).toHaveValue("2.5");
  });
});
