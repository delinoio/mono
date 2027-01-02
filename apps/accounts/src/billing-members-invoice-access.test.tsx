// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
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
  addInvitations,
  createFakeApi,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";
import { renderAppWithI18n } from "./testing/render.tsx";

const MEMBERS_PATH = `/billing/${ACCOUNT_ID}/members`;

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

// Kept literal so that the test fails when the catalog still claims that every
// member can read invoices.
const descriptions: Record<string, string> = {
  en: "Owners, admins, and viewers with access to this billing account and its credit settings. Only owners and admins can view its invoices.",
  ko: "이 결제 계정 및 크레딧 설정에 접근할 수 있는 소유자, 관리자, 뷰어입니다. 청구서는 소유자와 관리자만 볼 수 있습니다.",
  ja: "この請求先アカウントとクレジット設定にアクセスできるオーナー、管理者、閲覧者です。請求書はオーナーと管理者のみが閲覧できます。",
  "zh-Hans":
    "有权访问此结算账户和额度设置的所有者、管理员和查看者。仅所有者和管理员可以查看发票。",
  es: "Propietarios, administradores y usuarios de solo lectura con acceso a esta cuenta de facturación y su configuración de crédito. Solo los propietarios y administradores pueden ver sus facturas.",
  fr: "Propriétaires, administrateurs et lecteurs ayant accès à ce compte de facturation et à ses paramètres de crédit. Seuls les propriétaires et les administrateurs peuvent consulter ses factures.",
  de: "Inhaber, Administratoren und Leseberechtigte mit Zugriff auf dieses Abrechnungskonto und seine Guthabeneinstellungen. Nur Inhaber und Administratoren können seine Rechnungen einsehen.",
  "pt-BR":
    "Proprietários, administradores e visualizadores com acesso a esta conta de faturamento e às configurações de crédito. Somente proprietários e administradores podem ver as faturas.",
};

const languages = registry.locales.map(({ lang }) => lang);

const callers = [
  { name: "viewer", userId: VIEWER, seesInvoices: false, manages: false },
  { name: "owner", userId: OWNER, seesInvoices: true, manages: true },
  { name: "admin", userId: ADMIN, seesInvoices: true, manages: true },
] as const;

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

describe("members invoice access description", () => {
  test("covers every registered language", () => {
    expect(Object.keys(catalogs).sort()).toEqual([...languages].sort());
    expect(Object.keys(descriptions).sort()).toEqual([...languages].sort());
  });

  test.each(languages)(
    "renders the invoice limits and role views in the selected language (%s)",
    async (lang) => {
      const messages = catalogs[lang]!;
      window.localStorage.setItem(
        "delino.language.selection",
        JSON.stringify({ lang, generation: 1 }),
      );

      for (const caller of callers) {
        const api = createFakeApi();
        api.userId = caller.userId;
        api.accountPreferences = {
          ...api.accountPreferences,
          language: lang,
        };
        // The seeded account has one pending invitation.
        addInvitations(api.accounts.get(ACCOUNT_ID)!, 1);

        await renderAppWithI18n(MEMBERS_PATH, { api });

        const heading = await screen.findByRole("heading", {
          name: messages["members.title"],
          level: 1,
        });
        const header = heading.closest("header");
        expect(header).not.toBeNull();
        expect(within(header!).getByText(descriptions[lang]!)).toBeTruthy();

        const members = await screen.findByRole("list", {
          name: messages["members.title"],
        });
        const rows = within(members).getAllByRole("listitem");
        expect(rows).toHaveLength(3);
        const rowOf = (name: string) => {
          const row = rows.find((item) => item.textContent?.includes(name));
          expect(row).toBeDefined();
          return row!;
        };
        expect(rowOf("Olivia Owner").textContent).toContain(
          messages["role.owner"],
        );
        expect(rowOf("Adam Admin").textContent).toContain(
          messages["role.admin"],
        );
        expect(rowOf("Vera Viewer").textContent).toContain(
          messages["role.viewer"],
        );

        const nav = screen.getByRole("navigation", {
          name: messages["nav.accountsNavigation"],
        });
        const invoicesLink = within(nav).queryByRole("link", {
          name: messages["billingAccount.tab.invoices"],
        });
        if (caller.seesInvoices) {
          expect(invoicesLink).toBeTruthy();
        } else {
          expect(invoicesLink).toBeNull();
        }

        const invitationsHeading = screen.queryByRole("heading", {
          name: messages["invitations.title"],
        });
        if (caller.manages) {
          expect(invitationsHeading).toBeTruthy();
          const invitations = await screen.findByRole("list", {
            name: messages["invitations.list"],
          });
          expect(within(invitations).getAllByRole("listitem")).toHaveLength(2);
        } else {
          expect(invitationsHeading).toBeNull();
        }

        cleanup();
      }
    },
  );
});
