// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  ApiKeyService,
  type ListApiKeysResponse,
  ListApiKeysResponseSchema,
} from "@delino/sandrun-protos/v1/api_key_pb";
import { ApiKeyState } from "@delino/sandrun-protos/v1/common_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { PAGE_SIZE } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const ACTION = "Revoke claude-on-laptop (sandrun_k3Jd…)";
const ORGANIZATION_ID = MOCK_IDS.acme;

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

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

interface Gate {
  release(error?: ConnectError): void;
}

/**
 * Renders the API keys page. While `control.holdLists` is set, a list read
 * takes its response at once but delivers it only when the test releases it.
 */
async function renderKeys(initialState: ApiKeyState) {
  const mock = createMockTransport();
  const lists: Gate[] = [];
  const control = {
    holdLists: false,
    listState: initialState,
    revokeError: undefined as ConnectError | undefined,
    revokes: 0,
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "RevokeApiKey") {
        control.revokes += 1;
        if (control.revokeError) throw control.revokeError;
      }
      const response = await mock.unary(method, ...args);
      if (method.name !== "ListApiKeys") return response;
      const listed = response.message as unknown as {
        apiKeys: { name: string; state: ApiKeyState }[];
        nextPageToken: string;
      };
      // Copy the keys, because the mock changes its records on revocation.
      const message = create(ListApiKeysResponseSchema, {
        nextPageToken: listed.nextPageToken,
        apiKeys: listed.apiKeys.map((key) => ({
          ...key,
          state:
            key.name === "claude-on-laptop" && key.state !== ApiKeyState.REVOKED
              ? control.listState
              : key.state,
        })),
      });
      if (control.holdLists) {
        const error = await new Promise<ConnectError | undefined>((release) => {
          lists.push({ release });
        });
        if (error) throw error;
      }
      return { ...response, message: message as never };
    },
  };
  window.history.replaceState(null, "", `/orgs/${ORGANIZATION_ID}/api-keys`);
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
  await screen.findByRole("button", { name: ACTION });
  const listKey = createConnectQueryKey({
    schema: ApiKeyService.method.listApiKeys,
    input: {
      organizationId: ORGANIZATION_ID,
      pageSize: PAGE_SIZE,
      pageToken: "",
    },
    transport,
    cardinality: "infinite",
  });
  return { client, control, lists, listKey, mock, transport };
}

async function confirmRevoke() {
  await click(screen.getByRole("button", { name: ACTION }));
  const dialog = within(screen.getByRole("alertdialog"));
  await click(dialog.getByRole("button", { name: "Revoke key" }));
}

function expectRevokedRow() {
  expect(screen.getByText("claude-on-laptop · Revoked")).toBeTruthy();
  expect(screen.queryByRole("button", { name: ACTION })).toBeNull();
}

describe("confirmed API key revocation", () => {
  test.each([
    ["active", ApiKeyState.ACTIVE],
    ["expired", ApiKeyState.EXPIRED],
  ] as const)(
    "shows an %s key as revoked while the list read is pending or failed",
    async (_label, state) => {
      const { control, lists } = await renderKeys(state);
      control.holdLists = true;
      await confirmRevoke();

      expect(lists).toHaveLength(1);
      expectRevokedRow();
      expect(screen.queryByRole("alertdialog")).toBeNull();

      await act(async () =>
        lists[0]!.release(new ConnectError("list offline", Code.Unavailable)),
      );
      await settle();
      expect(screen.getByText(/last refresh failed/)).toBeTruthy();
      expectRevokedRow();

      control.holdLists = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(screen.queryByText(/last refresh failed/)).toBeNull();
      expectRevokedRow();
      expect(control.revokes).toBe(1);
    },
  );

  test("keeps the revoked state after an older list read answers", async () => {
    const { client, control, lists, listKey } = await renderKeys(
      ApiKeyState.ACTIVE,
    );
    control.holdLists = true;
    await act(async () => {
      void client.invalidateQueries({ queryKey: listKey, exact: true });
    });
    await settle();
    expect(lists).toHaveLength(1);

    await confirmRevoke();
    expect(lists).toHaveLength(2);
    await act(async () => lists[0]!.release());
    await settle();
    expectRevokedRow();
    await act(async () =>
      lists[1]!.release(new ConnectError("list offline", Code.Unavailable)),
    );
    await settle();
    expectRevokedRow();
  });

  test("keeps the row and the error after a rejected revocation", async () => {
    const { client, control, listKey } = await renderKeys(ApiKeyState.ACTIVE);
    const before = client.getQueryData(listKey);
    control.revokeError = new ConnectError(
      "revoke rejected",
      Code.FailedPrecondition,
    );
    await confirmRevoke();

    const dialog = within(screen.getByRole("alertdialog"));
    expect(dialog.getByText("revoke rejected")).toBeTruthy();
    expect(client.getQueryData(listKey)).toBe(before);
    await click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("button", { name: ACTION })).toBeTruthy();
  });

  test("keeps the data of other organizations and transports", async () => {
    const { client, mock, listKey, transport } = await renderKeys(
      ApiKeyState.ACTIVE,
    );
    const current = client.getQueryData(listKey);
    const others = [
      createConnectQueryKey({
        schema: ApiKeyService.method.listApiKeys,
        input: {
          organizationId: MOCK_IDS.globex,
          pageSize: PAGE_SIZE,
          pageToken: "",
        },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema: ApiKeyService.method.listApiKeys,
        input: {
          organizationId: ORGANIZATION_ID,
          pageSize: PAGE_SIZE,
          pageToken: "",
        },
        transport: mock,
        cardinality: "infinite",
      }),
    ];
    for (const key of others) client.setQueryData(key, current);
    const kept = others.map((key) => client.getQueryData(key));
    await confirmRevoke();

    expectRevokedRow();
    others.forEach((key, i) => {
      expect(client.getQueryData(key)).toBe(kept[i]);
      expect(client.getQueryState(key)?.isInvalidated).toBe(false);
    });
  });
});

describe("open API key revocation confirmation", () => {
  test("closes when a refresh shows the selected key as revoked", async () => {
    const { client, control, listKey } = await renderKeys(ApiKeyState.ACTIVE);
    await click(screen.getByRole("button", { name: ACTION }));
    expect(screen.getByRole("alertdialog")).toBeTruthy();

    control.listState = ApiKeyState.REVOKED;
    await act(async () => {
      await client.refetchQueries({ queryKey: listKey, exact: true });
    });
    await settle();

    expect(screen.queryByRole("alertdialog")).toBeNull();
    expectRevokedRow();
    expect(control.revokes).toBe(0);
  });

  test("sends no revocation when the cache changes before the dialog rerenders", async () => {
    const { client, control, listKey } = await renderKeys(ApiKeyState.ACTIVE);
    await click(screen.getByRole("button", { name: ACTION }));
    const dialog = within(screen.getByRole("alertdialog"));
    const confirm = dialog.getByRole("button", { name: "Revoke key" });

    await act(async () => {
      client.setQueryData<InfiniteData<ListApiKeysResponse>>(listKey, (data) =>
        data === undefined
          ? data
          : {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                apiKeys: page.apiKeys.map((key) =>
                  key.name === "claude-on-laptop"
                    ? { ...key, state: ApiKeyState.REVOKED }
                    : key,
                ),
              })),
            },
      );
      // The cached list has changed while the old button is still connected.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });
    await settle();

    expect(screen.queryByRole("alertdialog")).toBeNull();
    expectRevokedRow();
    expect(control.revokes).toBe(0);
  });
});
