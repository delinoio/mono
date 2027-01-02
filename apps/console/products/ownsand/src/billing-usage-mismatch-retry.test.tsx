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
  test.each([MOCK_IDS.labBillingAccount, MOCK_IDS.acmeBillingAccount])(
    "waits for status and reads usage once for the reported account %s",
    async (refreshedAccount) => {
      const mock = createMockTransport();
      const accountA = MOCK_IDS.acmeBillingAccount;
      const accountB = MOCK_IDS.labBillingAccount;
      const reads = { status: 0, usage: 0 };
      let releaseStatus!: () => void;
      const statusGate = new Promise<void>((resolve) => {
        releaseStatus = resolve;
      });
      const transport: Transport = {
        ...mock,
        async unary(method, ...rest) {
          if (method.name === "GetBillingStatus") {
            reads.status += 1;
            if (reads.status === 2) await statusGate;
          } else if (method.name === "GetBillingUsage") {
            reads.usage += 1;
          }
          const response = await mock.unary(method, ...rest);
          if (method.name === "GetBillingStatus") {
            (
              response.message as unknown as GetBillingStatusResponse
            ).billingAccountId =
              reads.status === 1 ? accountA : refreshedAccount;
          } else if (method.name === "GetBillingUsage") {
            const usage =
              response.message as unknown as GetBillingUsageResponse;
            usage.billingAccountId =
              reads.usage === 1 ? accountB : refreshedAccount;
            usage.billingAccountName =
              reads.usage === 1 ? "Research lab credits" : "Current credits";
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

      await waitFor(() => expect(reads.status).toBe(2), WAIT);
      expect(reads.usage).toBe(1);
      await within(section).findByRole(
        "status",
        { name: "Loading the billing usage" },
        WAIT,
      );
      expect(
        within(section).queryByRole("button", { name: "Try again" }),
      ).toBeNull();
      releaseStatus();

      await within(section).findByText("Current credits", undefined, WAIT);
      expect(within(section).queryByRole("button", { name: "Try again" })).toBe(
        null,
      );
      expect(reads).toEqual({ status: 2, usage: 2 });
    },
    TEST_SETUP_MS + 10_000,
  );
});
