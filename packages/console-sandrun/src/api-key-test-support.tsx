// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, render, screen } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

/** A personal API key of the signed-in user in the `acme` organization. */
export function personalKey(
  apiKeyId: string,
  name: string,
  displayPrefix: string,
  expiresAtMs?: number,
) {
  return {
    apiKeyId,
    name,
    displayPrefix,
    state: ApiKeyState.ACTIVE,
    organizationId: MOCK_IDS.acme,
    userId: MOCK_USER,
    createdAt: timestampFromMs(Date.now() - 60_000),
    expiresAt:
      expiresAtMs === undefined ? undefined : timestampFromMs(expiresAtMs),
  };
}

/** Renders the API keys page against a mock that holds the given keys. */
export async function renderApiKeys(
  apiKeyFixtures: ReturnType<typeof personalKey>[],
) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/api-keys`);
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={createMockTransport({ apiKeyFixtures })}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
  await screen.findByRole("list", { name: "Personal API keys" });
  return queryClient;
}

/** Cleans up after a test that used `renderApiKeys`. */
export async function cleanupApiKeys(queryClient: QueryClient | undefined) {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
}

export async function wait(ms: number) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}
