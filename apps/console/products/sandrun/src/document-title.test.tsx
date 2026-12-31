// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import korean from "../i18n/messages/ko.json";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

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

const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  document.documentElement.lang = "en";
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

function renderAt(
  path: string,
  language?: { lang: string; messages: typeof korean },
) {
  window.history.replaceState(null, "", path);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
  const content = (
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        mount={{
          organizationPath: "/orgs/studio",
          organizationId: MOCK_IDS.acme,
        }}
        transport={createMockTransport()}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  );
  render(
    language === undefined ? (
      content
    ) : (
      <I18nProvider initial={language}>{content}</I18nProvider>
    ),
  );
}

test("sets the document title to the active section and product", async () => {
  document.title = "Delino Console";
  renderAt("/orgs/studio/sandrun/requests");
  await screen.findByRole("heading", { level: 1, name: "Requests" });
  expect(document.title).toBe("Requests · SandRun");

  fireEvent.click(screen.getByRole("link", { name: "Runners" }));
  await screen.findByRole("heading", { level: 1, name: "Runners" });
  await waitFor(() => expect(document.title).toBe("Runners · SandRun"));
});

test("localizes the document title", async () => {
  document.title = "Delino Console";
  renderAt("/orgs/studio/sandrun/requests", {
    lang: "ko",
    messages: korean,
  });
  await screen.findByRole("heading", {
    level: 1,
    name: korean["requests.title"],
  });
  expect(document.title).toBe(`${korean["requests.title"]} · SandRun`);
});
