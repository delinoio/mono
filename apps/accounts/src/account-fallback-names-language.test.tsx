// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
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

beforeEach(() => {
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

function renderAccountPage(lang: Language, path: string) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const pathname = new URL(String(input)).pathname;
    const json = (body: unknown) =>
      new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    switch (pathname) {
      case "/api/my-account":
        return json({ hasPassword: true, identities: {} });
      case "/api/my-account/mfa-verifications":
        return json([
          {
            id: "passkey-named",
            type: "WebAuthn",
            name: "Sample Passkey",
            createdAt: "2026-01-14T00:00:00Z",
          },
          {
            id: "passkey-unnamed",
            type: "WebAuthn",
            createdAt: "2026-01-15T00:00:00Z",
          },
        ]);
      case "/api/my-account/mfa-settings":
        return json({ skipMfaOnSignIn: false, enabled: true, required: false });
      case "/api/my-account/sessions":
        return json({ sessions: [] });
      case "/api/my-account/grants":
        return json({
          grants: [
            {
              id: "grant-named",
              application: { id: "app-named", name: "Sample Viewer" },
              payload: {
                jti: "grant-named",
                openid: { scope: "openid profile" },
              },
            },
            {
              id: "grant-unnamed",
              payload: {
                jti: "grant-unnamed",
                openid: { scope: "openid" },
              },
            },
          ],
        });
      default:
        return new Response(null, { status: 404 });
    }
  });
  const api = createFakeApi();
  api.accountPreferences = { ...api.accountPreferences, language: lang };
  renderApp(path, {
    api,
    logtoAccount: createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    ),
    i18n: { lang, messages: catalogs[lang] },
  });
}

test.each(languages)(
  "Sessions: localizes generic authorized application names and keeps named applications in %s",
  async (lang) => {
    const catalog = catalogs[lang];
    renderAccountPage(lang, "/account/sessions");

    const list = await screen.findByRole("list", {
      name: catalog["account.sessions.appsList"],
    });
    expect(within(list).getByText("Sample Viewer")).toBeTruthy();
    expect(
      within(list).getByText(catalog["account.sessions.fallbackAppName"]),
    ).toBeTruthy();
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
  },
);

test.each(languages)(
  "Security: localizes generic passkey names and keeps named passkeys in %s",
  async (lang) => {
    const catalog = catalogs[lang];
    renderAccountPage(lang, "/account/security");

    const list = await screen.findByRole("list", {
      name: catalog["account.security.passkeys.list"],
    });
    expect(within(list).getByText("Sample Passkey")).toBeTruthy();
    expect(
      within(list).getByText(catalog["account.security.passkeys.fallbackName"]),
    ).toBeTruthy();
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
  },
);
