// SPDX-License-Identifier: Apache-2.0

import { describe, test } from "@e2e-dev/web";
import { useModuleFixture } from "../mock/module.ts";
import { expect } from "e2e";

import { INVITATION_SECRET } from "./seed-data.ts";

describe("sign-in", () => {
  useModuleFixture("sandrun");
  for (const { url, cleanPath, notice } of [
    {
      url: `/invitations/accept?source=fixture#secret=${INVITATION_SECRET}`,
      cleanPath: "/invitations/accept?source=fixture",
      notice: "Sign in, then open the invitation link again.",
    },
    {
      url: "/github/setup?installation_id=51000001&code=gh_code&state=mock-state#return",
      cleanPath: "/github/setup#return",
      notice:
        "Sign in, then start the GitHub installation again from your organization's integrations.",
    },
  ]) {
    test(`cleans ${cleanPath} before sign-in`, async ({
      app,
      browser,
      screen,
    }) => {
      await app.open(url);

      await expect(screen.getByText(notice)).toBeVisible();
      await expect(browser).toHaveURL(cleanPath);
    });
  }

  for (const slashes of [1, 2, 3]) {
    test(`clears a replacement invitation fragment while signed out with ${slashes} leading slashes`, async ({
      app,
      browser,
      screen,
    }) => {
      const path = `${app.baseUrl}${"/".repeat(slashes)}invitations/accept?source=fixture`;
      const notice = screen.getByText(
        "Sign in, then open the invitation link again.",
      );
      await app.open(`${path}#secret=${INVITATION_SECRET}`);
      await expect(notice).toBeVisible();
      await expect(browser).toHaveURL(path);

      const historyLength = await browser.evaluate(async () => {
        const length = window.history.length;
        const changed = new Promise<void>((resolve) => {
          window.addEventListener("hashchange", () => resolve(), {
            once: true,
          });
        });
        window.location.replace("#secret=sri_replacement_fixture");
        await changed;
        return length;
      });

      await expect(browser).toHaveURL(path);
      await expect(notice).toBeVisible();
      expect(
        await browser.evaluate(() => ({
          historyLength: window.history.length,
          historyState: window.history.state,
          localStorageLength: window.localStorage.length,
          sessionStorageLength: window.sessionStorage.length,
        })),
      ).toEqual({
        historyLength,
        historyState: null,
        localStorageLength: 0,
        sessionStorageLength: 0,
      });
      await app.screenshot("signed-out-invitation-fragment-cleared");
    });
  }

  test("returns to sign-in from a direct mock callback visit", async ({
    app,
    browser,
    screen,
  }) => {
    await app.open("/callback");

    await expect(browser).toHaveURL(/\/$/);
    await expect(
      screen.getByRole("button", "Sign in with Delino"),
    ).toBeVisible();
    await expect(
      screen.getByText(
        "Sign-in did not start. Check your connection and try again.",
      ),
    ).toBeHidden();
  });

  test("signs in and lists the mock organizations in resolved development mode", async ({
    app,
    screen,
  }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();

    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
    await expect(screen.getByRole("link", "Acme Robotics Owner")).toBeVisible();
    await expect(screen.getByRole("link", "Account settings")).toHaveAttribute(
      "href",
      "https://accounts.delino.io",
    );
    await expect(screen.getByRole("link", "OwnSand console")).toHaveAttribute(
      "href",
      "https://console.delino.io/products/ownsand",
    );
  });
});
