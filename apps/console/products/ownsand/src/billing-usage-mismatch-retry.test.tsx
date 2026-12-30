// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import type {
  GetBillingStatusResponse,
  GetBillingUsageResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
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

const billing = () => screen.findByRole("region", { name: "Billing" }, WAIT);

describe("Try again after the billing account changes between reads", () => {
  test(
    "reads the status again and then the usage of the account it reports",
    async () => {
      const mock = createMockTransport();
      const accountA = MOCK_IDS.acmeBillingAccount;
      const accountB = MOCK_IDS.labBillingAccount;
      const reads = { status: 0, usage: 0 };
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          const response = await mock.unary(method, ...rest);
          if (method.name === "GetBillingStatus") {
            reads.status += 1;
            // The first read still reports account A. The account was
            // relinked afterwards, so every later read reports account B.
            (
              response.message as unknown as GetBillingStatusResponse
            ).billingAccountId = reads.status === 1 ? accountA : accountB;
          } else if (method.name === "GetBillingUsage") {
            reads.usage += 1;
            const usage =
              response.message as unknown as GetBillingUsageResponse;
            usage.billingAccountId = accountB;
            usage.billingAccountName = "Research lab credits";
          }
          return response;
        },
      };
      renderConsole(SETTINGS, { transport });
      const section = await billing();

      // Usage names B while the cached status names A: the mismatch error.
      const retry = await within(section).findByRole(
        "button",
        { name: "Try again" },
        WAIT,
      );
      await waitFor(() => expect(reads.usage).toBe(1), WAIT);
      expect(reads.status).toBe(1);
      expect(within(section).queryByText("Research lab credits")).toBeNull();

      await act(async () => {
        fireEvent.click(retry);
      });

      await within(section).findByText("Research lab credits", undefined, WAIT);
      expect(within(section).queryByRole("button", { name: "Try again" })).toBe(
        null,
      );
      // One more status read selected account B. Before the fix, Try again
      // read only the usage and the status count stayed at 1.
      expect(reads.status).toBeGreaterThanOrEqual(2);
    },
    TEST_SETUP_MS + 10_000,
  );
});
