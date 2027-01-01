// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { WorkflowService } from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import SandFlow from "./embed.tsx";

// Catalog downloads fail while the network is down.
const network = rs.hoisted(() => ({ offline: false }));
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        if (network.offline) throw new TypeError("Failed to fetch");
        return options.load(lang);
      },
    }),
}));

const clients = new Set<QueryClient>();

beforeEach(() => {
  localStorage.clear();
  network.offline = true;
});

afterEach(() => {
  cleanup();
  for (const client of clients) client.clear();
  clients.clear();
  rs.restoreAllMocks();
  document.documentElement.lang = "en";
});

function embed(lang: string) {
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({ profiles: [] }),
    }),
  );
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: Infinity } },
  });
  clients.add(client);
  return (
    <TransportProvider transport={transport}>
      <QueryClientProvider client={client}>
        <SandFlow organizationId="studio" lang={lang} />
      </QueryClientProvider>
    </TransportProvider>
  );
}

test("a failed SandFlow translation keeps the English workflow controls and can be retried", async () => {
  rs.spyOn(console, "error").mockImplementation(() => {});
  const view = render(embed("en"));
  await screen.findByText("Workflows");
  expect(screen.getByRole("button", { name: "+ New" })).toBeTruthy();

  view.rerender(embed("ko"));
  expect(
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    }),
  ).toBeTruthy();
  expect(screen.getByText("Workflows")).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ New" })).toBeTruthy();
  expect(document.documentElement.lang).toBe("en");

  network.offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
  await waitFor(() =>
    expect(
      screen.queryByText("The language could not be loaded.", { exact: false }),
    ).toBeNull(),
  );
  expect(screen.getByText("워크플로")).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ 새로 만들기" })).toBeTruthy();
});
