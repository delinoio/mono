// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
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
import type { I18n } from "delino-i18n/react";
import { toast } from "delino-ui/toast";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import {
  I18nProvider,
  loadInitialLanguage,
  type MessageKey,
  useI18n,
} from "./i18n.ts";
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

function I18nProbe({
  onState,
}: {
  onState: (state: I18n<MessageKey>) => void;
}) {
  onState(useI18n());
  return null;
}

beforeEach(() => {
  toast.dismiss();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  window.localStorage.clear();
});

async function settle(ms = 40) {
  await act(
    () =>
      // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
      new Promise<void>((resolve) => setTimeout(resolve, ms)),
  );
}

describe("the dev session limit after a language switch", () => {
  test("submits the German value of an English invalid draft", async () => {
    const mock = createMockTransport();
    const client = createClient(OrganizationService, mock);
    await client.updateOrganizationSettings({
      organizationId: GLOBEX,
      settings: { maxDevSessionsPerUser: 50 },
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
          const request = args[3] as {
            organizationId: string;
            settings?: { maxDevSessionsPerUser?: number };
            updateMask?: { paths: string[] };
          };
          updates.push({
            organizationId: request.organizationId,
            settings:
              request.settings === undefined
                ? undefined
                : {
                    maxDevSessionsPerUser:
                      request.settings.maxDevSessionsPerUser,
                  },
            paths: request.updateMask?.paths,
          });
          throw new ConnectError("Settings save failed", Code.Unavailable);
        }
        return mock.unary(method, ...args);
      },
    };
    const initial = await loadInitialLanguage(["en-US"]);
    let i18n: I18n<MessageKey> | undefined;
    window.history.replaceState(null, "", `/orgs/${GLOBEX}/settings`);
    render(
      <AuthContextProvider value={auth}>
        <I18nProvider initial={initial}>
          <I18nProbe onState={(state) => (i18n = state)} />
          <Console
            config={{
              apiOrigin: "https://api.test",
              authMode: AuthMode.Mock,
              logto: undefined,
            }}
            transport={transport}
            queryClient={
              new QueryClient({
                defaultOptions: {
                  queries: { retry: false },
                  mutations: { retry: false },
                },
              })
            }
          />
        </I18nProvider>
      </AuthContextProvider>,
    );
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    expect(input.value).toBe("50");
    const englishSave = screen.getByRole<HTMLButtonElement>("button", {
      name: "Save limit",
    });
    await act(async () => {
      fireEvent.input(input, { target: { value: "33" } });
    });
    await act(async () => {
      fireEvent.blur(input);
    });
    expect(input.value).toBe("33");
    await act(async () => {
      fireEvent.input(input, { target: { value: "1,00" } });
    });
    await act(async () => {
      fireEvent.blur(input);
    });
    expect(input.value).toBe("1,00");
    await act(async () => {
      fireEvent.click(englishSave);
    });
    await settle();
    expect(updates).toEqual([]);
    expect(
      screen.getByText(
        "Enter a whole number from 1 to 2,147,483,647, or clear the field for no limit.",
      ),
    ).toBeTruthy();
    expect(input.getAttribute("aria-invalid")).toBe("true");

    await act(async () => {
      await i18n!.setLanguage("de");
    });
    await settle();
    const germanInput = screen.getByRole<HTMLInputElement>("textbox", {
      name: "Limit pro Nutzer",
    });
    expect(germanInput.value).toBe("1,00");
    expect(germanInput.getAttribute("aria-invalid")).not.toBe("true");
    const germanSave = screen.getByRole<HTMLButtonElement>("button", {
      name: "Limit speichern",
    });
    await act(async () => {
      fireEvent.click(germanSave);
    });
    await settle();
    const expected = {
      organizationId: GLOBEX,
      settings: { maxDevSessionsPerUser: 1 },
      paths: ["max_dev_sessions_per_user"],
    };
    expect(updates).toEqual([expected]);

    await act(async () => {
      fireEvent.input(germanInput, { target: { value: "11" } });
    });
    await act(async () => {
      fireEvent.blur(germanInput);
    });
    await act(async () => {
      fireEvent.input(germanInput, { target: { value: "1,00" } });
    });
    await act(async () => {
      fireEvent.click(germanSave);
    });
    await settle();
    expect(updates).toEqual([expected, expected]);
  });
});
