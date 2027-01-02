// SPDX-License-Identifier: Apache-2.0
import { beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { createQueryClient, invalidateServices } from "./api.ts";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

function retryingQueryClient() {
  const queryClient = createQueryClient();
  const defaults = queryClient.getDefaultOptions();
  queryClient.setDefaultOptions({
    ...defaults,
    queries: { ...defaults.queries, retryDelay: 0 },
  });
  return queryClient;
}

function unavailableStatusTransport() {
  const mock = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
  });
  let unavailable = true;
  let statusReads = 0;
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "GetBillingStatus") {
        statusReads += 1;
        if (unavailable) {
          throw new ConnectError(
            "billing status is unavailable",
            Code.Unavailable,
          );
        }
      }
      return mock.unary(method, ...rest);
    },
  };
  return {
    transport,
    recover: () => {
      unavailable = false;
    },
    reads: () => statusReads,
  };
}

describe("initial billing status read", () => {
  test.each([
    ["Sandboxes", "sandboxes"],
    ["Devices", "devices"],
  ] as const)(
    "keeps the %s page open with a scoped retry and shows the blocked banner after recovery",
    async (heading, path) => {
      const { transport, recover, reads } = unavailableStatusTransport();
      renderConsole(`/orgs/${MOCK_IDS.acme}/${path}`, {
        transport,
        queryClient: retryingQueryClient(),
      });

      expect(
        await screen.findByRole("heading", { name: heading, level: 1 }, WAIT),
      ).toBeTruthy();
      const main = within(screen.getByRole("main"));
      const alert = await main.findByRole("alert", {}, WAIT);
      expect(alert.textContent).toContain("Billing:");
      expect(alert.textContent).toContain(
        "OwnSand is not available right now. Try again in a moment.",
      );
      expect(reads()).toBe(3);
      expect(
        screen.getByRole("navigation", { name: "Organization" }),
      ).toBeTruthy();
      expect(
        screen.queryByRole("region", { name: "This organization is blocked" }),
      ).toBeNull();

      const retry = within(alert).getByRole<HTMLButtonElement>("button", {
        name: "Try again",
      });
      recover();
      await act(async () => {
        fireEvent.click(retry);
      });

      expect(
        await screen.findByRole(
          "region",
          { name: "This organization is blocked" },
          WAIT,
        ),
      ).toBeTruthy();
      expect(main.queryByRole("alert")).toBeNull();
      expect(reads()).toBe(4);
      expect(
        screen.getByRole("heading", { name: heading, level: 1 }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "keeps the loaded banner when a refresh fails transiently",
    async () => {
      const mock = createMockTransport({
        billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
      });
      let fail = false;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && fail) {
            throw new ConnectError("status is unavailable", Code.Unavailable);
          }
          return mock.unary(method, ...rest);
        },
      };
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      });
      renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
        transport,
        queryClient,
      });
      await screen.findByRole(
        "region",
        { name: "This organization is blocked" },
        WAIT,
      );

      fail = true;
      await act(async () => {
        await invalidateServices(queryClient, BillingService);
      });
      await waitFor(() => expect(queryClient.isFetching()).toBe(0), WAIT);

      expect(
        screen.getByRole("region", { name: "This organization is blocked" }),
      ).toBeTruthy();
      expect(within(screen.getByRole("main")).queryByRole("alert")).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );
});
