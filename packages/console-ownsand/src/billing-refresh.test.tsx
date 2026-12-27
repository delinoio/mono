// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createQueryClient } from "./api.ts";
import {
  MOCK_IDS,
  MockBillingState,
  createMockTransport,
} from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const PATH = `/orgs/${MOCK_IDS.acme}/enrollment-tokens`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * A transport whose server turns blocked after the first GetBillingStatus
 * request. With `holdFirst`, that first request stays pending until
 * `releaseFirst` runs and then resolves with the earlier, allowed status.
 */
function turningBlockedTransport(holdFirst: boolean) {
  const allowed = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.AllowedLinked },
  });
  const blocked = createMockTransport({
    billing: { [MOCK_IDS.acme]: MockBillingState.BlockedLinked },
  });
  let statusReads = 0;
  let releaseFirst: () => void = () => {};
  const first = new Promise<void>((resolve) => {
    releaseFirst = resolve;
  });
  const transport: Transport = {
    ...blocked,
    async unary(method, ...rest) {
      if (method.name === "GetBillingStatus") {
        statusReads += 1;
        if (statusReads === 1) {
          if (holdFirst) await first;
          return allowed.unary(method, ...rest);
        }
      }
      return blocked.unary(method, ...rest);
    },
  };
  return { transport, releaseFirst, reads: () => statusReads };
}

async function submitBlockedMutation() {
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
  });
  const dialog = await screen.findByRole("dialog");
  await act(async () => {
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Create token" }),
    );
  });
  await within(dialog).findByRole("alert", {}, { timeout: 3_000 });
}

describe("billing refresh after rejection", () => {
  test(
    "a rejection during the first uncached status read starts a fresh read and the late older response cannot hide the banner",
    async () => {
      const { transport, releaseFirst, reads } = turningBlockedTransport(true);
      renderConsole(PATH, { transport, queryClient: createQueryClient() });
      await screen.findByText(/ose_91c2/, {}, WAIT);
      await waitFor(() => expect(reads()).toBe(1));
      expect(
        screen.queryByRole("region", { name: "This organization is blocked" }),
      ).toBe(null);

      await submitBlockedMutation();
      await screen.findByRole(
        "region",
        { name: "This organization is blocked" },
        WAIT,
      );
      expect(reads()).toBeGreaterThanOrEqual(2);

      // The older allowed response arrives late and must not replace it.
      await act(async () => {
        releaseFirst();
      });
      await new Promise((resolve) => setTimeout(resolve, 50));
      expect(
        screen.getByRole("region", { name: "This organization is blocked" }),
      ).toBeTruthy();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a rejection with cached status still refreshes it",
    async () => {
      const { transport, reads } = turningBlockedTransport(false);
      renderConsole(PATH, { transport, queryClient: createQueryClient() });
      await screen.findByText(/ose_91c2/, {}, WAIT);
      await waitFor(() => expect(reads()).toBe(1));
      expect(
        screen.queryByRole("region", { name: "This organization is blocked" }),
      ).toBe(null);

      await submitBlockedMutation();
      await screen.findByRole(
        "region",
        { name: "This organization is blocked" },
        WAIT,
      );
      expect(reads()).toBe(2);
    },
    TEST_SETUP_MS + 10_000,
  );
});
