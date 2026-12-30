// SPDX-License-Identifier: Apache-2.0
import { beforeEach, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { SnapshotState } from "@delino/ownsand-protos/v1/common_pb";
import type {
  DeleteSnapshotRequest,
  ListSnapshotsResponse,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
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

const TARGET = `Delete snapshot ${shortIdText(MOCK_IDS.snapshot)}`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

async function start() {
  const mock = createMockTransport();
  const deleteRequests: DeleteSnapshotRequest[] = [];
  let refreshedToken: string | undefined;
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
        const selected = page.snapshots.find(
          ({ snapshotId }) => snapshotId === MOCK_IDS.snapshot,
        );
        if (selected) {
          page.snapshots.push({
            ...selected,
            snapshotId: "018f1234-0000-7000-8000-000000000359",
            state: SnapshotState.CREATING,
          });
        }
        if (refreshedToken !== undefined) {
          page.snapshots = page.snapshots.filter(
            ({ snapshotId }) => snapshotId !== MOCK_IDS.snapshot,
          );
          page.nextPageToken = refreshedToken;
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

  const open = async () => {
    const opener = await screen.findByRole("button", { name: TARGET });
    await act(async () => {
      fireEvent.click(opener);
    });
    const dialog = await screen.findByRole("alertdialog");
    return within(dialog).getByRole("button", { name: "Delete snapshot" });
  };
  const refresh = async (nextPageToken?: string) => {
    refreshedToken = nextPageToken;
    await act(async () => {
      await queryClient.refetchQueries({ queryKey, exact: true });
    });
  };
  return { open, refresh, queryClient, queryKey, deleteRequests };
}

test(
  "a complete snapshot refresh dismisses deletion and clears its selection",
  async () => {
    const { open, refresh, deleteRequests } = await start();
    await open();

    await refresh("");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByRole("button", { name: TARGET })).toBeNull();
    expect(deleteRequests).toEqual([]);

    await refresh();
    await screen.findByRole("button", { name: TARGET });
    expect(screen.queryByRole("alertdialog")).toBeNull();
  },
  TEST_SETUP_MS + 30_000,
);

test(
  "a click before React renders the missing snapshot sends no deletion",
  async () => {
    const { open, queryClient, queryKey, deleteRequests } = await start();
    const confirm = await open();

    await act(async () => {
      queryClient.setQueryData<InfiniteData<ListSnapshotsResponse>>(
        queryKey,
        (data) =>
          data && {
            ...data,
            pages: data.pages.map((page) => ({
              ...page,
              snapshots: page.snapshots.filter(
                ({ snapshotId }) => snapshotId !== MOCK_IDS.snapshot,
              ),
            })),
          },
      );
      // The cached list has already changed while the old button is still live.
      expect(confirm.isConnected).toBe(true);
      fireEvent.click(confirm);
    });

    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(deleteRequests).toEqual([]);
  },
  TEST_SETUP_MS + 30_000,
);

test(
  "a snapshot missing from an incomplete list can still be confirmed",
  async () => {
    const { open, refresh, deleteRequests } = await start();
    const confirm = await open();

    await refresh("next");
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: TARGET })).toBeNull(),
    );
    expect(confirm.isConnected).toBe(true);
    expect(deleteRequests).toEqual([]);

    await act(async () => {
      fireEvent.click(confirm);
    });
    await waitFor(() => expect(deleteRequests).toHaveLength(1));
    expect(deleteRequests[0]).toMatchObject({
      organizationId: MOCK_IDS.acme,
      snapshotId: MOCK_IDS.snapshot,
    });
  },
  TEST_SETUP_MS + 30_000,
);
