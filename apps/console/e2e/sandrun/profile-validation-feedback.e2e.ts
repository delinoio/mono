// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("runner profile validation feedback", () => {
  test("drops the lifetime error of the previous workload kind", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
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
    await app.open("/orgs/acme/sandrun/profiles");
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

  test("shows a duplicate profile name error on a short screen after Enter", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 500 });
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", { name: "Create runner profile" }).tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const conflict = dialog.getByText(
      "a runner profile with this name already exists",
    );
    await name.fill("linux-check");
    await name.tap();
    await browser.keyboard.press("Enter");
    await expect(conflict).toBeVisible();
    await expect(conflict).toBeInViewport();
    await expect(name).toBeFocused();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await app.screenshot("short-screen-profile-name-conflict");
  });

  test("keeps a pasted name longer than 40 characters and exposes the limit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/orgs/acme/sandrun/profiles");
    await screen.getByRole("button", "Create runner profile").tap();

    const dialog = screen.getByRole("dialog", "Create a runner profile");
    const name = dialog.getByLabel("Name");
    const intended = "a".repeat(43) + "-suffix";
    // Copy the text in the field itself, so that the paste is a real one and
    // the browser applies the field's length restriction to it.
    await name.fill(intended);
    await name.tap();
    await browser.keyboard.press("ControlOrMeta+A");
    await browser.keyboard.press("ControlOrMeta+C");
    await browser.keyboard.press("Backspace");
    await browser.keyboard.press("ControlOrMeta+V");
    await expect(name).toHaveValue(intended);
    await expect(
      dialog.getByText(
        "Lowercase kebab-case, 1 to 40 characters. A GitHub job profile gets the runs-on label sandrun-<name>.",
      ),
    ).toBeVisible();
    await app.screenshot("pasted-overlong-profile-name-kept");

    await dialog.getByRole("button", { name: "Create profile" }).tap();
    await expect(
      dialog.getByText("Use 1 to 40 lowercase letters", { exact: false }),
    ).toBeVisible();
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await app.screenshot("pasted-overlong-profile-name-rejected");
  });

  test("focuses an invalid picker of a saved profile", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.setViewport({ width: 375, height: 720 });
    await app.open("/orgs/acme/sandrun/profiles");
    await screen
      .getByRole("listitem")
      .filter({ hasText: "windows-dev ·" })
      .getByRole("button", "Edit windows-dev")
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
