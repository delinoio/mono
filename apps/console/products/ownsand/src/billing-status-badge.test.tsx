// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { BillingService } from "@delino/ownsand-protos/v1/billing_pb";
import { QueryClient } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { invalidateServices } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SETTINGS = `/orgs/${MOCK_IDS.acme}/settings?tab=billing`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

function newQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const billing = () => screen.findByRole("region", { name: "Billing" }, WAIT);

describe("the billing status badge", () => {
  test(
    "disappears when a terminal status error follows a loaded status",
    async () => {
      const mock = createMockTransport();
      let failStatus = false;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && failStatus) {
            throw new ConnectError("not found", Code.NotFound);
          }
          return mock.unary(method, ...rest);
        },
      };
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const section = await billing();
      await within(section).findByText("Active", undefined, WAIT);

      failStatus = true;
      await act(async () => {
        await invalidateServices(queryClient, BillingService);
      });

      // The failed refresh leaves the earlier response in the query cache,
      // but the section no longer reads the account as healthy.
      await within(section).findByText(
        "This item was not found, or you no longer have access to it.",
        undefined,
        WAIT,
      );
      expect(within(section).queryByText("Active")).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "stays visible while a transient status error keeps the loaded status",
    async () => {
      const mock = createMockTransport();
      let failStatus = false;
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus" && failStatus) {
            throw new ConnectError("unavailable", Code.Unavailable);
          }
          return mock.unary(method, ...rest);
        },
      };
      const queryClient = newQueryClient();
      renderConsole(SETTINGS, { transport, queryClient });
      const section = await billing();
      await within(section).findByText("Active", undefined, WAIT);

      failStatus = true;
      await act(async () => {
        await invalidateServices(queryClient, BillingService);
      });

      await waitFor(() => expect(queryClient.isFetching()).toBe(0), WAIT);
      expect(within(section).getByText("Active")).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );
});
