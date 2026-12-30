// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import {
  GetOwnSandLinkResponseSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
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
    queryClient.clear();
  }
});

/** Holds one reply until the test releases it. */
function gate() {
  let release!: () => void;
  const opened = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { opened, release };
}

interface Scenario {
  /** The failure of `GetCapacity`; absent for a successful read. */
  capacityFailure?: Code;
  /** Whether the failing capacity read also marks the link `INVALID`. */
  marksLinkInvalid?: boolean;
  /** Holds the capacity reply until this resolves. */
  holdCapacity?: Promise<void>;
  /** Holds the reply of the first link read until this resolves. */
  holdFirstLinkRead?: Promise<void>;
}

/**
 * Renders Runners over the mock API. Like the control plane, a capacity read
 * that meets a rejected key stores the link as `INVALID` before it fails.
 * A link read answers with the state that it saw when it started.
 */
function renderRunners(scenario: Scenario) {
  const mock = createMockTransport();
  let linkInvalid = false;
  const reads = { link: 0, capacity: 0 };
  const transport: Transport = {
    ...mock,
    unary: async (method, signal, timeoutMs, header, input, contextValues) => {
      const forward = () =>
        mock.unary(method, signal, timeoutMs, header, input, contextValues);
      if (
        method.parent === OwnSandLinkService &&
        method.name === OwnSandLinkService.method.getOwnSandLink.name
      ) {
        const read = ++reads.link;
        const invalid = linkInvalid;
        const response = await forward();
        if (read === 1) await scenario.holdFirstLinkRead;
        if (!invalid) return response;
        const { link } = response.message as unknown as {
          link: Record<string, unknown>;
        };
        return {
          ...response,
          message: create(GetOwnSandLinkResponseSchema, {
            link: { ...link, state: OwnSandLinkState.INVALID },
          }),
        } as never;
      }
      if (
        method.parent === WorkService &&
        method.name === WorkService.method.getCapacity.name
      ) {
        await scenario.holdCapacity;
        reads.capacity++;
        if (scenario.capacityFailure !== undefined) {
          linkInvalid = scenario.marksLinkInvalid === true;
          throw new ConnectError("capacity failed", scenario.capacityFailure);
        }
      }
      return forward();
    },
  };

  const path = `/orgs/${MOCK_IDS.acme}/runners`;
  window.history.replaceState(null, "", path);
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
  return { path, reads };
}

/** Waits until every started query settled. */
async function settle() {
  await waitFor(() => {
    for (const queryClient of queryClients) {
      expect(queryClient.isFetching()).toBe(0);
    }
  });
}

const banner = () => screen.queryByRole("alert", { name: "OwnSand link" });

describe("Runners after a capacity read rejects the OwnSand key", () => {
  test("shows the invalid-link banner after an earlier active link read", async () => {
    const capacity = gate();
    const { path, reads } = renderRunners({
      capacityFailure: Code.FailedPrecondition,
      marksLinkInvalid: true,
      holdCapacity: capacity.opened,
    });
    await screen.findByRole("table", { name: "Runners" });
    await waitFor(() => expect(reads.link).toBe(1));
    expect(banner()).toBeNull();

    await act(async () => capacity.release());

    await screen.findByRole("alert", { name: "OwnSand link" });
    expect(window.location.pathname).toBe(path);
  });

  test("shows the banner when the first link read is still pending", async () => {
    const link = gate();
    const { reads } = renderRunners({
      capacityFailure: Code.FailedPrecondition,
      marksLinkInvalid: true,
      holdFirstLinkRead: link.opened,
    });
    await waitFor(() => expect(reads.capacity).toBe(1));
    await screen.findByRole("table", { name: "Runners" });

    // The first reply holds the state from before the rejection.
    await act(async () => link.release());

    await screen.findByRole("alert", { name: "OwnSand link" });
  });

  test("keeps the device names and no banner with an active link", async () => {
    const { reads } = renderRunners({});
    await screen.findAllByRole("cell", { name: "build-box" });
    await settle();
    expect(banner()).toBeNull();
    expect(reads.link).toBe(1);
  });

  test("shows no banner when the refreshed link is still active", async () => {
    const { reads } = renderRunners({
      capacityFailure: Code.FailedPrecondition,
    });
    await screen.findByRole("table", { name: "Runners" });
    await waitFor(() => expect(reads.link).toBe(2));
    await settle();
    expect(banner()).toBeNull();
  });

  test("ignores a capacity failure that is not a key rejection", async () => {
    const { reads } = renderRunners({ capacityFailure: Code.Unavailable });
    await screen.findByRole("table", { name: "Runners" });
    await waitFor(() => expect(reads.capacity).toBe(1));
    await settle();
    expect(banner()).toBeNull();
    expect(reads.link).toBe(1);
  });
});
