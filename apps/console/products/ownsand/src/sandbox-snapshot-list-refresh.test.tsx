// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle, TEST_SETUP_MS } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
});

/**
 * A control plane whose first snapshot list read answers late with the list
 * from before the new snapshot, and whose CreateSnapshot waits for the test.
 */
function slowFirstList() {
  const mock = createMockTransport();
  let releaseCreate!: () => void;
  const createGate = new Promise<void>((resolve) => {
    releaseCreate = resolve;
  });
  let releaseList!: () => void;
  const listGate = new Promise<void>((resolve) => {
    releaseList = resolve;
  });
  const lists = { count: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name === "CreateSnapshot") {
        await createGate;
      }
      if (method.name === "ListSnapshots" && lists.count++ === 0) {
        // Read now, so the reply predates the new snapshot.
        const stale = await mock.unary(method, ...rest);
        await listGate;
        return stale;
      }
      return mock.unary(method, ...rest);
    },
  };
  return { transport, releaseCreate, releaseList, lists };
}

describe("a snapshot taken while the first snapshot list is loading", () => {
  test(
    "cancels the outdated read and shows the new snapshot",
    async () => {
      const { transport, releaseCreate, releaseList, lists } = slowFirstList();
      renderConsole(
        `/orgs/${MOCK_IDS.acme}/sandboxes/${MOCK_IDS.runningSandbox}`,
        { transport },
      );
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("button", { name: "Take snapshot" }),
        );
      });
      // Open Snapshots before the create returns: its first read starts now.
      await act(async () => {
        fireEvent.click(await screen.findByRole("link", { name: "Snapshots" }));
      });
      await waitFor(() => expect(lists.count).toBe(1), { timeout: 10_000 });

      await act(async () => {
        releaseCreate();
      });
      await settle(100);
      await act(async () => {
        releaseList();
      });
      await settle(100);

      const list = await screen.findByRole("list", { name: "Snapshots" });
      // The seeded snapshot and the new one.
      await waitFor(
        () => expect(within(list).getAllByRole("listitem")).toHaveLength(2),
        { timeout: 10_000 },
      );
      expect(lists.count).toBeGreaterThan(1);
    },
    TEST_SETUP_MS + 20_000,
  );
});
