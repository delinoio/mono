// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("sandrun");

const SECRET = "sri_mock_contoso_invitation";

describe("invitation visit", () => {
  test("keeps the form of a batched return usable when the earlier acceptance settles", async ({
    app,
    browser,
    screen,
  }) => {
    const join = screen.getByRole("button", "Join organization");
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(screen.getByRole("heading", "Organizations")).toBeVisible();
    await app.open("/invitation-visit-fixture.html");
    await expect(
      screen.getByRole("heading", "Accept an invitation"),
    ).toBeVisible();

    await screen.getByLabel("Invitation link or secret").fill(SECRET);
    await join.tap();
    await expect
      .poll(() => browser.evaluate(() => window.invitationVisit.acceptCalls))
      .toBe(1);
    await expect(join).toBeDisabled();

    expect(
      await browser.evaluate(
        () => window.invitationVisit.listInvalidated() ?? null,
      ),
    ).toBe(false);
    // Both transitions occur in one browser task, so React renders one update.
    await browser.evaluate((secret) => {
      window.history.pushState(null, "", "/");
      window.dispatchEvent(new PopStateEvent("popstate"));
      window.history.pushState(
        null,
        "",
        `/invitations/accept#secret=${secret}`,
      );
      window.dispatchEvent(new PopStateEvent("popstate"));
      return null;
    }, SECRET);
    await expect(join).toBeEnabled();
    await app.screenshot("invitation-batched-return-pending");

    await browser.evaluate(() => {
      window.invitationVisit.release();
      return null;
    });
    await expect
      .poll(() => browser.evaluate(() => window.invitationVisit.acceptSettled))
      .toBe(true);
    // The settled acceptance still refreshes the organization list.
    await expect
      .poll(() =>
        browser.evaluate(
          () => window.invitationVisit.listInvalidated() ?? null,
        ),
      )
      .toBe(true);

    await expect(browser).toHaveURL("/invitations/accept");
    await expect(join).toBeEnabled();
    // The input is a secure field, so its value is checked in the unit test.
    expect(
      await browser.evaluate(() => window.invitationVisit.acceptCalls),
    ).toBe(1);
    await app.screenshot("invitation-batched-return-settled");
  });
});
