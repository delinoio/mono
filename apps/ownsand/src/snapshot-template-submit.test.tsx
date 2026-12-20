// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import type { Transport } from "@connectrpc/connect";
import { SnapshotState } from "@delino/ownsand-protos/v1/common_pb";
import { type ListSnapshotsResponse } from "@delino/ownsand-protos/v1/snapshot_pb";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { snapshotListOptions } from "./snapshot-lists.ts";
import { TEST_SETUP_MS, renderConsole, settle } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SNAPSHOTS = `/orgs/${MOCK_IDS.acme}/snapshots`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** Records each request message per method name on top of the mock API. */
function recordingTransport() {
  const mock = createMockTransport();
  const requests: Record<string, unknown[]> = {};
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      (requests[method.name] ??= []).push(input);
      return mock.unary(method, signal, timeout, header, input, contextValues);
    },
  };
  return { transport, requests };
}

async function openTemplateDialog(
  transport: Transport,
  queryClient: QueryClient,
) {
  renderConsole(SNAPSHOTS, { transport, queryClient });
  // Find outside act: a findBy wait inside act logs act warnings.
  const opener = await screen.findByRole(
    "button",
    { name: /^Make template/ },
    WAIT,
  );
  await act(async () => {
    fireEvent.click(opener);
  });
  const dialog = await screen.findByRole(
    "dialog",
    { name: "Make a template" },
    WAIT,
  );
  await act(async () => {
    fireEvent.input(
      within(dialog).getByRole("textbox", { name: "Template name" }),
      { target: { value: "  Base image  " } },
    );
  });
  await settle();
  return dialog;
}

function testQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
}

describe("template creation submit guard", () => {
  test(
    "a cached snapshot that is no longer READY stops the request before the dialog rerenders",
    async () => {
      const { transport, requests } = recordingTransport();
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);

      const queryKey = snapshotListOptions(
        transport,
        MOCK_IDS.acme,
        "management",
      ).queryKey;
      const cached =
        queryClient.getQueryData<InfiniteData<ListSnapshotsResponse>>(queryKey);
      expect(cached).toBeDefined();
      expect(cached!.pages[0]!.snapshots[0]!.state).toBe(SnapshotState.READY);

      // The cache write and the click run in one turn, so no render happens
      // between them and only the submit-time read can see the new state.
      await act(async () => {
        queryClient.setQueryData<InfiniteData<ListSnapshotsResponse>>(
          queryKey,
          {
            ...cached!,
            pages: cached!.pages.map((page) => ({
              ...page,
              snapshots: page.snapshots.map((snapshot) => ({
                ...snapshot,
                state: SnapshotState.FAILED,
              })),
            })) as ListSnapshotsResponse[],
          },
        );
        fireEvent.click(
          within(dialog).getByRole("button", { name: "Create template" }),
        );
      });
      await settle(100);

      expect(requests.CreateTemplate).toBeUndefined();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a READY snapshot sends one request with the selected ID and the trimmed name",
    async () => {
      const { transport, requests } = recordingTransport();
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);

      const queryKey = snapshotListOptions(
        transport,
        MOCK_IDS.acme,
        "management",
      ).queryKey;
      const selectedId =
        queryClient.getQueryData<InfiniteData<ListSnapshotsResponse>>(queryKey)
          ?.pages[0]?.snapshots[0]?.snapshotId;
      expect(selectedId).toBeDefined();

      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", { name: "Create template" }),
        );
      });
      await settle(100);

      expect(requests.CreateTemplate).toHaveLength(1);
      expect(requests.CreateTemplate![0]).toMatchObject({
        organizationId: MOCK_IDS.acme,
        snapshotId: selectedId,
        name: "Base image",
      });
    },
    TEST_SETUP_MS + 10_000,
  );
});
