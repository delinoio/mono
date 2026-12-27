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
});
