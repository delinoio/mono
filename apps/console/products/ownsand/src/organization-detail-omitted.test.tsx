// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient } from "@tanstack/react-query";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { createApiTransport } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

const ORIGIN = "https://api.test";
const originalFetch = globalThis.fetch;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  globalThis.fetch = originalFetch;
});

/** The error that the transport interceptor raises for an incomplete reply. */
function omittedDetail() {
  return new ConnectError("GetOrganization omitted its detail", Code.Internal);
}

/** A transport whose GetOrganization behavior a test chooses per request. */
function organizationTransport(behavior: {
  failure?: ConnectError;
}): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...rest) {
      if (
        method.name === OrganizationService.method.getOrganization.name &&
        behavior.failure !== undefined
      ) {
        throw behavior.failure;
      }
      return mock.unary(method, ...rest);
    },
  };
}

describe("API transport", () => {
  test("rejects a GetOrganization reply without the organization", async () => {
    globalThis.fetch = (async () =>
      new Response(new Uint8Array(0), {
        status: 200,
        headers: { "content-type": "application/proto" },
      })) as typeof fetch;
    const transport = createApiTransport(ORIGIN, async () => "token");
    const error = await transport
      .unary(
        OrganizationService.method.getOrganization,
        undefined,
        undefined,
        undefined,
        { organizationId: MOCK_IDS.acme },
      )
      .then(
        () => undefined,
        (e: unknown) => e,
      );
    expect(error).toBeInstanceOf(ConnectError);
    expect((error as ConnectError).code).toBe(Code.Internal);
    expect((error as ConnectError).rawMessage).toBe(
      "GetOrganization omitted its detail",
    );
  });
});

describe("organization shell with an incomplete reply", () => {
  test("a first load offers a retry and the organizations link", async () => {
    const behavior = { failure: omittedDetail() as ConnectError | undefined };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: organizationTransport(behavior),
    });
    await settle();
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(
      screen.getByRole("link", { name: "Go to your organizations" }),
    ).toBeTruthy();
    behavior.failure = undefined;
    fireEvent.click(retry);
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    });
    expect(screen.getAllByText(/Acme Robotics/).length).toBeGreaterThan(0);
  });

  test("a refresh keeps the loaded shell and a later reply clears the notice", async () => {
    const behavior = { failure: undefined as ConnectError | undefined };
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: organizationTransport(behavior),
      queryClient,
    });
    await settle();
    await waitFor(() => {
      expect(screen.getAllByText(/Acme Robotics/).length).toBeGreaterThan(1);
    });
    behavior.failure = omittedDetail();
    await act(() =>
      queryClient.refetchQueries({
        queryKey: createConnectQueryKey({
          schema: OrganizationService.method.getOrganization,
          cardinality: undefined,
        }),
      }),
    );
    expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
    expect(screen.getAllByText(/Acme Robotics/).length).toBeGreaterThan(0);
    behavior.failure = undefined;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => {
      expect(screen.queryByText(/The last refresh failed/)).toBeNull();
    });
  });

  test("a terminal error replaces the shell", async () => {
    const behavior = {
      failure: new ConnectError("gone", Code.NotFound) as
        ConnectError | undefined,
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport: organizationTransport(behavior),
    });
    await settle();
    expect(
      await screen.findByRole("link", { name: "Go to your organizations" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });
});
