// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

test("refetches the organization's fresh audit once after an ownership transfer", async () => {
  const mock = createMockTransport({ fillAcmeRoster: false });
  const audited: string[] = [];
  const transport: Transport = {
    ...mock,
    unary(method, signal, timeoutMs, header, input, contextValues) {
      if (method.name === "ListAuditEvents") {
        audited.push((input as { organizationId: string }).organizationId);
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
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/audit`);
  // An infinite stale time: only an invalidation can refetch the audit.
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  queryClient = client;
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
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
  await screen.findByRole("table", { name: "Audit events" });
  expect(screen.queryByText("Ownership transferred")).toBeNull();
  const otherAudit = createConnectQueryKey({
    schema: AuditService.method.listAuditEvents,
    input: { organizationId: MOCK_IDS.globex },
    transport,
    cardinality: "infinite",
  });
  client.setQueryData(otherAudit, { pages: [], pageParams: [] });

  await click(screen.getByRole("link", { name: "Settings" }));
  const picker = await screen.findByRole<HTMLButtonElement>("combobox", {
    name: "New owner",
  });
  await waitFor(() => expect(picker.disabled).toBe(false));
  await click(picker);
  await click(await screen.findByRole("option", { name: /Ada Park/ }));
  await click(screen.getByRole("button", { name: "Transfer" }));
  const dialog = await screen.findByRole("alertdialog");
  await click(
    within(dialog).getByRole("button", { name: "Transfer ownership" }),
  );
  await waitFor(() =>
    expect(
      screen.queryByRole("heading", { name: "Transfer ownership" }),
    ).toBeNull(),
  );
  expect(audited).toEqual([MOCK_IDS.acme]);

  await click(screen.getByRole("link", { name: "Audit events" }));
  expect(await screen.findByText("Ownership transferred")).toBeTruthy();
  expect(audited).toEqual([MOCK_IDS.acme, MOCK_IDS.acme]);
  expect(client.getQueryState(otherAudit)?.isInvalidated).toBe(false);
});
