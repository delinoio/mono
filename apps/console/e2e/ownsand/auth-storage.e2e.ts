// SPDX-License-Identifier: Apache-2.0
import { useModuleFixture } from "../mock/module.ts";
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

useModuleFixture("ownsand");

const STORAGE_UNAVAILABLE =
  "Sign-in is unavailable because your browser blocks local storage.";
const SIGN_IN = "Sign in with Delino";

describe("Logto startup storage", () => {
  test("shows recovery when the initial ID-token read is denied", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      const getItem = Storage.prototype.getItem;
      const local = localStorage;
      Storage.prototype.getItem = function (key) {
        if (
          this === local &&
          key === "logto:storage-fixture:idToken" &&
          !sessionStorage.getItem("storage-enabled")
        ) {
          throw new DOMException("Local storage denied", "SecurityError");
        }
        return getItem.call(this, key);
      };
      window.addEventListener("unhandledrejection", () => {
        document.documentElement.dataset.unhandledRejection = "true";
      });
    }, app.baseUrl);

    let attempts = 0;
    await browser.route(
      "https://logto.test/oidc/.well-known/openid-configuration",
      async (route) => {
        attempts++;
        await route.fulfill({
          status: 503,
          headers: { "access-control-allow-origin": "*" },
        });
      },
    );
    await app.open("/ownsand-auth-storage.html");
    await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
      STORAGE_UNAVAILABLE,
    );
    await expect(screen.getByRole("button", SIGN_IN)).toHaveCount(0);
    await app.screenshot("sign-in-storage-denied");
    expect(
      await browser.evaluate(() =>
        document.documentElement.hasAttribute("data-unhandled-rejection"),
      ),
    ).toBe(false);

    expect(attempts).toBe(0);
    await browser.evaluate(() => {
      sessionStorage.setItem("storage-enabled", "true");
      return null;
    });
    await screen.getByRole("button", "Try again").click();
    await expect(screen.getByRole("button", SIGN_IN)).toBeVisible();
    expect(attempts).toBe(1);
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
  });

  test("keeps the invitation when Try again follows a denied storage read", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      const getItem = Storage.prototype.getItem;
      const local = localStorage;
      Storage.prototype.getItem = function (key) {
        if (
          this === local &&
          key === "logto:storage-fixture:idToken" &&
          !sessionStorage.getItem("storage-enabled")
        ) {
          throw new DOMException("Local storage denied", "SecurityError");
        }
        return getItem.call(this, key);
      };
    }, app.baseUrl);

    await app.open(
      "/ownsand-auth-storage.html?invitation#secret=osi_storage_retry",
    );
    await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
      STORAGE_UNAVAILABLE,
    );
    expect(await browser.evaluate(() => location.hash)).toBe("");

    await browser.evaluate(() => {
      sessionStorage.setItem("storage-enabled", "true");
      return null;
    });
    await screen.getByRole("button", "Try again").click();
    await expect(screen.getByRole("button", "Sign in to accept")).toBeVisible();
    await expect(
      screen.getByText("need an invitation link", { exact: false }),
    ).toHaveCount(0);
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
    await app.screenshot("invitation-storage-retry-resumed");
  });

  test("restores an active session when storage is readable", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      const now = Math.floor(Date.now() / 1000);
      const header = btoa(JSON.stringify({ alg: "ES384", typ: "JWT" }));
      const claims = btoa(
        JSON.stringify({
          sub: "fixture-user",
          iss: "https://logto.test/oidc",
          aud: "storage-fixture",
          iat: now,
          exp: now + 3600,
        }),
      );
      localStorage.setItem(
        "logto:storage-fixture:idToken",
        `${header}.${claims}.fixture`,
      );
    }, app.baseUrl);

    await app.open("/ownsand-auth-storage.html");
    await expect(screen.getByRole("button", "Sign out")).toBeVisible();
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
  });

  test("keeps the unconfigured sign-in notice when storage is blocked", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      Object.defineProperty(window, "localStorage", {
        get() {
          throw new DOMException("Local storage denied", "SecurityError");
        },
      });
    }, app.baseUrl);

    await app.open("/ownsand-auth-storage.html?unconfigured");
    await expect(screen.getByRole("main").getByRole("alert")).toHaveText(
      "Sign-in is not configured for this build.",
    );
    await expect(screen.getByRole("button", "Try again")).toHaveCount(0);
  });

  test("keeps callback session errors distinct from startup errors", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      sessionStorage.setItem("logto:storage-fixture:signInSession", "{");
    }, app.baseUrl);

    await app.open("/ownsand-auth-storage.html?callback");
    await expect(
      screen.getByText("Something went wrong. Try again."),
    ).toBeVisible();
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
    expect(await browser.evaluate(() => location.pathname)).toBe("/callback");
  });

  test("shows the callback error when sessionStorage is blocked", async ({
    app,
    browser,
    screen,
  }) => {
    await browser.addInitScript((appOrigin) => {
      if (location.origin !== appOrigin) return;
      // Save an invitation secret first, then block `sessionStorage` for
      // the page's own reads, like a browser that denies storage access.
      sessionStorage.setItem("ownsand.pending-invitation", "osi_pending");
      const real = sessionStorage;
      const blocked = {
        getItem(key: string) {
          if (key.startsWith("logto:storage-fixture")) {
            throw new DOMException("Session storage denied", "SecurityError");
          }
          return real.getItem(key);
        },
        setItem: (key: string, value: string) => real.setItem(key, value),
        removeItem: (key: string) => real.removeItem(key),
      };
      Object.defineProperty(window, "sessionStorage", {
        configurable: true,
        get: () => blocked,
      });
      window.addEventListener("unhandledrejection", () => {
        document.documentElement.dataset.unhandledRejection = "true";
      });
    }, app.baseUrl);

    await app.open("/ownsand-auth-storage.html?callback");
    await expect(
      screen.getByText("Something went wrong. Try again."),
    ).toBeVisible();
    await expect(screen.getByText(STORAGE_UNAVAILABLE)).toHaveCount(0);
    expect(await browser.evaluate(() => location.pathname)).toBe("/callback");
    expect(
      await browser.evaluate(
        () => sessionStorage.getItem("ownsand.pending-invitation") === null,
      ),
    ).toBe(true);
    expect(
      await browser.evaluate(() =>
        document.documentElement.hasAttribute("data-unhandled-rejection"),
      ),
    ).toBe(false);
    await app.screenshot("callback-session-storage-blocked");
  });
});
