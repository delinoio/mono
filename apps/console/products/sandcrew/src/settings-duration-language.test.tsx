// SPDX-License-Identifier: Apache-2.0
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import source from "../i18n/messages/en.json";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function selectLanguage(label: string, language: string) {
  await click(screen.getByRole("combobox", { name: label }));
  await click(await screen.findByRole("option", { name: language }));
}

/** Types a whole draft into a field and leaves it. */
async function enter(field: HTMLInputElement, value: string) {
  await act(async () => field.focus());
  await act(async () => {
    fireEvent.input(field, { target: { value } });
  });
  await act(async () => field.blur());
}

function renderSettings() {
  window.history.replaceState(
    null,
    "",
    `/orgs/${MOCK_IDS.acme}/settings/organization`,
  );
  const base = createMockTransport({ agentStepMs: 5 });
  const delays: (bigint | undefined)[] = [];
  const update = OrganizationService.method.updateOrganizationSettings;
  render(
    <AuthContextProvider value={auth}>
      <I18nProvider initial={{ lang: "en", messages: source }}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={{
            ...base,
            unary(method, ...args) {
              if (method.name === update.name) {
                const input = args[3] as {
                  settings?: { pauseDelay?: { seconds?: bigint } };
                };
                delays.push(input.settings?.pauseDelay?.seconds);
              }
              return base.unary(method, ...args);
            },
          }}
          queryClient={
            new QueryClient({
              defaultOptions: { queries: { retry: false } },
            })
          }
        />
      </I18nProvider>
    </AuthContextProvider>,
  );
  return delays;
}

describe("organization settings durations", () => {
  test("reads a delay in the language selected on the open page", async () => {
    const delays = renderSettings();
    await screen.findByRole("textbox", { name: "Pause delay in minutes" });

    await selectLanguage("Language", "Deutsch");
    const delay = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Zeit bis zur Pause in Minuten",
    });
    // German writes a period between digit groups: "1.200" is 1200, not 1.
    for (const typed of ["1.200", "1200"]) {
      await enter(delay, typed);
      expect(delay.value).toBe("1.200");
    }
    await click(
      screen.getByRole("button", { name: "Einstellungen speichern" }),
    );
    expect(delays).toEqual([72_000n]);
    await waitFor(() => expect(delay).toHaveProperty("disabled", false));

    await selectLanguage("Sprache", "English");
    const english = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    await waitFor(() => expect(english.value).toBe("1,200"));
    await enter(english, "1,300");
    expect(english.value).toBe("1,300");
  });

  test("revalidates an invalid pause delay when the language changes", async () => {
    const delays = renderSettings();
    const english = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Pause delay in minutes",
    });
    const error = "Enter a whole number of minutes from 1 to 1,440.";
    await enter(english, "1.200");
    expect(english.value).toBe("1.200");
    expect(english.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByText(error)).toBeTruthy();

    await selectLanguage("Language", "Deutsch");
    const german = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Zeit bis zur Pause in Minuten",
    });
    expect(german.value).toBe("1.200");
    await act(async () => german.focus());
    await act(async () => german.blur());
    expect(german.getAttribute("aria-invalid")).toBeNull();
    expect(
      screen.queryByText(
        "Geben Sie eine ganze Zahl von Minuten zwischen 1 und 1.440 ein.",
      ),
    ).toBeNull();

    await click(
      screen.getByRole("button", { name: "Einstellungen speichern" }),
    );
    expect(delays).toEqual([72_000n]);
  });
});
