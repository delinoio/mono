// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { PENDING_INVITATION_KEY } from "../src/invitation.ts";
import { LOGTO_APP_ID, seedFixtureSession } from "./fixture-session.ts";

const STORAGE_UNAVAILABLE =
  "Sign-in is unavailable because your browser blocks local storage.";

describe("Logto startup storage", () => {
  for (const failure of ["getter", "getItem"] as const) {
    test(`keeps home and billing usable when localStorage ${failure} throws`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.addInitScript(
        ({ failure, appOrigin, appId, invitationKey }) => {
          if (location.origin !== appOrigin) return;

          if (location.pathname === "/callback") {
            sessionStorage.setItem(invitationKey, "bai_fixture_pending");
            sessionStorage.setItem(
              `logto:${appId}:signInSession`,
              JSON.stringify({
                redirectUri: `${location.origin}/callback`,
                codeVerifier: "fixture-verifier",
                state: "fixture-state",
              }),
            );
          }

          const denied = () => {
            throw new DOMException("Local storage denied", "SecurityError");
          };
          if (failure === "getter") {
            Object.defineProperty(window, "localStorage", { get: denied });
          } else {
            const storage = window.localStorage;
            const getItem = Storage.prototype.getItem;
            Storage.prototype.getItem = function (key) {
              return this === storage ? denied() : getItem.call(this, key);
            };
          }
        },
        {
          failure,
          appOrigin: app.baseUrl,
          appId: LOGTO_APP_ID,
          invitationKey: PENDING_INVITATION_KEY,
        },
      );

      await app.open("/");
      await expect(
        screen.getByRole("heading", "Delino Accounts", { level: 1 }),
      ).toBeVisible();
      await app.screenshot("home-with-storage-denied");
      await screen.getByRole("link", "Manage billing").click();
      await expect(screen.getByText(STORAGE_UNAVAILABLE)).toBeVisible();
      await expect(
        screen.getByRole("button", "Sign in with Delino"),
      ).toHaveCount(0);
      await app.screenshot("billing-with-storage-denied");

      await app.open(
        "/billing/invitations/accept#token=bai_fixture_invitation",
      );
      await expect(screen.getByText(STORAGE_UNAVAILABLE)).toBeVisible();
      await expect(screen.getByRole("button", "Sign in to accept")).toHaveCount(
        0,
      );
      expect(await browser.evaluate(() => location.hash)).toBe("");

      await app.open("/callback?code=fixture-code&state=fixture-state");
      await expect(screen.getByText(STORAGE_UNAVAILABLE)).toBeVisible();
      expect(await browser.evaluate(() => location.pathname)).toBe("/callback");
      await expect
        .poll(() =>
          browser.evaluate(
            (key) => sessionStorage.getItem(key),
            PENDING_INVITATION_KEY,
          ),
        )
        .toBe(null);
    });
  }

  test("restores a stored Logto session when local storage is readable", async ({
    app,
    browser,
    screen,
  }) => {
    await seedFixtureSession(browser, app.baseUrl);

    await app.open("/");
    await expect(
      screen.getByRole("heading", "Delino Accounts", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("button", "Sign out")).toBeVisible();
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
  });
});
