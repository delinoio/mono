// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  BillingService,
  type GetBillingStatusResponse,
} from "@delino/ownsand-protos/v1/billing_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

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

/** Records each request per method name on top of the unlinked mock API. */
function unlinkedTransport() {
  const mock = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
  });
  const linkRequests: unknown[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "LinkBillingAccount") {
        linkRequests.push(rest[3]);
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, linkRequests };
}

async function openLinkDialog() {
  const opener = await screen.findByRole(
    "button",
    { name: "Link a billing account" },
    WAIT,
  );
  await act(async () => {
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Link a billing account" },
    WAIT,
  );
  // Find outside act: a findBy wait inside act logs act warnings.
  const [first] = await within(dialog).findAllByRole("radio", {}, WAIT);
  await act(async () => {
    fireEvent.click(first!);
  });
  await settle();
  return dialog;
}

describe("billing link submit guard", () => {
  test(
    "a cached linked status stops the link request before the dialog rerenders",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      const queryClient = new QueryClient({
        defaultOptions: {
          queries: { retry: false, staleTime: Infinity },
          mutations: { retry: false },
        },
      });
      renderConsole(SETTINGS, { transport, queryClient });
      const dialog = await openLinkDialog();

      const [statusQuery] = queryClient.getQueryCache().findAll({
        queryKey: createConnectQueryKey({
          schema: BillingService.method.getBillingStatus,
          cardinality: undefined,
        }),
      });
      const queryKey = statusQuery!.queryKey;
      const unlinked =
        queryClient.getQueryData<GetBillingStatusResponse>(queryKey);
      expect(unlinked?.billing?.linked).toBe(false);

      // The cache write and the click run in one turn, so no render happens
      // between them and only the submit-time read can see the link.
      await act(async () => {
        queryClient.setQueryData<GetBillingStatusResponse>(queryKey, {
          ...unlinked!,
          billing: { ...unlinked!.billing!, linked: true },
        });
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await settle(100);

      expect(linkRequests).toHaveLength(0);
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "an unlinked cached status sends one request with the selected account",
    async () => {
      const { transport, linkRequests } = unlinkedTransport();
      renderConsole(SETTINGS, { transport });
      const dialog = await openLinkDialog();

      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      await screen.findByRole(
        "button",
        { name: "Unlink billing account" },
        WAIT,
      );

      expect(linkRequests).toHaveLength(1);
      expect(linkRequests[0]).toMatchObject({
        organizationId: MOCK_IDS.acme,
        billingAccountId: MOCK_IDS.acmeBillingAccount,
      });
    },
    TEST_SETUP_MS + 10_000,
  );
});
