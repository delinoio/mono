// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { createClient, type Transport } from "@connectrpc/connect";
import { GitHubInstallationState } from "@delino/sandrun-protos/v1/common_pb";
import {
  GitHubService,
  ListGitHubInstallationsResponseSchema,
} from "@delino/sandrun-protos/v1/github_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const config = {
  apiOrigin: "https://api.test",
  authMode: AuthMode.Mock,
  logto: undefined,
};

const queryClients = new Set<QueryClient>();

afterEach(async () => {
  cleanup();
  const clients = [...queryClients];
  queryClients.clear();
  for (const queryClient of clients) {
    await queryClient.cancelQueries();
    for (const mutation of queryClient.getMutationCache().getAll()) {
      mutation.destroy();
    }
    queryClient.clear();
  }
});

async function renderGitHubSummary(
  states: readonly GitHubInstallationState[],
  options?: { nextPageToken?: string },
) {
  const mock = createMockTransport();
  const { installations } = await createClient(
    GitHubService,
    mock,
  ).listGitHubInstallations({
    organizationId: MOCK_IDS.acme,
  });
  const base = installations[0]!;
  const mapped = states.map((state, index) => ({
    ...base,
    installationId: `0193a000-0000-7000-8000-00000000090${index + 1}`,
    githubAccountLogin: `org-${index + 1}`,
    state,
  }));
  const transport: Transport = {
    ...mock,
    unary: async (method, signal, timeoutMs, header, input, contextValues) => {
      if (method.name === "ListGitHubInstallations") {
        return {
          stream: false,
          service: GitHubService,
          method,
          header: new Headers(),
          trailer: new Headers(),
          message: create(ListGitHubInstallationsResponseSchema, {
            installations: mapped,
            nextPageToken: options?.nextPageToken ?? "",
          }),
        } as never;
      }
      return mock.unary(
        method,
        signal,
        timeoutMs,
        header,
        input,
        contextValues,
      );
    },
  };

  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/integrations`);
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
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  queryClients.add(queryClient);

  render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
  if (mapped.length > 0) {
    await screen.findByText(new RegExp(`${mapped[0]!.githubAccountLogin} ·`));
  } else {
    await screen.findByText("No GitHub organization is connected");
  }
  const region = screen.getByRole("region", { name: "Integration status" });
  return within(region).getByRole("button", { name: /^GitHub\b/ });
}

describe("integrations GitHub summary status", () => {
  test("marks an active installation as Connected", async () => {
    const card = await renderGitHubSummary([GitHubInstallationState.ACTIVE]);
    const badge = within(card).getByText("Connected");
    expect(badge.getAttribute("data-variant")).toBe("success");
    expect(within(card).getByText("1 installation")).toBeTruthy();
  });

  test("marks a suspended-only installation as Suspended instead of Connected", async () => {
    const card = await renderGitHubSummary([GitHubInstallationState.SUSPENDED]);
    const badge = within(card).getByText("Suspended");
    expect(badge.getAttribute("data-variant")).toBe("warning");
    expect(within(card).queryByText("Connected")).toBeNull();
    expect(within(card).getByText("1 installation")).toBeTruthy();
  });

  test("marks a deleted-only installation as Deleted instead of Connected", async () => {
    const card = await renderGitHubSummary([GitHubInstallationState.DELETED]);
    const badge = within(card).getByText("Deleted");
    expect(badge.getAttribute("data-variant")).toBe("danger-subtle");
    expect(within(card).queryByText("Connected")).toBeNull();
    expect(within(card).getByText("1 installation")).toBeTruthy();
  });

  test("marks mixed inactive installations as Disconnected", async () => {
    const card = await renderGitHubSummary([
      GitHubInstallationState.SUSPENDED,
      GitHubInstallationState.DELETED,
    ]);
    const badge = within(card).getByText("Disconnected");
    expect(badge.getAttribute("data-variant")).toBe("warning");
    expect(within(card).queryByText("Connected")).toBeNull();
    expect(within(card).getByText("2 installations")).toBeTruthy();
  });

  test("marks mixed active and inactive installations as Connected", async () => {
    const card = await renderGitHubSummary([
      GitHubInstallationState.ACTIVE,
      GitHubInstallationState.SUSPENDED,
    ]);
    const badge = within(card).getByText("Connected");
    expect(badge.getAttribute("data-variant")).toBe("success");
    expect(within(card).getByText("2 installations")).toBeTruthy();
  });

  test("marks an inactive loaded page with more pages as Disconnected instead of Deleted", async () => {
    const card = await renderGitHubSummary([GitHubInstallationState.DELETED], {
      nextPageToken: "page-2",
    });
    const badge = within(card).getByText("Disconnected");
    expect(badge.getAttribute("data-variant")).toBe("warning");
    expect(within(card).queryByText("Connected")).toBeNull();
    expect(within(card).getByText("1 installation")).toBeTruthy();
  });

  test("marks zero installations as Not connected", async () => {
    const card = await renderGitHubSummary([]);
    const badge = within(card).getByText("Not connected");
    expect(badge.getAttribute("data-variant")).toBe("neutral");
    expect(within(card).getByText("0 installations")).toBeTruthy();
  });
});
