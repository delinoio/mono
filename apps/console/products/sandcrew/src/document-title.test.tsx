// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import SandCrew from "./embed.tsx";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

test("sets the document title in the embedded console", async () => {
  document.title = "Delino Console";
  window.history.replaceState(
    null,
    "",
    `/orgs/${MOCK_IDS.acme}/sandcrew/settings/organization`,
  );
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
  render(
    <TransportProvider transport={createMockTransport()}>
      <QueryClientProvider client={queryClient}>
        <SandCrew
          organizationPath={`/orgs/${MOCK_IDS.acme}`}
          organizationId={MOCK_IDS.acme}
          userId={MOCK_USER}
          lang="en"
          token={async () => "token"}
          onSignOut={async () => {}}
          onReset={() => {}}
        />
      </QueryClientProvider>
    </TransportProvider>,
  );
  await screen.findByRole("heading", {
    level: 1,
    name: "Organization settings",
  });
  expect(document.title).toBe("Organization settings · SandCrew");
});
