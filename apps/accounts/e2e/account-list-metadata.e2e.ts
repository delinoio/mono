// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { GetPreferencesResponseSchema } from "@delino/accounts-protos/v1/account_pb";
import { type Browser, describe, test } from "@e2e-dev/web";
import { expect } from "e2e";
import {
  API_ORIGIN,
  LOGTO_ENDPOINT,
  seedFixtureSession,
} from "./fixture-session.ts";

// A full 39-character documentation IPv6 address.
const IPV6_ADDRESS = "2001:0db8:85a3:0000:0000:8a2e:0370:7334";
const LONG_SCOPE = `scope_${"s".repeat(74)}`;
const CONNECTED_USERNAME = `connected-username-${"u".repeat(19)}`;
const CONNECTED_EMAIL = `${"u".repeat(50)}@example.test`;
const ANDROID_USER_AGENT =
  "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36";

async function intercept(browser: Browser, appOrigin: string) {
  await seedFixtureSession(browser, appOrigin, { accountToken: true });
  const responses: Record<string, Uint8Array> = {
    GetPreferences: toBinary(
      GetPreferencesResponseSchema,
      create(GetPreferencesResponseSchema, { preferences: {} }),
    ),
  };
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
    const method = new URL(route.request.url).pathname.split("/").pop() ?? "";
    await route.fulfill({
      contentType: "application/proto",
      headers,
      body: responses[method] ?? new Uint8Array(),
    });
  });
  await browser.route(`${LOGTO_ENDPOINT}/api/my-account**`, async (route) => {
    const headers = {
      "access-control-allow-origin": "*",
      "access-control-allow-methods": "GET, DELETE, OPTIONS",
      "access-control-allow-headers": "*",
    };
    if (route.request.method === "OPTIONS") {
      await route.fulfill({ status: 204, headers });
      return;
    }
    const path = new URL(route.request.url).pathname;
    if (path === "/api/my-account/sessions") {
      await route.fulfill({
        headers,
        json: {
          sessions: [
            {
              payload: { uid: "android-session" },
              isCurrent: true,
              lastSubmission: {
                signInContext: {
                  ip: IPV6_ADDRESS,
                  userAgent: ANDROID_USER_AGENT,
                },
              },
            },
          ],
        },
      });
      return;
    }
    if (path === "/api/my-account/grants") {
      await route.fulfill({
        headers,
        json: {
          grants: [
            {
              id: "grant-sandrun",
              application: { id: "app-sandrun", name: "SandRun" },
              payload: {
                jti: "grant-sandrun",
                openid: { scope: LONG_SCOPE },
              },
            },
          ],
        },
      });
      return;
    }
    if (path === "/api/my-account/mfa-verifications") {
      await route.fulfill({ headers, json: [] });
      return;
    }
    if (path === "/api/my-account") {
      await route.fulfill({
        headers,
        json: {
          hasPassword: true,
          identities: {
            github: {
              userId: "github-user-1",
              details: {
                rawData: { login: CONNECTED_USERNAME },
                email: CONNECTED_EMAIL,
              },
            },
          },
        },
      });
      return;
    }
    await route.fulfill({ status: 404, headers });
  });
}

async function expectMetadataInsideList(
  browser: Browser,
  listName: string,
  text: string,
) {
  const layout = await browser.evaluate(
    async ({ listName, text }) => {
      await document.fonts.ready;
      const list = [...document.querySelectorAll<HTMLElement>("ul.list")].find(
        (element) => element.getAttribute("aria-label") === listName,
      );
      if (!list) throw new Error(`Missing list ${listName}`);
      const metadata = [
        ...list.querySelectorAll<HTMLElement>(".list-main > .muted"),
      ].find((element) => element.textContent?.includes(text));
      if (!metadata) throw new Error(`Missing metadata ${text}`);
      const bounds = list.getBoundingClientRect();
      const metadataBounds = metadata.getBoundingClientRect();
      const range = document.createRange();
      range.selectNodeContents(metadata);
      const rects = Array.from(range.getClientRects(), (rect) => ({
        left: rect.left,
        right: rect.right,
      }));
      return {
        text: metadata.textContent,
        rectCount: rects.length,
        rectsInsideList: rects.every(
          (rect) =>
            rect.left >= bounds.left - 0.5 && rect.right <= bounds.right + 0.5,
        ),
        metadataInsideList:
          metadataBounds.left >= bounds.left - 0.5 &&
          metadataBounds.right <= bounds.right + 0.5,
        metadataClientWidth: metadata.clientWidth,
        metadataScrollWidth: metadata.scrollWidth,
        listScrolls: list.scrollWidth > list.clientWidth,
        pageScrolls:
          document.documentElement.scrollWidth >
          document.documentElement.clientWidth,
      };
    },
    { listName, text },
  );
  expect(layout.text).toContain(text);
  expect(layout.rectCount).toBeGreaterThan(0);
  expect(layout.metadataInsideList).toBe(true);
  expect(layout.rectsInsideList).toBe(true);
  expect(layout.metadataScrollWidth).toBeLessThanOrEqual(
    layout.metadataClientWidth + 1,
  );
  expect(layout.listScrolls).toBe(false);
  expect(layout.pageScrolls).toBe(false);
}

describe("account list metadata", () => {
  for (const width of [320, 390, 1280] as const) {
    test(`keeps session metadata inside narrow lists at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await intercept(browser, app.baseUrl);
      await browser.setViewport({ width, height: 900 });
      await app.open("/account/sessions");
      await expect(screen.getByRole("list", "Active sessions")).toBeVisible();
      await expect(
        screen.getByRole("list", "Authorized applications"),
      ).toBeVisible();

      await expectMetadataInsideList(browser, "Active sessions", IPV6_ADDRESS);
      await expectMetadataInsideList(
        browser,
        "Authorized applications",
        LONG_SCOPE,
      );
      await app.screenshot(`account-session-metadata-${width}px`);
    });

    test(`keeps connected account identity inside the list at ${width} px`, async ({
      app,
      browser,
      screen,
    }) => {
      await intercept(browser, app.baseUrl);
      await browser.setViewport({ width, height: 900 });
      await app.open("/account/connections");
      await expect(screen.getByRole("list", "Sign-in providers")).toBeVisible();

      await expectMetadataInsideList(
        browser,
        "Sign-in providers",
        CONNECTED_USERNAME,
      );
      await expectMetadataInsideList(
        browser,
        "Sign-in providers",
        CONNECTED_EMAIL,
      );
      await app.screenshot(`account-connection-metadata-${width}px`);
    });
  }
});
