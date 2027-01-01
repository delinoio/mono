// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { SnapshotState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type ListSnapshotsResponse,
  ListSnapshotsResponseSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  focusManager,
  type InfiniteData,
  QueryClient,
} from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { POLL_INTERVAL_MS } from "./api.ts";
import { shortIdText } from "./components/ui.tsx";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { snapshotListOptions } from "./snapshot-lists.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
} from "./test-support.tsx";

const WAIT = { timeout: 10_000 };
const SNAPSHOTS = `/orgs/${MOCK_IDS.acme}/snapshots`;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  focusManager.setFocused(undefined);
});

/** Records each request message per method name on top of the mock API. */
function recordingTransport(mock: Transport = createMockTransport()) {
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
  openerName: string | RegExp = /^Make template/,
) {
  renderConsole(SNAPSHOTS, { transport, queryClient });
  // Find outside act: a findBy wait inside act logs act warnings.
  const opener = await screen.findByRole("button", { name: openerName }, WAIT);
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

const UNAVAILABLE = "The source snapshot is no longer available for templates.";

/** The management snapshot list of the mock organization. */
function managementList(transport: Transport, queryClient: QueryClient) {
  const queryKey = snapshotListOptions(
    transport,
    MOCK_IDS.acme,
    "management",
  ).queryKey;
  const data =
    queryClient.getQueryData<InfiniteData<ListSnapshotsResponse>>(queryKey)!;
  const selectedId = data.pages[0]!.snapshots[0]!.snapshotId;
  /** Caches a read that omits every row and ends with `nextPageToken`. */
  const omitSource = (nextPageToken: string) =>
    queryClient.setQueryData<InfiniteData<ListSnapshotsResponse>>(queryKey, {
      pageParams: [""],
      pages: [
        { ...data.pages[0]!, snapshots: [], nextPageToken },
      ] as ListSnapshotsResponse[],
    });
  return { queryKey, selectedId, omitSource };
}

function createButton(dialog: HTMLElement) {
  return within(dialog).getByRole<HTMLButtonElement>("button", {
    name: "Create template",
  });
}

function testQueryClient(staleTime: number = Number.POSITIVE_INFINITY) {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime },
      mutations: { retry: false },
    },
  });
}

describe("template creation submit guard", () => {
  test(
    "shows the selected source snapshot on open",
    async () => {
      const otherId = "0193a000-0000-7000-8000-0000000000b2";
      const { transport } = recordingTransport(
        createMockTransport({ extraSnapshotIds: [otherId] }),
      );
      const dialog = await openTemplateDialog(
        transport,
        testQueryClient(),
        `Make template from snapshot ${shortIdText(otherId)}`,
      );

      const source = within(dialog).getByText(shortIdText(otherId));
      expect(source.getAttribute("title")).toBe(otherId);
      expect(
        within(dialog).queryByText(shortIdText(MOCK_IDS.snapshot)),
      ).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "shows the full source snapshot ID when snapshot abbreviations collide",
    async () => {
      const sourceId = "01900000-0000-7000-8010-000000001234";
      const otherId = "01900000-0000-7000-8011-000000001234";
      const { transport } = recordingTransport(
        createMockTransport({ extraSnapshotIds: [sourceId, otherId] }),
      );
      const dialog = await openTemplateDialog(
        transport,
        testQueryClient(),
        `Make template from snapshot ${sourceId}`,
      );

      expect(within(dialog).getByText(sourceId)).toBeTruthy();
      expect(within(dialog).queryByText(shortIdText(sourceId))).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );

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

  test(
    "the template name field is disabled while the creation request is pending",
    async () => {
      const held = holdingTransport(["CreateTemplate"]);
      onFixtureTeardown(held.releaseAll);
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(held.transport, queryClient);
      const name = within(dialog).getByRole("textbox", {
        name: "Template name",
      }) as HTMLInputElement;

      await act(async () => {
        fireEvent.click(createButton(dialog));
      });
      await waitFor(() => expect(held.calls.CreateTemplate).toHaveLength(1));
      expect(held.calls.CreateTemplate![0]!.input).toMatchObject({
        name: "Base image",
      });
      expect(name.disabled).toBe(true);
      expect(createButton(dialog).disabled).toBe(true);

      // An edit made while the request runs does not change the submitted name.
      await act(async () => {
        fireEvent.input(name, { target: { value: "New draft" } });
      });
      expect(name.value).toBe("  Base image  ");

      await act(async () => {
        held.calls.CreateTemplate![0]!.settle();
      });
      await settle(100);
      expect(held.calls.CreateTemplate).toHaveLength(1);
      expect(
        screen.queryByRole("dialog", { name: "Make a template" }),
      ).toBeNull();
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a complete read that omits the snapshot stops the request before the dialog rerenders",
    async () => {
      const { transport, requests } = recordingTransport();
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);
      const list = managementList(transport, queryClient);

      await act(async () => {
        list.omitSource("");
        fireEvent.click(createButton(dialog));
      });
      await settle(100);

      expect(requests.CreateTemplate).toBeUndefined();
      expect(within(dialog).getByText(UNAVAILABLE)).toBeTruthy();
      const source = within(dialog).getByText(shortIdText(list.selectedId));
      expect(source.getAttribute("title")).toBe(list.selectedId);
      expect(
        (
          within(dialog).getByRole("textbox", {
            name: "Template name",
          }) as HTMLInputElement
        ).value,
      ).toBe("  Base image  ");
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "an incomplete read that omits the snapshot does not stop the request",
    async () => {
      const { transport, requests } = recordingTransport();
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);
      const list = managementList(transport, queryClient);

      await act(async () => {
        list.omitSource("next");
        fireEvent.click(createButton(dialog));
      });
      await settle(100);

      expect(requests.CreateTemplate).toHaveLength(1);
      expect(requests.CreateTemplate![0]).toMatchObject({
        snapshotId: list.selectedId,
        name: "Base image",
      });
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "a read that omits the snapshot does not stop the request while a refresh is pending",
    async () => {
      const held = holdingTransport(["ListSnapshots"], () => holding);
      let holding = false;
      const { transport, requests } = recordingTransport(held.transport);
      onFixtureTeardown(held.releaseAll);
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);
      const list = managementList(transport, queryClient);

      holding = true;
      await act(async () => {
        void queryClient.refetchQueries({ queryKey: list.queryKey });
      });
      await act(async () => {
        list.omitSource("");
        fireEvent.click(createButton(dialog));
      });
      await settle(100);

      expect(requests.CreateTemplate).toHaveLength(1);
    },
    TEST_SETUP_MS + 10_000,
  );

  test(
    "refreshes the snapshot inventory after not_found and blocks resubmission with the draft kept",
    async () => {
      const mock = createMockTransport({ templateFixtures: [] });
      const requests: Record<string, unknown[]> = {};
      let sourceRemoved = false;
      const transport: Transport = {
        ...mock,
        async unary(method, signal, timeout, header, input, contextValues) {
          (requests[method.name] ??= []).push(input);
          if (method.name === "CreateTemplate") {
            throw new ConnectError("snapshot not found", Code.NotFound);
          }
          const response = await mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
          if (sourceRemoved && method.name === "ListSnapshots") {
            const message = create(ListSnapshotsResponseSchema, {
              snapshots: [],
              nextPageToken: "",
            }) as unknown as typeof response.message;
            return { ...response, message };
          }
          return response;
        },
      };
      // A zero stale time makes the next window-focus read the list again.
      const dialog = await openTemplateDialog(transport, testQueryClient(0));
      const name = within(dialog).getByRole<HTMLInputElement>("textbox", {
        name: "Template name",
      });
      const listReads = () => requests.ListSnapshots?.length ?? 0;
      expect(listReads()).toBe(1);

      sourceRemoved = true;
      await act(async () => {
        fireEvent.click(createButton(dialog));
      });
      await waitFor(() => expect(listReads()).toBe(2), WAIT);
      expect(
        await within(dialog).findByText(UNAVAILABLE, {}, WAIT),
      ).toBeTruthy();
      expect(
        within(dialog).queryByText(
          "This item was not found, or you no longer have access to it.",
        ),
      ).toBeNull();
      expect(requests.CreateTemplate).toHaveLength(1);
      expect(createButton(dialog).disabled).toBe(true);
      expect(name.value).toBe("  Base image  ");
      expect(
        screen.queryByRole("button", {
          name: `Make template from snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
          hidden: true,
        }),
      ).toBeNull();

      // No poll or repeated Enter sends another request.
      await settle(POLL_INTERVAL_MS + 100);
      await act(async () => {
        fireEvent.submit(name.closest("form")!);
      });
      await settle(100);
      expect(requests.CreateTemplate).toHaveLength(1);
      expect(listReads()).toBe(2);

      // A stale window-focus refresh reads the inventory again and keeps the
      // source unavailable and the draft.
      await act(async () => {
        focusManager.setFocused(false);
        focusManager.setFocused(true);
      });
      await waitFor(() => expect(listReads()).toBe(3), WAIT);
      await settle(100);
      expect(within(dialog).getByText(UNAVAILABLE)).toBeTruthy();
      expect(name.value).toBe("  Base image  ");
      await act(async () => {
        fireEvent.submit(name.closest("form")!);
      });
      await settle(100);
      expect(requests.CreateTemplate).toHaveLength(1);
    },
    TEST_SETUP_MS + 20_000,
  );

  test(
    "a failed refresh keeps the last confirmed READY source",
    async () => {
      let failing = false;
      const mock = createMockTransport();
      const { transport, requests } = recordingTransport({
        ...mock,
        async unary(method, ...rest) {
          if (failing && method.name === "ListSnapshots") {
            throw new ConnectError("the refresh failed", Code.Unavailable);
          }
          return mock.unary(method, ...rest);
        },
      });
      const queryClient = testQueryClient();
      const dialog = await openTemplateDialog(transport, queryClient);
      const list = managementList(transport, queryClient);

      failing = true;
      await act(async () => {
        await queryClient.refetchQueries({ queryKey: list.queryKey });
      });
      await act(async () => {
        fireEvent.click(createButton(dialog));
      });
      await settle(100);

      expect(within(dialog).queryByText(UNAVAILABLE)).toBeNull();
      expect(requests.CreateTemplate).toHaveLength(1);
      expect(requests.CreateTemplate![0]).toMatchObject({
        snapshotId: list.selectedId,
      });
    },
    TEST_SETUP_MS + 10_000,
  );
});
