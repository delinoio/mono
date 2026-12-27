// SPDX-License-Identifier: Apache-2.0
import { describe, test, type Browser } from "@e2e-dev/web";
import { expect } from "e2e";
import { PENDING_INVITATION_KEY } from "../../../../packages/console-ownsand/src/invitation.ts";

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

async function openReplacement(browser: Browser, secret = CONTOSO_SECRET) {
  await browser.evaluate((secret) => {
    location.hash = `secret=${secret}`;
    return null;
  }, secret);
  await expect.poll(() => browser.evaluate(() => location.hash)).toBe("");
}

async function finishSignIn(
  browser: Browser,
  outcome: "redirect" | "fail" | "complete",
) {
  await browser.evaluate((detail) => {
    window.dispatchEvent(
      new CustomEvent("ownsand-e2e-finish-sign-in", { detail }),
    );
    return null;
  }, outcome);
}

describe("invitation sign-in handoff", () => {
  test("a concurrent token failure does not show a sign-in failure", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(`/invitation-sign-in.html#secret=${FIRST_SECRET}`);
    const signIn = screen.getByRole("button", "Sign in to accept");
    const pendingButton = browser.locator("main button[data-pending]");
    await signIn.tap();
    await expect(pendingButton).toHaveCount(1);

    await browser.evaluate(() => {
      window.dispatchEvent(new Event("ownsand-e2e-request-token"));
      return null;
    });
    await expect
      .poll(() =>
        browser.evaluate(
          () => document.documentElement.dataset.tokenResult ?? null,
        ),
      )
      .toBe("unavailable");
    await expect(pendingButton).toHaveCount(1);

    // Keep the document open to inspect what sign-in reported after it settled.
    await finishSignIn(browser, "complete");
    await expect(pendingButton).toHaveCount(0);
    await expect(
      screen.getByText("Sign-in did not start.", { exact: false }),
    ).toHaveCount(0);
    await expect(signIn).toBeVisible();
    await app.screenshot("invitation-sign-in-after-concurrent-token-failure");
  });

  test("an ended invitation session can retry sign-in with its secret", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open(
      `/invitation-sign-in.html?ended-session#secret=${FIRST_SECRET}`,
    );
    await screen.getByRole("button", "Accept invitation").tap();
    const signIn = screen.getByRole("button", "Sign in with Delino");
    const html = browser.locator("html");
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
    expect(await storedInvitation(browser)).toBe(FIRST_SECRET);
    await app.screenshot("invitation-recovery-sign-in-pending");

    await finishSignIn(browser, "fail");
    const failure = screen.getByText("Sign-in did not start.", {
      exact: false,
    });
    await expect(failure).toBeVisible();
    await expect(signIn).toBeEnabled();
    expect(await storedInvitation(browser)).toBe(FIRST_SECRET);
    await app.screenshot("invitation-recovery-sign-in-failed");
    await signIn.tap();
    await expect(failure).toHaveCount(0);
    await expect(html).toHaveAttribute("data-sign-in-attempts", "2");
    expect(await storedInvitation(browser)).toBe(FIRST_SECRET);
    await finishSignIn(browser, "complete");
    await expect(signIn).toBeEnabled();
    expect(await acceptances(browser)).toEqual([FIRST_SECRET]);
  });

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
        const signInError = screen.getByText("Sign-in did not start.", {
          exact: false,
        });
        await expect(signInError).toBeVisible();
        await app.screenshot("invitation-sign-in-retry-available");
        await signIn.tap();
        await expect(signInError).toHaveCount(0);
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

describe("the sign-in screen after the missing-link page", () => {
  test("focuses the heading when the keyboard follows the link out of the page", async ({
    app,
    browser,
    screen,
  }) => {
    // No fragment: the page reports a missing invitation link while signed out.
    await app.open("/invitation-sign-in.html");
    await browser.evaluate(() => {
      history.replaceState(null, "", "/invitations/accept");
      window.dispatchEvent(new PopStateEvent("popstate"));
      return null;
    });
    const link = screen.getByRole("link", "Go to your organizations");
    await expect(link).toBeVisible();
    // The top bar has its own Tab stops; focus the link as a keyboard user
    // arrives at it, then activate it with Enter.
    await browser.evaluate(() => {
      document.querySelector<HTMLElement>("main a")?.focus();
      return null;
    });
    await expect(link).toBeFocused();
    await browser.keyboard.press("Enter");
    await expect(browser).toHaveURL("/");
    const heading = browser.locator("main h1");
    await expect(heading).toHaveAttribute("tabindex", "-1");
    await expect(heading).toBeFocused();
    await app.screenshot("sign-in-heading-focused-after-missing-link");
  });
});

describe("invitation acceptance route visits", () => {
  test("reopens a pending invitation and uses its original success", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript(() => {
      Date.now = () => Date.UTC(2026, 10, 20, 12);
    });
    await app.open(
      `/invitation-sign-in.html?held-acceptance#secret=${CONTOSO_SECRET}`,
    );
    const accept = screen.getByRole("button", "Accept invitation");
    await accept.tap();
    await expect.poll(() => acceptances(browser)).toEqual([CONTOSO_SECRET]);

    await openReplacement(browser, FIRST_SECRET);
    await accept.tap();
    await expect
      .poll(() => acceptances(browser))
      .toEqual([CONTOSO_SECRET, FIRST_SECRET]);

    await openReplacement(browser, CONTOSO_SECRET);
    const pending = browser.locator("main button[data-pending]:visible");
    await expect(pending).toBeVisible();
    expect(
      await browser.evaluate(() => {
        const button = Array.from(
          document.querySelectorAll<HTMLButtonElement>(
            "main button[data-pending]",
          ),
        ).find((element) => element.getClientRects().length > 0);
        button?.click();
        return button?.getAttribute("aria-disabled") ?? null;
      }),
    ).toBe("true");
    expect(await acceptances(browser)).toEqual([CONTOSO_SECRET, FIRST_SECRET]);
    await app.screenshot("invitation-reopened-pending");

    await browser.evaluate((secret) => {
      window.dispatchEvent(
        new Event(`ownsand-e2e-release-acceptance:${secret}`),
      );
      return null;
    }, CONTOSO_SECRET);
    await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
    expect(await acceptances(browser)).toEqual([CONTOSO_SECRET, FIRST_SECRET]);
    await app.screenshot("invitation-reopened-joined");
  });

  for (const scenario of ["active", "back", "return", "not-now"] as const) {
    test(`settles a held acceptance (${scenario})`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(() => {
        Date.now = () => Date.UTC(2026, 10, 20, 12);
      });
      await app.open(
        `/invitation-sign-in.html?held-acceptance#secret=${CONTOSO_SECRET}`,
      );
      const accept = screen.getByRole("button", "Accept invitation");
      await accept.tap();
      await expect.poll(() => acceptances(browser)).toEqual([CONTOSO_SECRET]);
      const length = await browser.evaluate(() => history.length);

      if (scenario === "not-now") {
        await screen.getByRole("link", "Not now").tap();
        await expect(browser).toHaveURL("/");
      }
      await browser.evaluate(
        async ({ scenario, key, secret, path, acceptedSecret }) => {
          const release = () =>
            window.dispatchEvent(
              new Event(`ownsand-e2e-release-acceptance:${acceptedSecret}`),
            );
          if (scenario === "back") {
            // Release the request during the Back event, after the router has
            // received the departure.
            await new Promise<void>((resolve) => {
              window.addEventListener(
                "popstate",
                () => {
                  release();
                  resolve();
                },
                { once: true },
              );
              history.back();
            });
          } else {
            if (scenario === "return") {
              // Two real traversals use separate browser tasks. Deliver both
              // destinations in one task to exercise a batched React update.
              for (const [entry, url] of [
                ["organizations", "/"],
                ["later-invitation", path],
              ]) {
                const state = { entry };
                history.replaceState(state, "", url);
                window.dispatchEvent(new PopStateEvent("popstate", { state }));
              }
              sessionStorage.setItem(key, secret);
            }
            release();
          }
          return null;
        },
        {
          scenario,
          key: PENDING_INVITATION_KEY,
          secret: FIRST_SECRET,
          path: INVITATION_PATH,
          acceptedSecret: CONTOSO_SECRET,
        },
      );
      await expect
        .poll(() =>
          browser.evaluate(
            () =>
              document.documentElement.dataset.acceptanceSucceeded === "true",
          ),
        )
        .toBe(true);

      if (scenario === "active") {
        await expect(browser).toHaveURL(`/orgs/${CONTOSO}/sandboxes`);
      } else if (scenario === "return") {
        await expect(browser).toHaveURL(INVITATION_PATH);
        await expect(accept).toBeVisible();
        expect(
          await browser.evaluate(() =>
            Boolean(document.querySelector("main button[data-pending]")),
          ),
        ).toBe(false);
      } else {
        await expect(browser).toHaveURL("/");
        await expect(screen.getByText("Contoso Research")).toBeVisible();
      }
      expect(await browser.evaluate(() => history.state)).toEqual(
        scenario === "return"
          ? { entry: "later-invitation" }
          : scenario === "back"
            ? { entry: "organizations" }
            : null,
      );
      expect(await browser.evaluate(() => history.length)).toBe(
        length + (scenario === "not-now" ? 1 : 0),
      );
      expect(await storedInvitation(browser)).toBe(
        scenario === "return" ? FIRST_SECRET : null,
      );
      await app.screenshot(`invitation-acceptance-${scenario}`);
    });
  }
});
