// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { PENDING_INVITATION_KEY } from "../src/invitation.ts";

const INVITATION_PATH = "/invitations/accept";
const FIRST_SECRET = "osi_fixture_ended_session";
const CONTOSO_SECRET = "osi_mock_contoso_invitation";
const CONTOSO = "0193a000-0000-7000-8000-000000000003";

function storedInvitation(browser: Browser) {
  return browser.evaluate(
    (key) => sessionStorage.getItem(key),
    PENDING_INVITATION_KEY,
  );
}

function acceptances(browser: Browser) {
  return browser.evaluate(
    () =>
      JSON.parse(
        sessionStorage.getItem("ownsand-e2e-invitation-sign-in-calls") ?? "[]",
      ) as string[],
  );
}

async function openReplacement(browser: Browser) {
  await browser.evaluate((secret) => {
    location.hash = `secret=${secret}`;
    return null;
  }, CONTOSO_SECRET);
  await expect.poll(() => browser.evaluate(() => location.hash)).toBe("");
}

async function finishSignIn(browser: Browser, outcome: "redirect" | "fail") {
  await browser.evaluate((detail) => {
    window.dispatchEvent(
      new CustomEvent("ownsand-e2e-finish-sign-in", { detail }),
    );
    return null;
  }, outcome);
}

describe("invitation sign-in handoff", () => {
  for (const scenario of [
    "signed-out",
    "ended-session",
    "retry",
    "before-sign-in",
    "original-link",
  ] as const) {
    test(`accepts the intended invitation after sign-in (${scenario})`, async ({
      app,
      browser,
      screen,
    }) => {
      const endedSession = scenario === "ended-session";
      const originalLink = scenario === "original-link";
      const initialSecret = originalLink ? CONTOSO_SECRET : FIRST_SECRET;
      const query = endedSession ? "?ended-session" : "";
      await browser.addInitScript(() => {
        Date.now = () => Date.UTC(2026, 10, 20, 12);
      });
      await app.open(
        `/invitation-sign-in.html${query}#secret=${initialSecret}`,
      );

      const accept = screen.getByRole("button", "Accept invitation");
      const signIn = screen.getByRole(
        "button",
        endedSession ? "Sign in with Delino" : "Sign in to accept",
      );
      if (endedSession) {
        await accept.tap();
        await expect(
          screen.getByText("Your session ended. Sign in again."),
        ).toBeVisible();
      }
      await expect(signIn).toBeVisible();

      let redirectSecret = initialSecret;
      if (scenario === "before-sign-in") {
        await openReplacement(browser);
        redirectSecret = CONTOSO_SECRET;
      }
      expect(await storedInvitation(browser)).toBeNull();
      await signIn.tap();
      expect(await storedInvitation(browser)).toBe(redirectSecret);

      if (scenario === "signed-out" || endedSession || scenario === "retry") {
        await openReplacement(browser);
      }
      if (scenario === "retry") {
        await finishSignIn(browser, "fail");
        await expect(
          screen.getByText("Sign-in did not start.", { exact: false }),
        ).toBeVisible();
        await signIn.tap();
        expect(await storedInvitation(browser)).toBe(CONTOSO_SECRET);
      }

      await finishSignIn(browser, "redirect");
      await expect
        .poll(() =>
          browser.evaluate(() =>
            performance
              .getEntriesByType("navigation")
              .some((entry) => new URL(entry.name).search === "?callback"),
          ),
        )
        .toBe(true);
      await expect(browser).toHaveURL(INVITATION_PATH);
      await expect(accept).toBeVisible();
      expect(await browser.evaluate(() => location.hash)).toBe("");
      const earlierCalls = endedSession ? [FIRST_SECRET] : [];
      expect(await acceptances(browser)).toEqual(earlierCalls);
      await app.screenshot(`invitation-after-callback-${scenario}`);
      await accept.tap();
      await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
      expect(await acceptances(browser)).toEqual([
        ...earlierCalls,
        CONTOSO_SECRET,
      ]);
      expect(await storedInvitation(browser)).toBeNull();
    });
  }
});
