// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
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
import { PAGE_SIZE } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const LEAVE = "Leave organization";
const ORGANIZATION_ID = MOCK_IDS.northwind;
const WORK_LISTS: readonly DescMethodUnary[] = [
  WorkService.method.listRequests,
  WorkService.method.listRunners,
  DevSessionService.method.listDevSessions,
];

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  // Cancel the reads that a test left in flight, and drop the cache, so
  // that no gc timer keeps the transport reachable.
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

/**
 * Renders the Members page of an organization where the caller is a member,
 * so that the caller can leave. The fixture holds every RemoveMember request
 * until the test settles it.
 */
function renderMembers() {
  const mock = createMockTransport({ fillAcmeRoster: false });
  const calls: { settle(error?: ConnectError): void }[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "RemoveMember") {
        const error = await new Promise<ConnectError | undefined>((settle) => {
          calls.push({ settle });
        });
        if (error) throw error;
      }
      return mock.unary(method, ...args);
    },
  };
  window.history.replaceState(null, "", `/orgs/${ORGANIZATION_ID}/members`);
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
  return { calls, client, transport };
}

/**
 * Seeds distinct work list pages for the organization that the caller leaves,
 * another organization and another transport. Only the first scope belongs to
 * a leave.
 */
function seedWorkLists(client: QueryClient, transport: Transport) {
  const otherTransport = createMockTransport();
  const submitting: ReturnType<typeof createConnectQueryKey>[] = [];
  const others: ReturnType<typeof createConnectQueryKey>[] = [];
  for (const schema of WORK_LISTS) {
    for (const [organizationId, scopeTransport] of [
      [ORGANIZATION_ID, transport],
      [MOCK_IDS.globex, transport],
      [ORGANIZATION_ID, otherTransport],
    ] as const) {
      const key = createConnectQueryKey({
        schema,
        input: { organizationId, pageSize: PAGE_SIZE },
        transport: scopeTransport,
        cardinality: "infinite",
      });
      const page = create(schema.output);
      client.setQueryData(key, { pages: [page, page], pageParams: ["", "n"] });
      const isSubmitting =
        organizationId === ORGANIZATION_ID && scopeTransport === transport;
      (isSubmitting ? submitting : others).push(key);
    }
  }
  return { submitting, others };
}

async function confirmLeave() {
  await click(await screen.findByRole("button", { name: LEAVE }));
  const dialog = await screen.findByRole("alertdialog");
  await click(within(dialog).getByRole("button", { name: LEAVE }));
  return dialog;
}

describe("work lists after leaving an organization", () => {
  test("resets only the submitting scope after a successful leave", async () => {
    const { calls, client, transport } = renderMembers();
    const { submitting, others } = seedWorkLists(client, transport);
    await confirmLeave();
    expect(calls).toHaveLength(1);
    for (const key of submitting) {
      expect(client.getQueryData(key)).toBeDefined();
    }

    await act(async () => calls[0].settle());

    await waitFor(() => expect(window.location.pathname).toBe("/"));
    for (const key of submitting) {
      expect(client.getQueryData(key)).toBeUndefined();
    }
    for (const key of others) {
      expect(client.getQueryData(key)).toBeDefined();
    }
  });

  test("resets the submitting scope when the response arrives after navigation", async () => {
    const { calls, client, transport } = renderMembers();
    const { submitting, others } = seedWorkLists(client, transport);
    await confirmLeave();

    const elsewhere = `/orgs/${MOCK_IDS.globex}/members`;
    await act(async () => {
      window.history.pushState(null, "", elsewhere);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => expect(window.location.pathname).toBe(elsewhere));
    await act(async () => calls[0].settle());

    await waitFor(() => {
      for (const key of submitting) {
        expect(client.getQueryData(key)).toBeUndefined();
      }
    });
    // The response does not take a user home who moved on.
    expect(window.location.pathname).toBe(elsewhere);
    for (const key of others) {
      expect(client.getQueryData(key)).toBeDefined();
    }
  });

  test("keeps every work list cached after a failed leave", async () => {
    const { calls, client, transport } = renderMembers();
    const { submitting, others } = seedWorkLists(client, transport);
    const dialog = await confirmLeave();

    await act(async () =>
      calls[0].settle(new ConnectError("Leave failed", Code.Unavailable)),
    );

    expect(
      await within(dialog).findByText(
        "SandRun is not available right now. Try again in a moment.",
      ),
    ).toBeTruthy();
    for (const key of [...submitting, ...others]) {
      expect(client.getQueryData(key)).toBeDefined();
    }
  });
});
