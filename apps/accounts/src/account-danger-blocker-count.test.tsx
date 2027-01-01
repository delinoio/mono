// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, waitFor } from "@testing-library/react";
import registry from "../i18n/locales.json";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import es from "../i18n/messages/es.json";
import fr from "../i18n/messages/fr.json";
import ja from "../i18n/messages/ja.json";
import ko from "../i18n/messages/ko.json";
import ptBR from "../i18n/messages/pt-BR.json";
import zhHans from "../i18n/messages/zh-Hans.json";
import { addBillingAccounts, createFakeApi } from "./testing/fake-api.ts";
import { HEAVY_LIST_WAIT_MS } from "./testing/list-rows.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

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

const BLOCKER_COUNT = 1234;

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("account danger zone blocker count", () => {
  test.each(languages)(
    "formats the ownership blocker count in the selected language (%s)",
    async (lang) => {
      const messages = catalogs[lang]!;
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang, generation: 1 }),
      );
      const api = createFakeApi();
      api.accountPreferences = {
        ...api.accountPreferences,
        language: lang,
      };
      // The seeded account already belongs to the owner.
      addBillingAccounts(api, BLOCKER_COUNT - 1);

      await renderAppWithI18n("/account/danger", { api });

      const badge = await waitFor(
        () => {
          const element = document.querySelector<HTMLElement>(
            ".deletion-checklist .dui-badge",
          );
          if (element === null) {
            throw new Error("ownership blocker badge is missing");
          }
          return element;
        },
        { timeout: HEAVY_LIST_WAIT_MS },
      );
      const formattedCount = new Intl.NumberFormat(lang).format(BLOCKER_COUNT);
      const expected = messages[
        "account.danger.ownershipBlockerCountPlural"
      ]!.replace("{count}", formattedCount);
      expect(badge.textContent).toBe(expected);
      expect(document.querySelectorAll(".checklist-row-blocked")).toHaveLength(
        BLOCKER_COUNT,
      );
    },
  );
});
