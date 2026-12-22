// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { toast } from "delino-ui/toast";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

afterEach(() => {
  cleanup();
  toast.dismiss();
});

async function renderSnapshotRow() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: createMockTransport(),
    queryClient,
  });
  const list = await screen.findByRole("list", { name: "Snapshots" }, WAIT);
  const row = within(list).getByRole("listitem");
  return {
    row,
    exportButton: within(row).getByRole("button", { name: /^Export snapshot/ }),
  };
}

describe("snapshot export focus", () => {
  test(
    "moves to Make template when the focused Export button disappears",
    async () => {
      const { row, exportButton } = await renderSnapshotRow();
      act(() => exportButton.focus());
      fireEvent.click(exportButton);
      await waitFor(() => expect(exportButton.isConnected).toBe(false), WAIT);
      await waitFor(
        () =>
          expect(document.activeElement).toBe(
            within(row).getByRole("button", { name: /^Make template/ }),
          ),
        WAIT,
      );
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );

  test(
    "keeps a focus that the user moved elsewhere",
    async () => {
      const { exportButton } = await renderSnapshotRow();
      act(() => exportButton.focus());
      fireEvent.click(exportButton);
      const tab = screen.getByRole("radio", { name: /^Templates \(/ });
      act(() => tab.focus());
      await waitFor(() => expect(exportButton.isConnected).toBe(false), WAIT);
      expect(document.activeElement).toBe(tab);
    },
    TEST_SETUP_MS + 2 * WAIT.timeout,
  );
});
