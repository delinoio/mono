// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import { Role } from "@delino/ownsand-protos/v1/common_pb";

// The device removal fixture serves the caller role from this key, for the
// administrator `user-admin-jun`, and applies it again on every refresh.
const ROLE_KEY = "ownsand-e2e-device-removal-role";

describe("API key create dialog after a scope change", () => {
  test("stays closed when the administrator role returns", async ({
    app,
    browser,
    screen,
  }) => {
    const setRole = (role: Role) =>
      browser.evaluate(
        async ([key, value]) => {
          sessionStorage.setItem(key, value);
          const now = Date.now;
          // Make the organization query stale for the normal visibility refresh.
          Date.now = () => now() + 11_000;
          try {
            window.dispatchEvent(new Event("visibilitychange"));
            await Promise.resolve();
          } finally {
            Date.now = now;
          }
          return null;
        },
        [ROLE_KEY, String(role)] as const,
      );
    await app.open("/");
    await browser.evaluate(
      ([key, value]) => {
        sessionStorage.setItem(key, value);
        return null;
      },
      [ROLE_KEY, String(Role.ADMIN)] as const,
    );
    await app.open("/orgs/acme/ownsand/api-keys");
    await screen.getByRole("button", "Create API key").tap();
    const dialog = screen.getByRole("dialog");
    await expect(dialog).toBeVisible();

    await setRole(Role.MEMBER);
    await expect(
      screen.getByRole("heading", "Personal API keys"),
    ).toBeVisible();
    await expect(dialog).toHaveCount(0);

    await setRole(Role.ADMIN);
    await expect(screen.getByRole("heading", "API keys")).toBeVisible();
    await expect(screen.getByRole("radio", "Organization")).toBeVisible();
    await expect(dialog).toHaveCount(0);
    await app.screenshot("api-key-scope-dialog-after-role-returns");

    await screen.getByRole("button", "Create API key").tap();
    await expect(dialog).toBeVisible();
  });
});
