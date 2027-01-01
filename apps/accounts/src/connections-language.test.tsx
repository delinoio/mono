// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import ko from "../i18n/messages/ko.json";
import { createLogtoAccountClient } from "./logto-account.tsx";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp } from "./testing/render.tsx";

const languages = ["en", "ko", "de"] as const;

const catalogs = { de, en, ko };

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
  "Connected accounts: shows available identity details without repeating the connected status in %s",
  async (lang) => {
    const catalog = catalogs[lang];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/api/my-account")) {
        return new Response(
          JSON.stringify({
            identities: {
              github: { details: { name: "sampleName" } },
              google: { details: { username: "sampleGoogle" } },
              empty: {},
              custom: { details: { username: "sampleCustom" } },
            },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/mfa-verifications")) {
        return new Response(JSON.stringify([]), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(null, { status: 404 });
    });

    const api = createFakeApi();
    api.accountPreferences = { ...api.accountPreferences, language: lang };
    renderApp("/account/connections", {
      api,
      logtoAccount: createLogtoAccountClient(
        "https://auth.delino.test",
        async () => "account-token",
      ),
      i18n: { lang, messages: catalog },
    });

    expect(
      await screen.findByRole("heading", {
        name: catalog["account.connections.title"],
      }),
    ).toBeTruthy();
    const list = await screen.findByRole("list", {
      name: catalog["account.connections.providersList"],
    });
    const connected = catalog["account.connections.connected"];
    const row = (name: string) => {
      const item = within(list).getByText(name).closest("li");
      if (!item) throw new Error(`missing row for ${name}`);
      return item;
    };

    for (const [name, identity] of [
      ["GitHub", "sampleName"],
      ["Google", "sampleGoogle"],
      ["Custom", "sampleCustom"],
    ] as const) {
      const item = row(name);
      expect(within(item).getByText(identity)).toBeTruthy();
      expect(within(item).getAllByText(connected)).toHaveLength(1);
    }

    const empty = row("Empty");
    expect(within(empty).getAllByText(connected)).toHaveLength(1);
    expect(
      within(row("Apple")).getByText(
        catalog["account.connections.notConnected"],
      ),
    ).toBeTruthy();
  },
);
