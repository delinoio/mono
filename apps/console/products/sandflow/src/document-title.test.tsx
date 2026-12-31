// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import {
  WorkflowSchema,
  WorkflowService,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { afterEach, expect, test } from "@rstest/core";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { I18nProvider } from "./i18n.ts";
import { Workflows } from "./Workflows.tsx";
import messages from "../i18n/messages/en.json";

const queryClients: QueryClient[] = [];

afterEach(async () => {
  cleanup();
  for (const queryClient of queryClients.splice(0)) {
    await queryClient.cancelQueries();
    queryClient.clear();
  }
});

const workflow = create(WorkflowSchema, {
  workflowId: "one",
  name: "Check",
  revision: 1,
});

test("sets the document title to the active view and product", async () => {
  document.title = "Delino Console";
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      listWorkflows: () => ({ workflows: [workflow] }),
      listRunnerProfiles: () => ({ profiles: [] }),
      listRuns: () => ({ runs: [] }),
      listMemory: () => ({ memories: [] }),
    }),
  );
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={queryClient}>
          <Workflows organizationId="studio" />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
  await screen.findByText(messages.noRuns);
  expect(document.title).toBe("Runs · SandFlow");

  fireEvent.click(screen.getByRole("button", { name: messages.memory }));
  await waitFor(() => expect(document.title).toBe("Memory · SandFlow"));
});

test("sets the document title for a new workflow", async () => {
  document.title = "Delino Console";
  const transport = createRouterTransport((router) =>
    router.service(WorkflowService, {
      listWorkflows: () => ({ workflows: [] }),
      listRunnerProfiles: () => ({ profiles: [] }),
    }),
  );
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClients.push(queryClient);
  render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={queryClient}>
          <Workflows organizationId="studio" />
        </QueryClientProvider>
      </TransportProvider>
    </I18nProvider>,
  );
  await screen.findByRole("heading", { name: "New workflow" });
  expect(document.title).toBe("New workflow · SandFlow");
});
