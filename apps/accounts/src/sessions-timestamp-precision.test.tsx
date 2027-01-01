// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import en from "../i18n/messages/en.json";
import { createLogtoAccountClient } from "./logto-account.tsx";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const CHROME_ANDROID_UA =
  "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36";

const SESSIONS = [
  ["android-morning", "2026-02-03T01:15:00Z"],
  ["android-afternoon", "2026-02-03T13:15:00Z"],
  ["android-next-day", "2026-02-04T01:15:00Z"],
] as const;

const NOTES = [
  ["grant-notes-1", "2026-02-03T01:15:00Z"],
  ["grant-notes-2", "2026-02-03T01:26:00Z"],
] as const;

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

test("shows distinct local times for same-day session and authorized application rows", async () => {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url.endsWith("/api/my-account/sessions")) {
      return new Response(
        JSON.stringify({
          sessions: SESSIONS.map(([uid, activeAt]) => ({
            payload: { uid, loginTs: Date.parse(activeAt) / 1000 },
            lastSubmission: {
              signInContext: {
                userAgent: CHROME_ANDROID_UA,
                city: "Seoul",
                country: "KR",
                ip: "203.0.113.10",
              },
            },
          })),
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    if (url.endsWith("/api/my-account/grants")) {
      return new Response(
        JSON.stringify({
          grants: NOTES.map(([id, authorizedAt]) => ({
            id,
            application: { id: `${id}-app`, name: "Notes" },
            payload: { openid: { scope: "openid profile" } },
            createdAt: authorizedAt,
          })),
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }
    return new Response(null, { status: 404 });
  });

  renderApp("/account/sessions", {
    api: createFakeApi(),
    logtoAccount: createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    ),
  });

  const sessionsList = await screen.findByRole("list", {
    name: en["account.sessions.activeList"],
  });
  const sessionRows = within(sessionsList).getAllByRole("listitem");
  expect(sessionRows).toHaveLength(3);
  expect(new Set(sessionRows.map((row) => row.textContent)).size).toBe(3);
  const sessionTimes = [...sessionsList.querySelectorAll("time")];
  expect(
    sessionTimes.map((time) => [
      time.getAttribute("dateTime"),
      time.textContent,
    ]),
  ).toEqual([
    ["2026-02-03T01:15:00.000Z", "Feb 3, 2026, 1:15 AM"],
    ["2026-02-03T13:15:00.000Z", "Feb 3, 2026, 1:15 PM"],
    ["2026-02-04T01:15:00.000Z", "Feb 4, 2026, 1:15 AM"],
  ]);
  for (const row of sessionRows) {
    expect(row.textContent).toContain("Chrome on Android");
    expect(row.textContent).toContain(
      "Seoul, KR · 203.0.113.10 · Last active ",
    );
  }

  const appsList = await screen.findByRole("list", {
    name: en["account.sessions.appsList"],
  });
  const appRows = within(appsList).getAllByRole("listitem");
  expect(appRows).toHaveLength(2);
  expect(new Set(appRows.map((row) => row.textContent)).size).toBe(2);
  const appTimes = [...appsList.querySelectorAll("time")];
  expect(
    appTimes.map((time) => [time.getAttribute("dateTime"), time.textContent]),
  ).toEqual([
    ["2026-02-03T01:15:00Z", "Feb 3, 2026, 1:15 AM"],
    ["2026-02-03T01:26:00Z", "Feb 3, 2026, 1:26 AM"],
  ]);
  for (const row of appRows) {
    expect(row.textContent).toContain("Notes");
    expect(row.textContent).toContain("openid profile · Authorized ");
  }
});
