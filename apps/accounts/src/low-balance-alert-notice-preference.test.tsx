// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { cleanup, screen, within } from "@testing-library/react";
import registry from "../i18n/locales.json";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

/**
 * A low-balance email reaches an owner or admin only while that person keeps
 * the Billing and account notices switch on. The low-balance alert description
 * on billing Settings names the switch that Preferences shows for the opted-out
 * owner, in every language.
 */

const catalogs: Record<string, Record<string, string>> = {
  en,
  ko,
  ja,
  "zh-Hans": zhHans,
  es,
  fr,
  de,
  "pt-BR": ptBR,
};

const languages = registry.locales.map(({ lang }) => lang);

beforeEach(() => {
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("low-balance alert notice preference", () => {
  test.each(languages)(
    "billing Settings names the personal notices switch that Preferences shows off (%s)",
    async (lang) => {
      const messages = catalogs[lang]!;
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang, generation: 1 }),
      );
      const api = createFakeApi();
      api.userId = OWNER;
      api.accountPreferences = {
        ...api.accountPreferences,
        language: lang,
        billingAndAccountNoticesEnabled: false,
      };
      const account = api.accounts.get(ACCOUNT_ID)!;
      account.autoTopUp.enabled = false;
      account.alertThreshold = 10_000_000n;

      await renderAppWithI18n("/account/preferences", { api });
      const noticesSwitch = await screen.findByRole("switch", {
        name: messages["account.preferences.billingNoticesLabel"],
      });
      expect(noticesSwitch.getAttribute("aria-checked")).toBe("false");
      expect(
        await screen.findByText(
          messages["account.preferences.billingNoticesDescription"],
        ),
      ).toBeTruthy();

      cleanup();

      await renderAppWithI18n(`/billing/${ACCOUNT_ID}/settings`, { api });
      const alertHeading = await screen.findByRole("heading", {
        name: messages["alert.title"],
        level: 2,
      });
      const alertDescription = await within(
        alertHeading.closest("section")!,
      ).findByText(messages["alert.description"]);
      // The settings description names the same personal switch that
      // Preferences shows turned off for this owner.
      expect(alertDescription.textContent).toContain(
        messages["account.preferences.billingNoticesLabel"],
      );
      expect(alertDescription.textContent).toContain(
        messages["account.preferences.title"],
      );
    },
  );
});
