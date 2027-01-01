// SPDX-License-Identifier: Apache-2.0
import { type Browser, type WebRoute, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  LOGTO_APP_ID,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

const desktopChrome = (platform: string, override = "") =>
  `Mozilla/5.0 (${platform}) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36${override ? ` ${override}` : ""}`;
const androidChrome = (override = "") =>
  `Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36${override ? ` ${override}` : ""}`;

const SESSION_USER_AGENTS = [
  "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
  desktopChrome("X11; Linux x86_64"),
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:131.0) Gecko/20100101 Firefox/131.0",
  desktopChrome("Macintosh; Intel Mac OS X 10_15_7", "Edg/131.0.0.0"),
  androidChrome("OPR/85.0.0.0"),
  androidChrome(),
  "Delino-CLI/1.0",
];

const AUTHORIZED_APPS = ["Notes", "Delino CLI", "SandRun"];

const CORS_HEADERS = {
  "access-control-allow-origin": "*",
  "access-control-allow-methods": "GET, POST, DELETE, OPTIONS",
  "access-control-allow-headers": "authorization, content-type, accept",
};

interface Fixtures {
  sessions: readonly string[];
  apps: readonly { readonly id: string; readonly name: string }[];
  identities: Record<
    string,
    { readonly details: { readonly name?: string; readonly email?: string } }
  >;
}

async function intercept(
  browser: Browser,
  appOrigin: string,
  fixtures: Fixtures,
) {
  await seedFixtureSession(browser, appOrigin);
  await browser.addInitScript(
    ({ appId, appOrigin }) => {
      if (location.origin !== appOrigin) return;
      const key = `logto:${appId}:accessToken`;
      const stored = localStorage.getItem(key);
      if (!stored) return;
      const tokens = JSON.parse(stored) as Record<string, unknown>;
      const now = Math.floor(Date.now() / 1000);
      tokens["@"] = {
        token: "fixture-token",
        scope: "",
        expiresAt: now + 3600,
      };
      localStorage.setItem(key, JSON.stringify(tokens));
    },
    { appId: LOGTO_APP_ID, appOrigin },
  );

  await browser.route(`${API_ORIGIN}/**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "POST",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: new Uint8Array(),
    });
  });

  const handleAccount = async (route: WebRoute) => {
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers: CORS_HEADERS });
      return;
    }
    const path = new URL(route.request.url).pathname;
    if (path === "/api/my-account/sessions") {
      await route.fulfill({
        status: 200,
        headers: CORS_HEADERS,
        json: {
          sessions: fixtures.sessions.map((userAgent, index) => ({
            payload: { uid: `session-${index}` },
            lastSubmission: { signInContext: { userAgent } },
          })),
        },
      });
      return;
    }
    if (path === "/api/my-account/grants") {
      await route.fulfill({
        status: 200,
        headers: CORS_HEADERS,
        json: {
          grants: fixtures.apps.map((app) => ({
            id: app.id,
            application: { id: `${app.id}-client`, name: app.name },
            payload: { openid: { scope: "openid profile" } },
          })),
        },
      });
      return;
    }
    if (path === "/api/my-account") {
      // No account password keeps the last-method guard driven by the
      // connected providers.
      await route.fulfill({
        status: 200,
        headers: CORS_HEADERS,
        json: { hasPassword: false, identities: fixtures.identities },
      });
      return;
    }
    if (path === "/api/my-account/mfa-verifications") {
      await route.fulfill({
        status: 200,
        headers: CORS_HEADERS,
        json: [],
      });
      return;
    }
    await route.fulfill({ status: 404, headers: CORS_HEADERS });
  };
  await browser.route(`${LOGTO_ENDPOINT}/api/my-account`, handleAccount);
  await browser.route(`${LOGTO_ENDPOINT}/api/my-account/**`, handleAccount);
}

const SESSIONS_FIXTURE: Fixtures = {
  sessions: SESSION_USER_AGENTS,
  apps: AUTHORIZED_APPS.map((name, index) => ({
    id: `grant-${index}`,
    name,
  })),
  identities: {},
};

const CONNECTIONS_FIXTURE: Fixtures = {
  sessions: [],
  apps: [],
  identities: {
    github: { details: { name: "@alexkim" } },
    google: { details: { email: "alex@delino.io" } },
    apple: { details: { email: "alex@icloud.com" } },
  },
};

const TWO_PROVIDERS_FIXTURE: Fixtures = {
  sessions: [],
  apps: [],
  identities: {
    github: { details: { name: "@alexkim" } },
    google: { details: { email: "alex@delino.io" } },
  },
};

describe("account list action names", () => {
  for (const width of [1280, 320]) {
    test(`Sessions: names each device and application in its action at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await intercept(browser, app.baseUrl, SESSIONS_FIXTURE);
      await browser.setViewport({ width, height: 1000 });
      await app.open("/account/sessions");

      for (const name of [
        "Sign out Safari on iPhone",
        "Sign out Chrome on Linux",
        "Sign out Firefox on Windows",
        "Sign out Edge on macOS",
        "Sign out Opera on Android",
        "Sign out Chrome on Android",
        "Revoke Delino CLI",
        "Revoke access Notes",
        "Revoke access Delino CLI",
        "Revoke access SandRun",
      ]) {
        await expect(screen.getByRole("button", { name })).toBeVisible();
      }
      const activeList = screen.getByRole("list", { name: "Active sessions" });
      await expect(
        activeList.getByRole("button", { name: /^Sign out$/ }),
      ).toHaveCount(0);
      await expect(
        activeList.getByRole("button", { name: /^Revoke$/ }),
      ).toHaveCount(0);
      const appsList = screen.getByRole("list", {
        name: "Authorized applications",
      });
      await expect(
        appsList.getByRole("button", { name: /^Revoke access$/ }),
      ).toHaveCount(0);
    });

    test(`Connected accounts: names each provider in its action at ${width} CSS px`, async ({
      app,
      browser,
      screen,
    }) => {
      await intercept(browser, app.baseUrl, CONNECTIONS_FIXTURE);
      await browser.setViewport({ width, height: 1000 });
      await app.open("/account/connections");

      for (const name of [
        "Disconnect GitHub",
        "Disconnect Google",
        "Disconnect Apple",
      ]) {
        await expect(screen.getByRole("button", { name })).toBeVisible();
      }
      await expect(
        screen.getByRole("button", { name: /^Disconnect$/ }),
      ).toHaveCount(0);
    });
  }

  test("Connected accounts: focuses each action without activating it", async ({
    app,
    browser,
    screen,
  }) => {
    await intercept(browser, app.baseUrl, TWO_PROVIDERS_FIXTURE);
    await browser.setViewport({ width: 1280, height: 1000 });
    await app.open("/account/connections");

    for (const name of [
      "Disconnect GitHub",
      "Disconnect Google",
      "Connect Apple",
    ]) {
      const action = screen.getByRole("button", { name });
      await action.focus();
      await expect(action).toBeFocused();
    }
    await expect(
      screen.getByRole("button", { name: /^Disconnect$/ }),
    ).toHaveCount(0);
    await expect(screen.getByRole("button", { name: /^Connect$/ })).toHaveCount(
      0,
    );
    await expect(screen.getByRole("alertdialog")).toHaveCount(0);
  });
});
