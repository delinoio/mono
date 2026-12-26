// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  AgentIntegrationSchema,
  ListAgentIntegrationsResponseSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AgentVendor } from "@delino/sandrun-protos/v1/common_pb";
import { expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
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

const click = (element: HTMLElement) =>
  act(async () => {
    fireEvent.click(element);
  });

test("offers only deletion for a stored Claude Code integration", async () => {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, context) {
      const response = await mock.unary(
        method,
        signal,
        timeout,
        header,
        input,
        context,
      );
      const list = response.message;
      if (isMessage(list, ListAgentIntegrationsResponseSchema)) {
        list.integrations.push(
          create(AgentIntegrationSchema, {
            agentIntegrationId: "0193b000-0000-7000-8000-0000000000c9",
            organizationId: MOCK_IDS.globex,
            vendor: AgentVendor.CLAUDE_CODE,
            name: "stored",
            settings: { case: "claudeCode", value: {} },
          }),
        );
      }
      return response;
    },
  };
  window.history.replaceState(
    null,
    "",
    `/orgs/${MOCK_IDS.globex}/integrations`,
  );
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const { unmount } = render(
    <AuthContextProvider value={auth}>
      <Console
        config={config}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
  const row = within(
    (await screen.findByText("stored · Claude Code")).closest("li")!,
  );
  expect(
    row.getByText(
      "SandRun no longer runs Claude Code sessions. Delete this integration.",
    ),
  ).toBeTruthy();
  expect(row.queryByRole("button", { name: "Edit" })).toBeNull();
  expect(row.getByRole("button", { name: "Delete" })).toBeTruthy();

  await click(screen.getByRole("button", { name: "Create agent integration" }));
  await click(screen.getByRole("combobox", { name: "Vendor" }));
  await screen.findByRole("option", { name: "Cursor" });
  expect(screen.queryByRole("option", { name: "Claude Code" })).toBeNull();

  unmount();
  await queryClient.cancelQueries();
  queryClient.clear();
});
