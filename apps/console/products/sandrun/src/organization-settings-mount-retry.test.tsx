// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const GLOBEX = MOCK_IDS.globex;
const MOUNT = { organizationPath: "/orgs/studio", organizationId: GLOBEX };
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

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  for (const mutation of queryClient?.getMutationCache().getAll() ?? []) {
    mutation.destroy();
  }
  queryClient?.clear();
  queryClient = undefined;
  window.localStorage.clear();
  window.sessionStorage.clear();
});

function renderMountedSettings(transport: Transport) {
  window.history.replaceState(null, "", "/orgs/studio/sandrun/settings");
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        mount={MOUNT}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>,
  );
}

describe("embedded SandRun settings after a failed organization refresh", () => {
  test("restores a newer unsaved edit after retrying the same organization and role", async () => {
    const mock = createMockTransport();
    const client = createClient(OrganizationService, mock);
    await client.updateOrganizationSettings({
      organizationId: GLOBEX,
      settings: { maxDevSessionsPerUser: 5 },
      updateMask: { paths: ["max_dev_sessions_per_user"] },
    });
    const heldSaves: (() => void)[] = [];
    const saves: unknown[] = [];
    const reads = { count: 0, failNext: false };
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (
          method.name ===
          OrganizationService.method.updateOrganizationSettings.name
        ) {
          saves.push(args[3]);
          await new Promise<void>((resolve) => heldSaves.push(resolve));
          return mock.unary(method, ...args);
        }
        if (method.name === OrganizationService.method.getOrganization.name) {
          reads.count += 1;
          if (reads.failNext) {
            reads.failNext = false;
            throw new ConnectError("Request failed", Code.Internal);
          }
        }
        return mock.unary(method, ...args);
      },
    };
    renderMountedSettings(transport);
    const input = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    expect(input.value).toBe("5");

    await act(async () => {
      fireEvent.input(input, { target: { value: "6" } });
    });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Save limit" }));
    });
    await waitFor(() => expect(heldSaves).toHaveLength(1));

    await act(async () => {
      fireEvent.input(input, { target: { value: "25" } });
      fireEvent.blur(input);
    });

    reads.failNext = true;
    await act(async () => heldSaves.shift()!());
    const tryAgain = await screen.findByRole("button", { name: "Try again" });
    expect(reads.count).toBe(2);
    expect(saves).toHaveLength(1);
    expect(
      screen.queryByRole("textbox", { name: "Limit per user" }),
    ).toBeNull();

    await act(async () => {
      fireEvent.click(tryAgain);
    });
    const restored = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Limit per user",
    });
    expect(restored.value).toBe("25");
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: "Save limit" })
        .disabled,
    ).toBe(false);
    expect(reads.count).toBe(3);
    expect(saves).toHaveLength(1);
  });
});
