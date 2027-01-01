// SPDX-License-Identifier: Apache-2.0
import { beforeEach, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { SnapshotExportState } from "@delino/ownsand-protos/v1/common_pb";
import type {
  DeleteSnapshotRequest,
  ListSnapshotsResponse,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { shortIdText } from "./components/ui.tsx";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { snapshotListOptions } from "./snapshot-lists.ts";
import { TEST_SETUP_MS, renderConsole } from "./test-support.tsx";

const EXPORTING_SNAPSHOT = "0193a000-0000-7000-8000-0000000000d2";
const EXPORTED_SNAPSHOT = "0193a000-0000-7000-8000-0000000000d3";

const BASE_DESCRIPTION =
  "Delete its templates first. Sandboxes made from it keep running.";
const EXPORTING_DESCRIPTION =
  "Delete its templates first. Deleting this snapshot cancels its in-progress export. Sandboxes made from it keep running.";
const EXPORTED_DESCRIPTION =
  "Delete its templates first. Deleting this snapshot also removes its exported copy from remote storage. Sandboxes made from it keep running.";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

async function start() {
  const mock = createMockTransport({
    extraSnapshotIds: [EXPORTING_SNAPSHOT, EXPORTED_SNAPSHOT],
  });
  const exportStates = new Map<string, SnapshotExportState>([
    [MOCK_IDS.snapshot, SnapshotExportState.NOT_EXPORTED],
    [EXPORTING_SNAPSHOT, SnapshotExportState.EXPORTING],
    [EXPORTED_SNAPSHOT, SnapshotExportState.EXPORTED],
  ]);
  const deleteRequests: DeleteSnapshotRequest[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === "DeleteSnapshot") {
        deleteRequests.push(input as DeleteSnapshotRequest);
      }
      const response = await mock.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (method.name === "ListSnapshots") {
        const page = response.message as ListSnapshotsResponse;
        for (const snapshot of page.snapshots) {
          const exportState = exportStates.get(snapshot.snapshotId);
          if (exportState !== undefined) snapshot.exportState = exportState;
        }
      }
      return response;
    },
  };
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const { queryKey } = snapshotListOptions(
    transport,
    MOCK_IDS.acme,
    "management",
  );
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport, queryClient });

  const open = async (snapshotId: string) => {
    const opener = await screen.findByRole("button", {
      name: `Delete snapshot ${shortIdText(snapshotId)}`,
    });
    await act(async () => {
      fireEvent.click(opener);
    });
    return screen.findByRole("alertdialog");
  };
  const cancel = async (dialog: HTMLElement) => {
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  };
  const refresh = async () => {
    await act(async () => {
      await queryClient.refetchQueries({ queryKey, exact: true });
    });
  };
  return { open, cancel, refresh, exportStates, deleteRequests };
}

test.each([
  {
    state: "NOT_EXPORTED",
    snapshotId: MOCK_IDS.snapshot,
    description: BASE_DESCRIPTION,
  },
  {
    state: "EXPORTING",
    snapshotId: EXPORTING_SNAPSHOT,
    description: EXPORTING_DESCRIPTION,
  },
  {
    state: "EXPORTED",
    snapshotId: EXPORTED_SNAPSHOT,
    description: EXPORTED_DESCRIPTION,
  },
])(
  "describes how deleting a $state snapshot affects its export",
  async ({ description, snapshotId }) => {
    const { open, cancel, deleteRequests } = await start();
    const dialog = await open(snapshotId);
    expect(within(dialog).getByText(description)).toBeTruthy();
    await cancel(dialog);
    expect(deleteRequests).toEqual([]);
  },
  TEST_SETUP_MS + 30_000,
);

test(
  "updates the deletion warning when a refresh changes the export state",
  async () => {
    const { open, cancel, refresh, exportStates, deleteRequests } =
      await start();
    const dialog = await open(EXPORTING_SNAPSHOT);
    expect(within(dialog).getByText(EXPORTING_DESCRIPTION)).toBeTruthy();

    exportStates.set(EXPORTING_SNAPSHOT, SnapshotExportState.EXPORTED);
    await refresh();
    await waitFor(() =>
      expect(within(dialog).getByText(EXPORTED_DESCRIPTION)).toBeTruthy(),
    );
    expect(screen.getAllByRole("alertdialog")).toHaveLength(1);

    await cancel(dialog);
    expect(deleteRequests).toEqual([]);
  },
  TEST_SETUP_MS + 30_000,
);
