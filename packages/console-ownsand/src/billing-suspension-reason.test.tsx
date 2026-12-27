// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingPhase,
  BillingService,
  type GetBillingStatusResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const PATH = `/orgs/${MOCK_IDS.acme}/sandboxes`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * The mock API with `GetBillingStatus` rewritten to report that no billing
 * account is linked, like an organization whose link was removed after it
 * was suspended. The mock suspension fixture is always linked.
 */
function suspendedUnlinkedTransport(): Transport {
  const mock = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.Suspended },
  });
  return {
    ...mock,
    async unary(method, ...rest) {
      const response = await mock.unary(method, ...rest);
      if (method.name === "GetBillingStatus") {
        const { billing } = response.message as GetBillingStatusResponse;
        if (billing !== undefined) billing.linked = false;
      }
      return response;
    },
  };
}

describe("billing banner reason of a suspended organization", () => {
  test(
    "an unpaid linked billing account names the payment condition without a duration",
    async () => {
      renderConsole(PATH, {
        transport: createMockTransport({
          billing: { [MOCK_IDS.acme]: MockBillingState.Suspended },
        }),
      });
      const banner = await screen.findByRole(
        "region",
        { name: "This organization is suspended" },
        WAIT,
      );
      const text = banner.textContent!;
      expect(text).toContain(
        "The linked billing account has no active subscription, or its balance is 0 credits or less.",
      );
      expect(text).not.toMatch(/\bfor \d+ days\b/);
      expect(text).not.toContain("has been missing");
      // The separate suspension time and the actions stay.
      expect(text).toContain("Suspended since");
      expect(
        within(banner).getByRole("link", {
          name: "Manage billing at accounts.delino.io",
        }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "an unlinked suspended organization names the missing link without a duration",
    async () => {
      renderConsole(PATH, { transport: suspendedUnlinkedTransport() });
      const banner = await screen.findByRole(
        "region",
        { name: "This organization is suspended" },
        WAIT,
      );
      const text = banner.textContent!;
      expect(text).toContain("No billing account is linked.");
      expect(text).not.toMatch(/\bfor \d+ days\b/);
      expect(text).not.toContain("has been linked");
      expect(text).toContain("Suspended since");
      expect(
        within(banner).getByRole("link", { name: "Link a billing account" }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a blocked organization keeps its reason, its future suspension time and its actions",
    async () => {
      renderConsole(PATH, {
        transport: createMockTransport({
          billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
        }),
      });
      const banner = await screen.findByRole(
        "region",
        { name: "This organization is blocked" },
        WAIT,
      );
      const text = banner.textContent!;
      expect(text).toContain(
        "Payment is required because the linked billing account has no active subscription or its balance is 0 credits or less.",
      );
      expect(text).toContain("will be suspended on");
      expect(
        within(banner).getByRole("link", {
          name: "Manage billing at accounts.delino.io",
        }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "an allowed organization shows no banner",
    async () => {
      // The page heading does not depend on the billing status, and the
      // banner is also absent while the status is pending. Hold the response
      // so that the last assertion can only see the answered state.
      const held = holdingTransport(
        ["GetBillingStatus"],
        undefined,
        createMockTransport({
          billing: { [MOCK_IDS.acme]: MockBillingState.AllowedLinked },
        }),
      );
      onFixtureTeardown(held.releaseAll);
      const { queryClient } = renderConsole(PATH, {
        transport: held.transport,
      });
      await screen.findByRole("heading", { name: "Sandboxes", level: 1 }, WAIT);
      await waitFor(
        () => expect(held.calls.GetBillingStatus).toHaveLength(1),
        WAIT,
      );

      await act(async () => held.calls.GetBillingStatus![0]!.settle());
      await waitFor(() => {
        const status = queryClient.getQueryCache().find({
          queryKey: createConnectQueryKey({
            schema: BillingService.method.getBillingStatus,
            cardinality: "finite",
          }),
          exact: false,
        })?.state.data as GetBillingStatusResponse | undefined;
        expect(status?.billing?.phase).toBe(BillingPhase.ALLOWED);
      }, WAIT);
      // React Query notifies its observers on a timer after it stores data.
      await settle();

      expect(
        screen.queryByRole("region", { name: /This organization is/ }),
      ).toBeNull();
    },
    TEST_SETUP_MS + 30_000,
  );
});
