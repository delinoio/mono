// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const cors = {
  "access-control-allow-origin": "*",
  "access-control-allow-methods": "GET, POST, OPTIONS",
  "access-control-allow-headers": "*",
};

async function interceptFallbackRecovery(
  browser: Browser,
  appOrigin: string,
  page: "sessions" | "connections",
) {
  await seedFixtureSession(browser, appOrigin, { accountToken: true });
  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers: cors });
      return;
    }
    await route.fulfill({
      contentType: "application/proto",
      headers: cors,
      body: new Uint8Array(),
    });
  });
  let reads = 0;
  await browser.route(`${LOGTO_ENDPOINT}/**`, async (route) => {
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers: cors });
      return;
    }
    const path = new URL(route.request.url).pathname;
    if (page === "sessions") {
      if (path === "/api/my-account/sessions") {
        reads += 1;
        if (reads === 1) {
          await route.fulfill({ status: 503, headers: cors, json: {} });
        } else {
          await route.fulfill({ headers: cors, json: { sessions: [] } });
        }
        return;
      }
      if (path === "/api/my-account/grants") {
        await route.fulfill({ headers: cors, json: { grants: [] } });
        return;
      }
    } else {
      if (path === "/api/my-account") {
        reads += 1;
        if (reads === 1) {
          await route.fulfill({ status: 503, headers: cors, json: {} });
        } else {
          await route.fulfill({ headers: cors, json: {} });
        }
        return;
      }
      if (path === "/api/my-account/mfa-verifications") {
        await route.fulfill({ headers: cors, json: [] });
        return;
      }
    }
    await route.abort();
  });
  return {
    get reads() {
      return reads;
    },
  };
}

async function markPersistentStatusRegion(browser: Browser) {
  const region = browser.locator('main p[role="status"][aria-live="polite"]');
  await expect(region).toHaveText("");
  const marked = await browser.evaluate(() => {
    const status = document.querySelector(
      'main p[role="status"][aria-live="polite"]',
    );
    if (!(status instanceof HTMLElement)) return false;
    status.dataset.recoveryProbe = "mounted";
    return true;
  });
  expect(marked).toBe(true);
}

async function expectRecoveredStatus(browser: Browser, text: string) {
  await expect(browser.locator('main [role="status"]')).toHaveText(text);
  const persisted = await browser.evaluate(() => {
    const status = document.querySelector(
      'main p[role="status"][aria-live="polite"][data-recovery-probe="mounted"]',
    );
    return status?.textContent ?? null;
  });
  expect(persisted).toBe(text);
}

async function refreshAfterStaleWindow(browser: Browser) {
  await browser.evaluate(async () => {
    const now = Date.now;
    // Make the cached account read stale for the window-focus refetch.
    Date.now = () => now() + 16_000;
    try {
      window.dispatchEvent(new Event("visibilitychange"));
      await Promise.resolve();
    } finally {
      Date.now = now;
    }
    return null;
  });
}

describe("personal account fallback recovery", () => {
  for (const width of [1280, 320]) {
    test(`Sessions: announces recovery and focuses the list heading after the fallback notice clears at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      const state = await interceptFallbackRecovery(
        browser,
        app.baseUrl,
        "sessions",
      );
      await app.open("/account/sessions");

      const noticeAction = screen.getByRole("button", "Open sign-in settings");
      await expect(noticeAction).toBeVisible();
      await noticeAction.focus();
      await expect(noticeAction).toBeFocused();
      await markPersistentStatusRegion(browser);

      await refreshAfterStaleWindow(browser);
      await expect.poll(() => state.reads).toBeGreaterThanOrEqual(2);

      const heading = screen.getByRole("heading", "Active sessions");
      await expect(heading).toBeFocused();
      await expectRecoveredStatus(browser, "Active sessions updated.");
      await expect(screen.getByText("No active sessions found.")).toBeVisible();
      await expect(
        screen.getByText("No authorized applications."),
      ).toBeVisible();
    });

    test(`Connected accounts: announces recovery and focuses the providers heading after the fallback notice clears at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      const state = await interceptFallbackRecovery(
        browser,
        app.baseUrl,
        "connections",
      );
      await app.open("/account/connections");

      const noticeAction = screen.getByRole("button", "Open sign-in settings");
      await expect(noticeAction).toBeVisible();
      await noticeAction.focus();
      await expect(noticeAction).toBeFocused();
      await markPersistentStatusRegion(browser);

      await refreshAfterStaleWindow(browser);
      await expect.poll(() => state.reads).toBeGreaterThanOrEqual(2);

      const heading = screen.getByRole("heading", "Sign-in providers");
      await expect(heading).toBeFocused();
      await expectRecoveredStatus(browser, "Connected accounts updated.");
      await expect(screen.getByText("GitHub")).toBeVisible();
      await browser.keyboard.press("Tab");
      await expect(screen.getByRole("button", "Connect GitHub")).toBeFocused();
    });
  }
});
