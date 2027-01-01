// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";

const SNAPSHOT = "0193a000…00b1";
const EXPORT = `Export snapshot ${SNAPSHOT}`;
const SIGN_IN = "Sign in with Delino";
const SESSION_ENDED = "Your session ended. Sign in again.";

function settleSignIn(browser: Browser, succeeded: boolean) {
  return browser.evaluate((detail) => {
    window.dispatchEvent(
      new CustomEvent("ownsand-e2e-settle-action-sign-in", { detail }),
    );
    return null;
  }, succeeded);
}

describe("sign-in after a direct action fails", () => {
  test("an export keeps the list visible and offers one sign-in at a time", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/action-sign-in.html?failure=unauthenticated");
    const snapshots = screen.getByRole("list", "Snapshots", { exact: true });
    const exportButton = snapshots.getByRole("button", EXPORT);
    await exportButton.tap();

    const html = browser.locator("html");
    const signIn = screen.getByRole("button", SIGN_IN);
    await expect(screen.getByText(SESSION_ENDED)).toBeVisible();
    await expect(snapshots).toBeVisible();
    await expect(html).toHaveAttribute("data-action-attempts", "1");
    expect(
      await browser.evaluate(() =>
        document.documentElement.hasAttribute("data-sign-in-attempts"),
      ),
    ).toBe(false);
    await signIn.tap();
    await expect(signIn).toHaveAttribute("aria-busy", "true");
    await browser.evaluate(() => {
      const button = document.querySelector<HTMLButtonElement>(
        "main .notice button[data-pending]",
      );
      if (!button) throw new Error("Missing pending sign-in button");
      button.click();
      return null;
    });
    await expect(html).toHaveAttribute("data-sign-in-attempts", "1");
    await app.screenshot("snapshot-recovery-sign-in-pending");

    await settleSignIn(browser, false);
    const failure = screen.getByText(
      "Sign-in did not start. Check your connection and try again.",
    );
    await expect(failure).toBeVisible();
    await expect(signIn).toBeEnabled();
    await app.screenshot("snapshot-recovery-sign-in-failed");
    await signIn.tap();
    await expect(failure).toHaveCount(0);
    await expect(html).toHaveAttribute("data-sign-in-attempts", "2");
    await settleSignIn(browser, true);
    await expect(signIn).toBeEnabled();
    await expect(html).toHaveAttribute("data-action-attempts", "1");
  });

  test("two sign-in controls on one page share one attempt", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/action-sign-in.html?lists");
    const controls = screen.getByRole("button", SIGN_IN);
    await expect(controls).toHaveCount(2);
    const html = browser.locator("html");

    await controls.first().tap();
    await expect(html).toHaveAttribute("data-sign-in-attempts", "1");
    // The second control joins the attempt in progress and starts no new one.
    await browser.evaluate(() => {
      const buttons = document.querySelectorAll<HTMLButtonElement>(
        "main .notice button",
      );
      if (buttons.length !== 2) throw new Error("Missing sign-in buttons");
      buttons[1]?.click();
      return null;
    });
    await expect(html).toHaveAttribute("data-sign-in-attempts", "1");
    await app.screenshot("two-sign-in-controls-pending");

    await settleSignIn(browser, false);
    const failure = screen.getByText(
      "Sign-in did not start. Check your connection and try again.",
    );
    await expect(failure.first()).toBeVisible();
    await expect(controls.first()).toBeEnabled();
    await expect(controls.last()).toBeEnabled();
    await app.screenshot("two-sign-in-controls-failed");

    // A later activation of the other control starts a new attempt.
    await controls.last().tap();
    await expect(failure).toHaveCount(0);
    await expect(html).toHaveAttribute("data-sign-in-attempts", "2");
    await settleSignIn(browser, true);
    await expect(controls.last()).toBeEnabled();
    await expect(html).toHaveAttribute("data-sign-in-attempts", "2");
  });

  test("a policy save keeps the draft and offers sign-in on this visit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/action-sign-in.html?policy&failure=unauthenticated");
    const policy = screen.getByRole("region", "Agent version policy");
    const hold = policy.getByRole("radio", "Hold updates");
    await hold.tap();
    await policy.getByRole("button", "Save policy").tap();

    const signIn = policy.getByRole("button", SIGN_IN);
    await expect(signIn).toBeVisible();
    await expect(hold).toHaveAttribute("aria-checked", "true");
    await app.screenshot("policy-save-sign-in-recovery");
    await screen.getByRole("link", "Snapshots", { exact: true }).tap();
    await screen.getByRole("link", "Settings", { exact: true }).tap();
    await expect(policy).toBeVisible();
    await expect(screen.getByRole("button", SIGN_IN)).toHaveCount(0);
    expect(
      await browser.evaluate(() =>
        document.documentElement.hasAttribute("data-sign-in-attempts"),
      ),
    ).toBe(false);
  });

  for (const { failure, message } of [
    {
      failure: "",
      message: `Export already complete for snapshot ${SNAPSHOT}.`,
    },
    {
      failure: "permission",
      message: `Export failed for snapshot ${SNAPSHOT}. You do not have permission to do this.`,
    },
    {
      // The console text for the billing reason, not the server message.
      failure: "billing",
      message: `Export failed for snapshot ${SNAPSHOT}. The linked billing account has no active subscription or no balance. Manage billing at https://accounts.delino.io.`,
    },
  ]) {
    test(`an export keeps its usual feedback (${failure || "success"})`, async ({
      app,
      screen,
    }) => {
      await app.open(`/action-sign-in.html?failure=${failure}`);
      await screen.getByRole("button", EXPORT).tap();
      const notifications = screen.getByRole("region", "Notifications");
      await expect(notifications.getByText(message)).toBeVisible();
      await expect(screen.getByRole("button", SIGN_IN)).toHaveCount(0);
      const billing = notifications.getByRole("link", "Open billing");
      if (failure === "billing") {
        await expect(billing).toHaveAttribute(
          "href",
          "https://accounts.delino.io",
        );
      } else {
        await expect(billing).toHaveCount(0);
      }
    });
  }
});
