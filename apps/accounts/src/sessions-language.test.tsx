// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { createLogtoAccountClient } from "./logto-account.tsx";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

type Language = "en" | "ko" | "ja" | "zh-Hans" | "es" | "fr" | "de" | "pt-BR";

const languages: readonly Language[] = [
  "en",
  "ko",
  "ja",
  "zh-Hans",
  "es",
  "fr",
  "de",
  "pt-BR",
];

const catalogs: Record<Language, Record<string, string>> = {
  en,
  ko,
  ja,
  "zh-Hans": zhHans,
  es,
  fr,
  de,
  "pt-BR": ptBR,
};

const desktopChrome = (platform: string, override = "") =>
  `Mozilla/5.0 (${platform}) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36${override ? ` ${override}` : ""}`;
const androidChrome = (override = "") =>
  `Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36${override ? ` ${override}` : ""}`;

const sessions = [
  {
    uid: "unknown-mobile",
    userAgent: "Dalvik/2.1.0 (Linux; U; Android 14)",
  },
  {
    uid: "unknown-desktop",
    userAgent: "Mozilla/5.0 (X11; Linux x86_64)",
  },
  {
    uid: "chrome-linux",
    userAgent: desktopChrome("X11; Linux x86_64"),
  },
  {
    uid: "opera-linux",
    userAgent: desktopChrome("X11; Linux x86_64", "OPR/114.0.0.0"),
  },
  {
    uid: "edge-linux",
    userAgent: desktopChrome("X11; Linux x86_64", "Edg/131.0.0.0"),
  },
  {
    uid: "chrome-windows",
    userAgent: desktopChrome("Windows NT 10.0; Win64; x64"),
  },
  {
    uid: "opera-windows",
    userAgent: desktopChrome("Windows NT 10.0; Win64; x64", "OPR/114.0.0.0"),
  },
  {
    uid: "edge-windows",
    userAgent: desktopChrome("Windows NT 10.0; Win64; x64", "Edg/131.0.0.0"),
  },
  {
    uid: "chrome-macos",
    userAgent: desktopChrome("Macintosh; Intel Mac OS X 10_15_7"),
  },
  {
    uid: "opera-macos",
    userAgent: desktopChrome(
      "Macintosh; Intel Mac OS X 10_15_7",
      "OPR/114.0.0.0",
    ),
  },
  {
    uid: "edge-macos",
    userAgent: desktopChrome(
      "Macintosh; Intel Mac OS X 10_15_7",
      "Edg/131.0.0.0",
    ),
  },
  {
    uid: "chrome-android",
    userAgent: androidChrome(),
  },
  {
    uid: "opera-android",
    userAgent: androidChrome("OPR/85.0.0.0"),
  },
  {
    uid: "edge-android",
    userAgent: androidChrome("EdgA/131.0.0.0"),
  },
  {
    uid: "firefox-windows",
    userAgent:
      "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:131.0) Gecko/20100101 Firefox/131.0",
  },
  {
    uid: "opera-mini-android",
    userAgent:
      "Opera/9.80 (Android 14; Opera Mini/78.0/123.456; U; en) Presto/2.12.423 Version/12.16",
  },
];

beforeEach(() => {
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test.each(languages)(
  "Sessions: localizes generated device labels in %s",
  async (lang) => {
    const catalog = catalogs[lang];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account/sessions")) {
        return new Response(
          JSON.stringify({
            sessions: sessions.map(({ uid, userAgent }) => ({
              payload: { uid },
              lastSubmission: { signInContext: { userAgent } },
            })),
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/grants")) {
        return new Response(
          JSON.stringify({
            grants: [
              {
                id: "grant-cli",
                application: { id: "app-cli", name: "Delino CLI" },
                payload: {
                  jti: "grant-cli",
                  openid: { scope: "openid profile" },
                },
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(null, { status: 404 });
    });

    const api = createFakeApi();
    api.accountPreferences = { ...api.accountPreferences, language: lang };
    renderApp("/account/sessions", {
      api,
      logtoAccount: createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      ),
      i18n: { lang, messages: catalog },
    });

    expect(
      await screen.findByRole("heading", {
        name: catalog["account.sessions.title"],
      }),
    ).toBeTruthy();
    expect(await screen.findByText("Delino CLI")).toBeTruthy();
    const list = await screen.findByRole("list", {
      name: catalog["account.sessions.activeList"],
    });
    const on = (browser: string, os: string) =>
      catalog["account.sessions.deviceOn"]
        .replace("{browser}", browser)
        .replace("{os}", os);
    const labels = [
      on(catalog["account.sessions.mobileBrowser"], "Android"),
      on(catalog["account.sessions.webBrowser"], "Linux"),
      on("Chrome", "Linux"),
      on("Opera", "Linux"),
      on("Edge", "Linux"),
      on("Chrome", "Windows"),
      on("Opera", "Windows"),
      on("Edge", "Windows"),
      on("Chrome", "macOS"),
      on("Opera", "macOS"),
      on("Edge", "macOS"),
      on("Chrome", "Android"),
      on("Opera", "Android"),
      on("Edge", "Android"),
      on("Firefox", "Windows"),
      on("Opera Mini", "Android"),
    ];
    expect(within(list).getAllByRole("listitem")).toHaveLength(labels.length);
    for (const label of labels) {
      expect(within(list).getByText(label)).toBeTruthy();
    }

    const signOutButtons = labels.map((label) =>
      within(list).getByRole("button", {
        name: `${catalog["account.sessions.signOut"]} ${label}`,
      }),
    );
    expect(
      within(list).queryByRole("button", {
        name: catalog["account.sessions.signOut"],
      }),
    ).toBeNull();
    fireEvent.click(signOutButtons[signOutButtons.length - 1]!);
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain(
      catalog["account.sessions.revokeTitle"].replace(
        "{device}",
        labels[labels.length - 1],
      ),
    );
  },
);
