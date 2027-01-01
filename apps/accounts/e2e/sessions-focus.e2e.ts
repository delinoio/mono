// SPDX-License-Identifier: Apache-2.0
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const SESSION_ONE = {
  payload: { uid: "sess-one", loginTs: 1790000000 },
  isCurrent: false,
  lastSubmission: {
    signInContext: {
      userAgent:
        "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
      city: "Seoul",
      country: "KR",
      ip: "198.51.100.18",
    },
  },
};

const SESSION_TWO = {
  payload: { uid: "sess-two", loginTs: 1790000000 },
  isCurrent: false,
  lastSubmission: {
    signInContext: {
      userAgent:
        "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0",
      city: "Tokyo",
      country: "JP",
      ip: "192.0.2.91",
    },
  },
};

async function interceptSessions(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin, { accountToken: true });
  const cors = {
    "access-control-allow-origin": "*",
    "access-control-allow-methods": "GET, POST, OPTIONS",
    "access-control-allow-headers": "*",
  };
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
  let sessionReads = 0;
  await browser.route(`${LOGTO_ENDPOINT}/**`, async (route) => {
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers: cors });
      return;
    }
    const url = new URL(route.request.url);
    if (url.pathname === "/api/my-account/sessions") {
      sessionReads += 1;
      await route.fulfill({
        headers: cors,
        json: {
          sessions:
            sessionReads === 1 ? [SESSION_ONE, SESSION_TWO] : [SESSION_ONE],
        },
      });
      return;
    }
    if (url.pathname === "/api/my-account/grants") {
      await route.fulfill({ headers: cors, json: { grants: [] } });
      return;
    }
    await route.abort();
  });
  return {
    get sessionReads() {
      return sessionReads;
    },
  };
}

describe("sessions device list focus", () => {
  for (const width of [1280, 320]) {
    test(`keeps keyboard focus in the device list after a refresh at ${width}px`, async ({
      app,
      browser,
      screen,
    }) => {
      await browser.setViewport({ width, height: 844 });
      const sessions = await interceptSessions(browser, app.baseUrl);
      await app.open("/account/sessions");

      const list = screen.getByRole("list", "Active sessions");
      const safariAction = list.getByRole(
        "button",
        "Sign out Safari on iPhone",
      );
      const firefoxAction = list.getByRole(
        "button",
        "Sign out Firefox on Linux",
      );
      await expect(safariAction).toHaveCount(1);
      await expect(firefoxAction).toHaveCount(1);
      await expect(screen.getByText("Safari on iPhone")).toBeVisible();
      await expect(screen.getByText("Firefox on Linux")).toBeVisible();
      await safariAction.focus();
      await browser.keyboard.press("Tab");
      await expect(firefoxAction).toBeFocused();

      await browser.evaluate(async () => {
        const now = Date.now;
        // Make the cached sessions stale for the window-focus refetch.
        Date.now = () => now() + 16_000;
        try {
          window.dispatchEvent(new Event("visibilitychange"));
          await Promise.resolve();
        } finally {
          Date.now = now;
        }
        return null;
      });

      await expect.poll(() => sessions.sessionReads).toBeGreaterThanOrEqual(2);
      await expect(screen.getByText("Firefox on Linux")).toHaveCount(0);
      await expect(firefoxAction).toHaveCount(0);
      await expect(safariAction).toBeFocused();
      await expect(browser.locator('main [role="status"]')).toHaveText(
        "Active sessions updated.",
      );

      await browser.keyboard.press("Tab");
      await browser.keyboard.press("Tab");
      await expect
        .poll(() => browser.evaluate(() => document.hasFocus()))
        .toBe(true);
      await expect(screen.getByText("Safari on iPhone")).toBeVisible();
    });
  }
});
