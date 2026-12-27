// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

describe("runner profile validation feedback", () => {
  test("drops the lifetime error of the previous workload kind", async ({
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
    const maxTtl = dialog.getByLabel("Maximum TTL (hours)");
    const message = dialog.getByText("Enter a maximum TTL greater than zero.");
    const kind = dialog.getByRole("combobox", "Workload kind");
    await dialog.getByLabel("Name").fill("workload-switch");
    await maxTtl.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await dialog.getByRole("button", "Create profile").tap();
    await expect(message).toBeVisible();

    await kind.tap();
    await screen.getByRole("option", "Dev session", { exact: true }).tap();
    await expect(message).toBeHidden();
    await expect(maxTtl).not.toHaveAttribute("aria-invalid", "true");
    // Focus scrolls the field into view for the screenshot.
    await maxTtl.tap();
    await app.screenshot("dev-session-blank-max-ttl-without-error");

    await kind.tap();
    await screen.getByRole("option", "GitHub job", { exact: true }).tap();
    await expect(message).toBeHidden();
    await maxTtl.tap();
    await app.screenshot("github-job-after-switch-without-error");
  });

  test("reveals the first invalid field after a submit on a short phone", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const nameMessage = dialog.getByText("Use 1 to 40 lowercase letters", {
      exact: false,
    });
    const submit = dialog.getByRole("button", "Create profile");
    // The tap scrolls the dialog to its end, far below the Name field.
    await submit.tap();
    await expect(name).toBeFocused();
    await expect(name).toBeInViewport();
    await expect(nameMessage).toBeInViewport();
    await app.screenshot("phone-failed-submit-shows-name-error");
    await name.fill("phone-profile");
    await expect(nameMessage).toBeHidden();
    await expect(name).not.toHaveAttribute("aria-invalid", "true");
    await app.screenshot("phone-corrected-name-without-error");

    // A field further down that is the only invalid one, submitted with Enter.
    const queueWait = dialog.getByLabel("Maximum queue wait (minutes)");
    await queueWait.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("Backspace");
    await name.tap();
    await browser.keyboard.press("Enter");
    await expect(queueWait).toBeFocused();
    await expect(queueWait).toBeInViewport();
    await expect(
      dialog.getByText("Enter a maximum queue wait greater than zero."),
    ).toBeInViewport();
    await app.screenshot("phone-failed-submit-shows-queue-wait-error");
  });

  test("focuses an invalid picker of a saved profile", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await app.open(`/orgs/${MOCK_IDS.acme}/profiles`);
    await screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" })
      .getByRole("button", "Edit")
      .tap();

    // A saved Windows guest shows no selection and fails the save.
    const dialog = screen.getByRole("dialog", "Edit windows-dev");
    await dialog.getByRole("button", "Save changes").tap();
    const guestOs = dialog.getByRole("combobox", "Guest OS");
    await expect(guestOs).toBeFocused();
    await expect(guestOs).toBeInViewport();
    await app.screenshot("phone-failed-save-shows-guest-os-error");
  });
});
