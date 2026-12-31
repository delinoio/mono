// SPDX-License-Identifier: Apache-2.0
import { createClient, type Transport } from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const GLOBEX = MOCK_IDS.globex;
const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOut: async () => {},
  signOutFailed: false,
  getAccessToken: async () => "token",
};

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe("dev session limit grouping", () => {
  test.each([
    ["en", "1.0 0", "Limit per user", "Save limit"],
    ["de", "1,0 0", "Limit pro Nutzer", "Limit speichern"],
    ["fr", "1,0 0", "Limite par utilisateur", "Enregistrer la limite"],
  ])(
    "keeps the %s draft %s visible with a field error and sends no update",
    async (lang, draft, label, saveLabel) => {
      const documentLang = document.documentElement.lang;
      // loadInitialLanguage sets the document language. Later tests expect
      // the default one.
      try {
        // The selected language is a runtime value, so load its catalog
        // dynamically.
        const messages = (await import(`../i18n/messages/${lang}.json`))
          .default as Record<string, string>;
        const max = new Intl.NumberFormat(lang).format(2_147_483_647);
        const mock = createMockTransport();
        const client = createClient(OrganizationService, mock);
        await client.updateOrganizationSettings({
          organizationId: GLOBEX,
          settings: {},
          updateMask: { paths: ["max_dev_sessions_per_user"] },
        });
        const updates: unknown[] = [];
        const transport: Transport = {
          ...mock,
          async unary(method, ...args) {
            if (
              method.name ===
              OrganizationService.method.updateOrganizationSettings.name
            ) {
              updates.push(args[3]);
            }
            return mock.unary(method, ...args);
          },
        };
        const queryClient = new QueryClient({
          defaultOptions: {
            queries: { retry: false },
            mutations: { retry: false },
          },
        });
        const initial = await loadInitialLanguage([lang]);
        window.history.replaceState(null, "", `/orgs/${GLOBEX}/settings`);
        render(
          <AuthContextProvider value={auth}>
            <I18nProvider initial={initial}>
              <Console
                config={{
                  apiOrigin: "https://api.test",
                  authMode: AuthMode.Mock,
                  logto: undefined,
                }}
                transport={transport}
                queryClient={queryClient}
              />
            </I18nProvider>
          </AuthContextProvider>,
        );
        const input = await screen.findByRole<HTMLInputElement>("textbox", {
          name: label,
        });
        const save = screen.getByRole<HTMLButtonElement>("button", {
          name: saveLabel,
        });
        await act(async () => {
          fireEvent.input(input, { target: { value: draft } });
        });
        expect(save.disabled).toBe(false);
        await act(async () => fireEvent.keyDown(input, { key: "Enter" }));
        expect(input.value).toBe(draft);
        await act(async () => fireEvent.blur(input));
        expect(input.value).toBe(draft);
        await act(async () => fireEvent.submit(input.form!));
        const expectedError = messages[
          "settings.devSessionLimit.invalid"
        ]!.replace("{max}", max).replace(/\s+/g, " ");
        expect(screen.getByText(expectedError)).toBeTruthy();
        expect(input.getAttribute("aria-invalid")).toBe("true");
        expect(updates).toHaveLength(0);
      } finally {
        document.documentElement.lang = documentLang;
      }
    },
  );
});
