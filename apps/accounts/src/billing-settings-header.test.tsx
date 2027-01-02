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
import {
  ACCOUNT_ID,
  ADMIN,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

/**
 * The billing Settings header describes only the actions available to the
 * caller's role, in every supported language.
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

const roles = [
  {
    name: "viewer",
    userId: VIEWER,
    descriptionKey: "settings.description.viewer",
    saveButtons: 0,
    readOnlyNotices: 3,
    canDelete: false,
  },
  {
    name: "admin",
    userId: ADMIN,
    descriptionKey: "settings.description.admin",
    saveButtons: 3,
    readOnlyNotices: 0,
    canDelete: false,
  },
  {
    name: "owner",
    userId: OWNER,
    descriptionKey: "settings.description.owner",
    saveButtons: 3,
    readOnlyNotices: 0,
    canDelete: true,
  },
] as const;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("billing settings header", () => {
  test.each(languages)(
    "describes only the actions available to each role (%s)",
    async (lang) => {
      const messages = catalogs[lang]!;
      for (const role of roles) {
        window.localStorage.setItem(
          "delino.language.selection",
          JSON.stringify({ lang, generation: 1 }),
        );
        const api = createFakeApi();
        api.userId = role.userId;
        api.accountPreferences = {
          ...api.accountPreferences,
          language: lang,
        };
        const account = api.accounts.get(ACCOUNT_ID)!;
        account.autoTopUp = {
          ...account.autoTopUp,
          enabled: true,
          thresholdUsdMicros: 10_000_000n,
          amountUsdMicros: 50_000_000n,
          monthlyCapUsdMicros: 200_000_000n,
        };
        account.alertThreshold = 20_000_000n;

        await renderAppWithI18n(`/billing/${ACCOUNT_ID}/settings`, { api });
        const heading = await screen.findByRole("heading", {
          level: 1,
          name: messages["billingAccount.tab.settings"],
        });
        await screen.findByRole("textbox", {
          name: messages["autoTopUp.threshold"],
        });
        await screen.findByRole("textbox", {
          name: messages["alert.threshold"],
        });

        const header = heading.closest("header")!;
        const description = within(header).getByText(
          messages[role.descriptionKey]!,
        );
        expect(description.classList.contains("dui-page-description")).toBe(
          true,
        );
        const save = messages["common.save"];
        expect(screen.queryByRole("button", { name: save })).toBeNull();
        const saveButtons = [
          "settings.name.title",
          "autoTopUp.title",
          "alert.title",
        ].flatMap((title) =>
          screen.queryAllByRole("button", {
            name: `${save} ${messages[title]}`,
          }),
        );
        expect(saveButtons).toHaveLength(role.saveButtons);
        expect(
          screen.queryAllByText(messages["settings.readOnly"]),
        ).toHaveLength(role.readOnlyNotices);
        const deleteSection = screen.queryByRole("region", {
          name: messages["deleteAccount.title"],
        });
        if (role.canDelete) {
          expect(deleteSection).not.toBeNull();
        } else {
          expect(deleteSection).toBeNull();
        }

        cleanup();
      }
    },
  );
});
