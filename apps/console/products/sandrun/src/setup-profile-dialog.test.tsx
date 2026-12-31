// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { GitHubInstallationState } from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { setupWithGitHubInstallations } from "../e2e/setup-guidance-fixture.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

/**
 * The setup action of the empty Runner profiles page. It lives in its own file
 * because console.test.tsx is at the size at which the repository requires
 * Git LFS for a file.
 */

const acmePath = `/orgs/${MOCK_IDS.acme}`;
const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

function renderProfiles(transport: Transport) {
  window.history.replaceState(null, "", `${acmePath}/profiles`);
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
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

describe("empty Runner profiles setup action", () => {
  test("opens the profile creation dialog with an active installation on a later page", async () => {
    renderProfiles(
      setupWithGitHubInstallations(createMockTransport(), {
        continuation: GitHubInstallationState.ACTIVE,
      }),
    );

    await click(
      await screen.findByRole("button", {
        name: "Create a runner profile",
      }),
    );

    expect(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    ).toBeTruthy();
  });

  test("keeps the setup link and header action when GitHub is absent", async () => {
    renderProfiles(setupWithGitHubInstallations(createMockTransport()));

    const setupLink = await screen.findByRole("link", {
      name: "Connect GitHub for Actions",
    });
    expect(setupLink.getAttribute("href")).toBe(`${acmePath}/integrations`);
    await click(
      await screen.findByRole("button", { name: "Create runner profile" }),
    );
    expect(
      await screen.findByRole("dialog", { name: "Create a runner profile" }),
    ).toBeTruthy();
  });
});
