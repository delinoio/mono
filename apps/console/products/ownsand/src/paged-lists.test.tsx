// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
} from "@connectrpc/connect-query";
import { ApiKeyService } from "@delino/ownsand-protos/v1/api_key_pb";
import {
  type CreateEnrollmentTokenResponse,
  CreateEnrollmentTokenResponseSchema,
  DeviceService,
  type EnrollmentToken,
} from "@delino/ownsand-protos/v1/device_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import type { CreateSandboxRequest } from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  Role,
  SnapshotExportState,
  SnapshotState,
} from "@delino/ownsand-protos/v1/common_pb";
import {
  type Invitation,
  type ListInvitationsRequest,
  type ListInvitationsResponse,
  type ListMembersResponse,
  MemberService,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  type ListSnapshotsResponse,
  type ListTemplatesRequest,
  SnapshotService,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { clone, isMessage } from "@bufbuild/protobuf";
import { InfiniteQueryObserver, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { shortIdText } from "./components/ui.tsx";
import { createQueryClient, invalidateServices } from "./api.ts";
import { MOCK_IDS, createMockTransport } from "./mock/mock-api.ts";
import { snapshotListOptions, templateListOptions } from "./snapshot-lists.ts";
import {
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  fullListRefresh,
  holdingTransport,
  onFixtureTeardown,
  renderConsole,
  settle,
  trackQueryClient,
} from "./test-support.tsx";

/**
 * The longest wait for one condition. The console renders a list of more than
 * 200 rows several times in these tests, which takes seconds on a loaded CI
 * runner, so a wait that ends on its own condition needs far more than the
 * one second that Testing Library allows by default.
 */
const WAIT_MS = 20_000;
const WAIT = { timeout: WAIT_MS };

/** The timeout of a test that renders a list of more than one page. */
const LONG_LIST_TEST_TIMEOUT_MS = 60_000;

/**
 * Rows that a test adds to the Acme organization after the seeded one. The
 * seeded row and these fill the first page of 200 rows and put one row on the
 * second page, the least that exercises a continuation token.
 */
const EXTRA_ROWS = 200;
const ALL_ROWS = EXTRA_ROWS + 1;
const FIRST_PAGE_ROWS = 200;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  // The toaster is module state outside the rendered tree.
  toast.dismiss();
  rs.useRealTimers();
});

/**
 * Records the `page_token` of every request of the method. While
 * `state.failLaterPages` is set, every request that has a token (every page
 * after the first one) fails with `unavailable`. While
 * `state.rejectNextLaterPage` is set, the next request that has a token
 * fails with `invalid_argument`, as a server does for a stale token, and the
 * flag clears. While `state.hold` is set, a request waits for it before it
 * reaches the mock.
 */
function pagedTransport(method: string, mock: Transport) {
  const state = {
    tokens: [] as string[],
    failLaterPages: false,
    rejectNextLaterPage: false,
    hold: null as Promise<void> | null,
  };
  const transport: Transport = {
    ...mock,
    async unary(m, ...rest) {
      if (m.name === method) {
        const token = (rest[3] as { pageToken: string }).pageToken;
        state.tokens.push(token);
        if (state.failLaterPages && token !== "") {
          throw new ConnectError("the page failed", Code.Unavailable);
        }
        if (state.rejectNextLaterPage && token !== "") {
          state.rejectNextLaterPage = false;
          throw new ConnectError(
            "the page token is invalid",
            Code.InvalidArgument,
          );
        }
        await state.hold;
      }
      return mock.unary(m, ...rest);
    },
  };
  return { transport, state };
}

const itemsOf = (name: string) =>
  within(screen.getByRole("list", { name })).getAllByRole("listitem");

/** Waits until the list holds exactly `count` rows, then returns them. */
async function waitForRows(name: string, count: number) {
  await waitFor(() => expect(itemsOf(name)).toHaveLength(count), WAIT);
  return itemsOf(name);
}

/** Selects a segment of a list filter, named with its row count. */
async function selectSegment(name: string) {
  const segment = await screen.findByRole("radio", { name }, WAIT);
  await act(async () => {
    fireEvent.click(segment);
  });
  expect(segment.getAttribute("aria-checked")).toBe("true");
}

/**
 * Makes the first page of the method announce a later page that fails with
 * `unavailable`, so the loaded rows are an incomplete list.
 */
function withFailingLaterPage(method: string, mock: Transport): Transport {
  return {
    ...mock,
    async unary(m, signal, timeout, header, input, contextValues) {
      const call = () =>
        mock.unary(m, signal, timeout, header, input, contextValues);
      if (m.name !== method) return call();
      if ((input as { pageToken: string }).pageToken !== "") {
        throw new ConnectError("the page failed", Code.Unavailable);
      }
      const response = await call();
      return {
        ...response,
        message: { ...response.message, nextPageToken: "page-2" },
      };
    },
  };
}

describe("snapshot source lists", () => {
  // The mock returns a token after every full page, including the last full
  // page. Use one row per response here to exercise that rule with two rows.
  function sourcePages() {
    const mock = createMockTransport({ extraSnapshots: 1 });
    const state = {
      laterSnapshotError: undefined as Code | undefined,
      laterSnapshotState: SnapshotState.READY,
      secondPageToken: "",
      tokens: [] as string[],
    };
    const transport: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name !== "ListSnapshots") {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        const request = input as typeof input & { pageToken: string };
        state.tokens.push(request.pageToken);
        if (request.pageToken && state.laterSnapshotError !== undefined) {
          throw new ConnectError(
            "Could not load snapshots",
            state.laterSnapshotError,
          );
        }
        const response = await mock.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageSize: 1 },
          contextValues,
        );
        const message = response.message as unknown as ListSnapshotsResponse;
        if (!request.pageToken || message.snapshots.length === 0) {
          return response;
        }
        state.secondPageToken = message.nextPageToken;
        const duplicate = {
          ...message.snapshots[0]!,
          state: state.laterSnapshotState,
        };
        return {
          ...response,
          message: { ...response.message, snapshots: [duplicate, duplicate] },
        };
      },
    };
    return { transport, state };
  }

  const showMore = () =>
    screen.getByRole("button", { name: "Show more snapshots" });

  test(
    "retries the same token, shows an ID once and stops after an empty last page",
    async () => {
      const { transport, state } = sourcePages();
      state.laterSnapshotError = Code.Unavailable;
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
      await waitForRows("Snapshots", 1);
      fireEvent.click(showMore());

      const retry = await screen.findByRole("button", { name: "Try again" });
      expect(itemsOf("Snapshots")).toHaveLength(1);
      state.laterSnapshotError = undefined;
      fireEvent.click(retry);
      await waitForRows("Snapshots", 2);
      const [, firstPageToken] = state.tokens;
      const { secondPageToken } = state;
      expect(state.tokens).toEqual(["", firstPageToken, firstPageToken]);
      expect(firstPageToken).toBeTruthy();
      expect(secondPageToken).not.toBe("");

      fireEvent.click(showMore());
      await waitFor(() =>
        expect(
          screen.queryByRole("button", { name: "Show more snapshots" }),
        ).toBeNull(),
      );
      expect(itemsOf("Snapshots")).toHaveLength(2);
      expect(state.tokens).toEqual([
        "",
        firstPageToken,
        firstPageToken,
        secondPageToken,
      ]);
    },
    2 * WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test.each([
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const)(
    "removes management rows and their continuation after terminal status %s",
    async (code, notice) => {
      const { transport, state } = sourcePages();
      state.laterSnapshotError = code;
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, { transport });
      await waitForRows("Snapshots", 1);
      fireEvent.click(showMore());

      await waitFor(() => {
        expect(screen.queryByRole("list", { name: "Snapshots" })).toBeNull();
        expect(
          screen.queryByRole("button", { name: "Show more snapshots" }),
        ).toBeNull();
      });
      expect(screen.getByText(notice)).toBeTruthy();
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
      await waitForRows("Templates", 1);
      expect(itemsOf("Templates")).toHaveLength(1);
    },
    2 * WAIT.timeout + DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test("updates the selected snapshot label when a later page introduces a collision", async () => {
    const firstId = "0194993a-5800-7000-8000-00000000abcd";
    const secondId = "0194993a-5800-7001-8000-00000000abcd";
    const mock = createMockTransport({ extraSnapshotIds: [firstId, secondId] });
    let releaseContinuation!: () => void;
    const continuation = new Promise<void>((resolve) => {
      releaseContinuation = resolve;
    });
    const createdSources: unknown[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name === "CreateSandbox") {
          createdSources.push((input as CreateSandboxRequest).source?.source);
        }
        if (method.name === "ListSnapshots") {
          const request = input as typeof input & { pageToken: string };
          if (request.pageToken) await continuation;
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            { ...request, pageSize: 2 },
            contextValues,
          );
        }
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, { transport });
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
    const select = await screen.findByRole("combobox", { name: "Source" });
    const shortLabel = /^Snapshot 0194993a…abcd · /;
    const fullLabel = (id: string) => new RegExp(`^Snapshot ${id} · `);
    try {
      fireEvent.click(select);
      fireEvent.click(await screen.findByRole("option", { name: shortLabel }));
      expect(select.textContent).toMatch(shortLabel);

      await act(async () => releaseContinuation());
      await waitFor(() =>
        expect(select.textContent).toMatch(fullLabel(firstId)),
      );
      fireEvent.click(select);
      expect(
        screen.getByRole("option", { name: fullLabel(firstId) }),
      ).toBeTruthy();
      expect(
        screen.getByRole("option", { name: fullLabel(secondId) }),
      ).toBeTruthy();
      fireEvent.keyDown(select, { key: "Escape" });
      fireEvent.click(screen.getByRole("button", { name: "Create" }));
      await waitFor(() =>
        expect(createdSources).toEqual([
          { case: "snapshotId", value: firstId },
        ]),
      );
    } finally {
      releaseContinuation();
    }
  });

  test("offers a later snapshot once it becomes ready after invalidation", async () => {
    const { transport, state } = sourcePages();
    state.laterSnapshotState = SnapshotState.CREATING;
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/sandboxes`, {
      transport,
      queryClient,
    });
    fireEvent.click(
      await screen.findByRole("button", { name: "Create sandbox" }),
    );
    await waitFor(() => expect(state.tokens).toHaveLength(3));
    const source = await screen.findByRole("combobox", { name: "Source" });
    fireEvent.click(source);
    expect(
      await screen.findAllByRole("option", { name: /^Snapshot / }),
    ).toHaveLength(1);

    state.laterSnapshotState = SnapshotState.READY;
    await act(async () => {
      await invalidateServices(queryClient, SnapshotService);
    });
    await waitFor(() =>
      expect(
        screen.getAllByRole("option", { name: /^Snapshot / }),
      ).toHaveLength(2),
    );
    expect(state.tokens).toHaveLength(6);
  });
});

describe("template creation and management pages", () => {
  const templateName = "review-template";
  const formTitle = "Make a template";

  function renderTemplates({ holdFirstPage = false, pageSize = 200 } = {}) {
    const mock = createMockTransport();
    const requests: ListTemplatesRequest[] = [];
    let releaseFirstPage!: () => void;
    const firstPage = new Promise<void>((resolve) => {
      releaseFirstPage = resolve;
    });
    const state = { firstPageDelivered: false };
    const held = holdingTransport(["CreateTemplate"], () => true, {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name !== "ListTemplates") {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        const request = input as typeof input & ListTemplatesRequest;
        requests.push(request);
        if (holdFirstPage && requests.length === 1) {
          // Deliver a pre-create response even if its request was cancelled.
          await firstPage;
          const response = await mock.unary(
            method,
            undefined,
            timeout,
            header,
            request,
            contextValues,
          );
          state.firstPageDelivered = true;
          return {
            ...response,
            message: { ...response.message, templates: [], nextPageToken: "" },
          };
        }
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageSize },
          contextValues,
        );
      },
    });
    onFixtureTeardown(() => {
      held.releaseAll();
      releaseFirstPage();
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
      transport: held.transport,
    });
    return { ...held, requests, state, releaseFirstPage };
  }

  async function openForm(name: string) {
    fireEvent.click(
      await screen.findByRole("button", { name: /^Make template/ }),
    );
    const form = await screen.findByRole("dialog", { name: formTitle });
    fireEvent.input(
      within(form).getByRole("textbox", { name: "Template name" }),
      {
        target: { value: name },
      },
    );
    return form;
  }

  const submit = (form: HTMLElement) =>
    fireEvent.click(
      within(form).getByRole("button", { name: "Create template" }),
    );
  const deleteAction = () =>
    screen.findByRole("button", { name: /^Delete template review-template / });

  test.each([false, true])(
    "restarts an uncached first page before its stale response arrives (dismissed: %s)",
    async (dismissed) => {
      const { calls, requests, releaseFirstPage } = renderTemplates({
        holdFirstPage: true,
      });
      const form = await openForm(templateName);
      submit(form);
      await waitFor(() => expect(calls.CreateTemplate).toHaveLength(1));
      expect(requests).toHaveLength(1);
      let newerForm: HTMLElement | undefined;
      if (dismissed) {
        fireEvent.keyDown(form, { key: "Escape" });
        await waitFor(() =>
          expect(screen.queryByRole("dialog", { name: formTitle })).toBeNull(),
        );
        newerForm = await openForm("another-template");
      }
      await act(async () => calls.CreateTemplate![0]!.settle());
      if (newerForm) {
        expect(screen.getByRole("dialog", { name: formTitle })).toBe(newerForm);
        fireEvent.keyDown(newerForm, { key: "Escape" });
      }
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
      await deleteAction();
      expect(
        requests.map(({ organizationId, pageSize, pageToken }) => [
          organizationId,
          pageSize,
          pageToken,
        ]),
      ).toEqual([
        [MOCK_IDS.acme, 200, ""],
        [MOCK_IDS.acme, 200, ""],
      ]);

      await act(async () => releaseFirstPage());
      expect(await deleteAction()).toBeTruthy();
      expect(screen.queryByRole("dialog", { name: formTitle })).toBeNull();
    },
  );

  test("shows the failure in the current form without refreshing the first page", async () => {
    const { calls, requests, releaseFirstPage } = renderTemplates({
      holdFirstPage: true,
    });
    const form = await openForm(templateName);
    submit(form);
    await waitFor(() => expect(calls.CreateTemplate).toHaveLength(1));
    await act(async () => {
      calls.CreateTemplate![0]!.settle(
        new ConnectError("Template creation failed", Code.InvalidArgument),
      );
    });
    expect(
      await within(form).findByText("Template creation failed"),
    ).toBeTruthy();
    await act(async () => releaseFirstPage());
    fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
    expect(await screen.findByText("No templates")).toBeTruthy();
    expect(requests).toHaveLength(1);
  });

  test(
    "refreshes cached templates from the first page and keeps the continuation",
    async () => {
      const { calls, requests } = renderTemplates({ pageSize: 1 });
      fireEvent.click(
        await screen.findByRole("radio", { name: /^Templates \(/ }),
      );
      await waitForRows("Templates", 1);
      fireEvent.click(screen.getByRole("radio", { name: /^Snapshots \(/ }));
      const form = await openForm(templateName);
      submit(form);
      await waitFor(() => expect(calls.CreateTemplate).toHaveLength(1));
      await act(async () => calls.CreateTemplate![0]!.settle());
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: formTitle })).toBeNull(),
      );
      expect(requests.map(({ pageToken }) => pageToken)).toEqual(["", ""]);
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
      await waitForRows("Templates", 1);
      expect(itemsOf("Templates")).toHaveLength(1);
      fireEvent.click(
        screen.getByRole("button", { name: "Show more templates" }),
      );
      expect(await deleteAction()).toBeTruthy();
      expect(requests).toHaveLength(3);
      expect(requests[2]!.pageToken).not.toBe("");
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

describe("snapshot and template writes with an uncached picker list", () => {
  /** The part of a picker list observer that these tests read. */
  interface PickerObserver {
    subscribe(listener: () => void): () => void;
    hasListeners(): boolean;
    getCurrentResult(): {
      isSuccess: boolean;
      fetchStatus: string;
      data?: { pages: unknown[] };
    };
  }

  /**
   * Holds the first request of one list method, which is the picker list that
   * a test observes before it renders the console. The held response is read
   * before the write, so it stays stale when its request is released late.
   */
  function heldPickerList(
    list: "ListSnapshots" | "ListTemplates",
    mockOptions: Parameters<typeof createMockTransport>[0] = {},
  ) {
    const mock = createMockTransport(mockOptions);
    const requests: unknown[] = [];
    let releaseStale!: () => void;
    const staleReleased = new Promise<void>((resolve) => {
      releaseStale = resolve;
    });
    const state = { staleDelivered: false };
    const listing: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name !== list) {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        requests.push(input);
        if (requests.length > 1) {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        // Deliver the pre-write response even if its request was cancelled.
        const response = await mock.unary(
          method,
          undefined,
          timeout,
          header,
          input,
          contextValues,
        );
        const message = clone(method.output, response.message);
        await staleReleased;
        state.staleDelivered = true;
        return { ...response, message };
      },
    };
    const held = holdingTransport(
      ["DeleteSnapshot", "ExportSnapshot", "DeleteTemplate"],
      () => true,
      listing,
    );
    onFixtureTeardown(() => {
      held.releaseAll();
      releaseStale();
    });
    const queryClient = trackQueryClient(createQueryClient());
    const picker: PickerObserver =
      list === "ListSnapshots"
        ? new InfiniteQueryObserver(
            queryClient,
            snapshotListOptions(held.transport, MOCK_IDS.acme, "picker"),
          )
        : new InfiniteQueryObserver(
            queryClient,
            templateListOptions(held.transport, MOCK_IDS.acme, "picker"),
          );
    return { ...held, queryClient, picker, requests, state, releaseStale };
  }

  const press = (button: HTMLElement) =>
    act(async () => {
      fireEvent.click(button);
    });

  const pickerIds = (
    picker: ReturnType<typeof heldPickerList>["picker"],
    list: "ListSnapshots" | "ListTemplates",
  ) =>
    (picker.getCurrentResult().data?.pages ?? []).flatMap((page) =>
      list === "ListSnapshots"
        ? (page as ListSnapshotsResponse).snapshots.map((s) => s.snapshotId)
        : (
            page as unknown as { templates: { templateId: string }[] }
          ).templates.map((t) => t.templateId),
    );

  async function startWithHeldPicker(
    fixture: ReturnType<typeof heldPickerList>,
    tab?: "templates",
  ) {
    onFixtureTeardown(fixture.picker.subscribe(() => {}));
    await waitFor(() => expect(fixture.requests).toHaveLength(1));
    renderConsole(
      tab
        ? `/orgs/${MOCK_IDS.acme}/snapshots?tab=${tab}`
        : `/orgs/${MOCK_IDS.acme}/snapshots`,
      {
        transport: fixture.transport,
        queryClient: fixture.queryClient,
      },
    );
  }

  /**
   * Requires the picker to hold the result of a read that started after the
   * write while the stale response is still held, then releases that response
   * and requires the result to stay. A replacement read that waits for the
   * stale response fails the first check.
   */
  async function expectRefreshedBeforeStaleRelease(
    fixture: ReturnType<typeof heldPickerList>,
    expectRefreshed: () => void,
  ) {
    await waitFor(() => {
      const result = fixture.picker.getCurrentResult();
      expect(result.isSuccess).toBe(true);
      expect(result.fetchStatus).toBe("idle");
      expectRefreshed();
    }, WAIT);
    expect(fixture.state.staleDelivered).toBe(false);

    await act(async () => fixture.releaseStale());
    await settle(60);
    expect(fixture.state.staleDelivered).toBe(true);
    expectRefreshed();
  }

  test.each([false, true])(
    "template deletion restarts an uncached picker read (dismissed: %s)",
    async (dismissed) => {
      const fixture = heldPickerList("ListTemplates");
      await startWithHeldPicker(fixture, "templates");
      await press(
        await screen.findByRole("button", {
          name: /^Delete template node-24-toolchain /,
        }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await press(
        within(dialog).getByRole("button", { name: "Delete template" }),
      );
      await waitFor(() => expect(fixture.calls.DeleteTemplate).toHaveLength(1));
      if (dismissed) {
        fireEvent.keyDown(dialog, { key: "Escape" });
      }
      await act(async () => fixture.calls.DeleteTemplate![0]!.settle());
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await expectRefreshedBeforeStaleRelease(fixture, () =>
        expect(pickerIds(fixture.picker, "ListTemplates")).toEqual([]),
      );
      expect(await screen.findByText("No templates")).toBeTruthy();
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test.each([false, true])(
    "snapshot deletion restarts an uncached picker read (dismissed: %s)",
    async (dismissed) => {
      const fixture = heldPickerList("ListSnapshots", { extraSnapshots: 1 });
      await startWithHeldPicker(fixture);
      await waitForRows("Snapshots", 2);
      const extra = (
        await createClient(SnapshotService, fixture.transport).listSnapshots({
          organizationId: MOCK_IDS.acme,
        })
      ).snapshots.find((s) => s.snapshotId !== MOCK_IDS.snapshot)!;
      // The held first request has already read both snapshots.
      await press(
        screen.getByRole("button", {
          name: `Delete snapshot ${shortIdText(extra.snapshotId)}`,
        }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await press(
        within(dialog).getByRole("button", { name: "Delete snapshot" }),
      );
      await waitFor(() => expect(fixture.calls.DeleteSnapshot).toHaveLength(1));
      if (dismissed) {
        fireEvent.keyDown(dialog, { key: "Escape" });
      }
      await act(async () => fixture.calls.DeleteSnapshot![0]!.settle());
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await expectRefreshedBeforeStaleRelease(fixture, () =>
        expect(pickerIds(fixture.picker, "ListSnapshots")).toEqual([
          MOCK_IDS.snapshot,
        ]),
      );
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "snapshot export restarts an uncached picker read",
    async () => {
      const fixture = heldPickerList("ListSnapshots");
      await startWithHeldPicker(fixture);
      await press(
        await screen.findByRole("button", {
          name: `Export snapshot ${shortIdText(MOCK_IDS.snapshot)}`,
        }),
      );
      await waitFor(() => expect(fixture.calls.ExportSnapshot).toHaveLength(1));
      await act(async () => fixture.calls.ExportSnapshot![0]!.settle());
      await expectRefreshedBeforeStaleRelease(fixture, () => {
        const [page] = fixture.picker.getCurrentResult().data!.pages;
        expect(
          (page as ListSnapshotsResponse).snapshots.map((s) => s.exportState),
        ).toEqual([SnapshotExportState.EXPORTED]);
      });
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a cached picker list keeps its pages when a template is deleted",
    async () => {
      // One row per page, so that three templates are on three pages. The
      // template on the last page stays off the first page when one template
      // before it is deleted.
      const mock = createMockTransport({ extraTemplates: 2 });
      const singleRowPages: Transport = {
        ...mock,
        async unary(method, signal, timeout, header, input, contextValues) {
          const request = input as typeof input & ListTemplatesRequest;
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            method.name === "ListTemplates"
              ? { ...request, pageSize: 1 }
              : input,
            contextValues,
          );
        },
      };
      const held = holdingTransport(
        ["DeleteTemplate"],
        () => true,
        singleRowPages,
      );
      onFixtureTeardown(held.releaseAll);
      const queryClient = trackQueryClient(createQueryClient());
      const picker = new InfiniteQueryObserver(
        queryClient,
        templateListOptions(held.transport, MOCK_IDS.acme, "picker"),
      );
      onFixtureTeardown(picker.subscribe(() => {}));
      const cachedIds = () => pickerIds(picker, "ListTemplates");
      await waitFor(() =>
        expect(picker.getCurrentResult().isSuccess).toBe(true),
      );
      while (picker.getCurrentResult().hasNextPage) {
        await act(() => picker.getCurrentResult().fetchNextPage());
      }
      const loaded = cachedIds();
      expect(loaded).toHaveLength(3);
      const [firstPageId] = loaded;
      const laterPageId = loaded[2]!;

      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`, {
        transport: held.transport,
        queryClient,
      });
      await press(
        await screen.findByRole("button", {
          name: /^Delete template node-24-toolchain /,
        }),
      );
      const dialog = await screen.findByRole("alertdialog");
      await press(
        within(dialog).getByRole("button", { name: "Delete template" }),
      );
      await waitFor(() => expect(held.calls.DeleteTemplate).toHaveLength(1));
      expect(
        (held.calls.DeleteTemplate![0]!.input as { templateId: string })
          .templateId,
      ).toBe(firstPageId);
      await act(async () => held.calls.DeleteTemplate![0]!.settle());
      await waitFor(() => {
        expect(picker.getCurrentResult().fetchStatus).toBe("idle");
        expect(cachedIds()).not.toContain(firstPageId);
      }, WAIT);
      expect(cachedIds()).toContain(laterPageId);
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

describe("pending invitations list", () => {
  const name = "Pending invitations";
  const path = `/orgs/${MOCK_IDS.acme}/members`;

  function invitationPages() {
    const userId = "user-admin-jun";
    const mock = createMockTransport({ extraInvitations: 1, userId });
    const state = {
      requests: [] as ListInvitationsRequest[],
      continuationError: undefined as Code | undefined,
    };
    let firstInvitation: Invitation | undefined;
    const transport: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name !== "ListInvitations") {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        const request = input as typeof input & ListInvitationsRequest;
        state.requests.push(request);
        if (request.pageToken && state.continuationError !== undefined) {
          throw new ConnectError(
            "Could not load invitations",
            state.continuationError,
          );
        }
        const response = await mock.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageSize: 1 },
          contextValues,
        );
        const { invitations } =
          response.message as unknown as ListInvitationsResponse;
        if (!request.pageToken) {
          firstInvitation = invitations[0];
        } else if (firstInvitation && invitations.length > 0) {
          return {
            ...response,
            message: {
              ...response.message,
              invitations: [firstInvitation, ...invitations],
            },
          };
        }
        return response;
      },
    };
    return { transport, state, userId };
  }

  test(
    "shows each invitation once and starts a new organization without a cursor",
    async () => {
      const { transport, state, userId } = invitationPages();
      const { organization } = await createClient(
        OrganizationService,
        transport,
      ).createOrganization({ name: "Initech" });
      renderConsole(path, { transport, userId });

      await waitForRows(name, 2);
      await waitFor(() => expect(state.requests).toHaveLength(3));
      expect(state.requests.map((request) => request.pageSize)).toEqual([
        200, 200, 200,
      ]);
      expect(state.requests[0]!.pageToken).toBe("");
      expect(state.requests[1]!.pageToken).not.toBe("");
      expect(state.requests[2]!.pageToken).not.toBe("");
      expect(state.requests[2]!.pageToken).not.toBe(
        state.requests[1]!.pageToken,
      );
      expect(
        screen.getByRole("button", {
          name: "Revoke Member invitation osi_0000",
        }),
      ).toBeTruthy();

      fireEvent.click(screen.getByRole("combobox", { name: "Organization" }));
      fireEvent.click(await screen.findByRole("option", { name: "Initech" }));

      expect(await screen.findByText("No pending invitations")).toBeTruthy();
      expect(screen.queryByRole("list", { name })).toBeNull();
      expect(state.requests).toHaveLength(4);
      expect(state.requests[3]).toMatchObject({
        organizationId: organization!.organizationId,
        pageToken: "",
      });
    },
    WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test("restarts only the submitted organization's uncached invitation request", async () => {
    const mock = createMockTransport();
    const { organization } = await createClient(
      OrganizationService,
      mock,
    ).createOrganization({ name: "Initech" });
    const otherId = organization!.organizationId;
    const requests: {
      input: ListInvitationsRequest;
      signal?: AbortSignal;
      release(): void;
    }[] = [];
    const transport: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name === "ListInvitations") {
          await new Promise<void>((release) => {
            requests.push({
              input: input as typeof input & ListInvitationsRequest,
              signal,
              release,
            });
          });
        }
        return mock.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      },
    };
    const queryClient = new QueryClient();
    const otherList = new InfiniteQueryObserver(
      queryClient,
      createInfiniteQueryOptions(
        MemberService.method.listInvitations,
        { organizationId: otherId, pageSize: 200, pageToken: "" },
        {
          transport,
          pageParamKey: "pageToken",
          getNextPageParam: (last) => last.nextPageToken || undefined,
        },
      ),
    );
    const unsubscribe = otherList.subscribe(() => {});
    try {
      renderConsole(path, { transport, queryClient });
      await waitFor(() => expect(requests).toHaveLength(2));
      const other = requests.find(
        ({ input }) => input.organizationId === otherId,
      )!;
      const first = requests.find(
        ({ input }) => input.organizationId === MOCK_IDS.acme,
      )!;

      fireEvent.click(screen.getByRole("button", { name: "Invite someone" }));
      fireEvent.click(screen.getByRole("button", { name: "Create link" }));
      await waitFor(() => expect(requests).toHaveLength(3));
      const fresh = requests[2]!;
      expect(fresh.input).toMatchObject({
        organizationId: MOCK_IDS.acme,
        pageSize: 200,
        pageToken: "",
      });
      expect(first.signal?.aborted).toBe(true);
      expect(other.signal?.aborted).toBe(false);

      other.release();
      fresh.release();
      await waitFor(() =>
        expect(otherList.getCurrentResult().isSuccess).toBe(true),
      );
      expect(requests).toHaveLength(3);
    } finally {
      unsubscribe();
      for (const request of requests) request.release();
    }
  });

  test.each([
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ] as const)(
    "hides rows and revoke actions on terminal continuation status %s",
    async (code, message) => {
      const { transport, state, userId } = invitationPages();
      state.continuationError = code;
      renderConsole(path, { transport, userId });

      const region = within(
        await screen.findByRole("region", { name: "Invitations" }),
      );
      expect(await region.findByText(message)).toBeTruthy();
      expect(region.queryByRole("list", { name })).toBeNull();
      expect(region.queryByRole("button", { name: /^Revoke/ })).toBeNull();
      expect(region.queryByText(/Some pending invitations/)).toBeNull();
      if (code === Code.Unauthenticated) {
        expect(
          region.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
      }
      expect(state.requests[1]?.pageToken).toBeTruthy();
    },
  );
});

describe("enrollment tokens list", () => {
  /** A mock whose acme organization holds the seeded token and `EXTRA_ROWS` unused ones. */
  const withTokens = () =>
    createMockTransport({ extraEnrollmentTokens: EXTRA_ROWS });

  test(
    "shows the seeded token from one request of 200 rows",
    async () => {
      const { transport, state } = pagedTransport(
        "ListEnrollmentTokens",
        createMockTransport(),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      expect(await screen.findByText(/ose_91c2/, {}, WAIT)).toBeTruthy();
      // The absence of a second request cannot be awaited; give a request that
      // the console would wrongly send time to arrive.
      await settle(60);
      expect(state.tokens).toEqual([""]);
      expect(itemsOf("Enrollment tokens")).toHaveLength(1);
      expect(screen.queryByText(/Loading more enrollment tokens/)).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the empty state of an organization without tokens",
    async () => {
      const mock = createMockTransport();
      const { organization } = await createClient(
        OrganizationService,
        mock,
      ).createOrganization({ name: "Initech" });
      renderConsole(`/orgs/${organization!.organizationId}/enrollment-tokens`, {
        transport: mock,
      });
      expect(
        await screen.findByText("No enrollment tokens", {}, WAIT),
      ).toBeTruthy();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows no empty state when the Active filter hides only a used token",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: createMockTransport(),
      });
      const [row] = await waitForRows("Enrollment tokens", 1);
      expect(row!.textContent).toContain("ose_91c2");

      await selectSegment("Active (0)");
      expect(screen.queryByText("No enrollment tokens")).toBeNull();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();

      await selectSegment("All tokens (1)");
      expect(itemsOf("Enrollment tokens")[0]!.textContent).toContain(
        "ose_91c2",
      );
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows no empty state when the Active filter hides used, revoked and expired tokens",
    async () => {
      const mock = createMockTransport();
      const client = createClient(DeviceService, mock);
      const createToken = () =>
        client.createEnrollmentToken({
          organizationId: MOCK_IDS.acme,
          ttl: { seconds: 3600n },
        });
      const { token: revoked } = await createToken();
      await client.revokeEnrollmentToken({
        organizationId: MOCK_IDS.acme,
        enrollmentTokenId: revoked!.enrollmentTokenId,
      });
      await createToken();
      // The mock derives EXPIRED from the clock when it lists the tokens.
      rs.useFakeTimers({ toFake: ["Date"] });
      rs.setSystemTime(Date.now() + 2 * 3600 * 1000);

      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: mock,
      });
      const rows = await waitForRows("Enrollment tokens", 3);
      expect(rows[1]!.textContent).toContain("Revoked");
      expect(rows[2]!.textContent).toContain("Expired");

      await selectSegment("Active (0)");
      expect(screen.queryByText("No enrollment tokens")).toBeNull();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "lists only unused tokens under the Active filter",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: createMockTransport({ extraEnrollmentTokens: 1 }),
      });
      await waitForRows("Enrollment tokens", 2);

      await selectSegment("Active (1)");
      const [row, ...others] = itemsOf("Enrollment tokens");
      expect(others).toHaveLength(0);
      expect(row!.textContent).toContain("Not used");
      expect(row!.textContent).not.toContain("ose_91c2");
      expect(
        within(row!).getByRole("button", { name: /^Revoke/ }),
      ).toBeTruthy();

      await selectSegment("All tokens (2)");
      expect(itemsOf("Enrollment tokens")).toHaveLength(2);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the incomplete-list notice under the Active filter without an unused token",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: withFailingLaterPage(
          "ListEnrollmentTokens",
          createMockTransport(),
        ),
      });
      const incomplete = "Some enrollment tokens are not shown yet.";
      expect(await screen.findByText(incomplete, {}, WAIT)).toBeTruthy();

      await selectSegment("Active (0)");
      expect(screen.getByText(incomplete)).toBeTruthy();
      expect(screen.queryByText("No enrollment tokens")).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "lists every page and revokes a new token that sorts after the first page",
    async () => {
      const { transport: paged, state } = pagedTransport(
        "ListEnrollmentTokens",
        withTokens(),
      );
      // Record what the console creates and what it asks to revoke, so the
      // revoked row can be tied to the created token and not to any pending row.
      const created: EnrollmentToken[] = [];
      const revoked: string[] = [];
      const transport: Transport = {
        ...paged,
        async unary(m, ...rest) {
          if (m.name === "RevokeEnrollmentToken") {
            revoked.push(
              (rest[3] as { enrollmentTokenId: string }).enrollmentTokenId,
            );
          }
          const response = await paged.unary(m, ...rest);
          if (m.name === "CreateEnrollmentToken") {
            expect(
              isMessage(response.message, CreateEnrollmentTokenResponseSchema),
            ).toBe(true);
            created.push(
              (response.message as CreateEnrollmentTokenResponse).token!,
            );
          }
          return response;
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      await waitForRows("Enrollment tokens", ALL_ROWS);
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[0]).toBe("");
      expect(state.tokens[1]).not.toBe("");

      // Create one more token in the console. It sorts after every seeded row.
      const requestsBeforeCreate = state.tokens.length;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create token" }));
      });
      const form = await screen.findByRole(
        "dialog",
        { name: "Create an enrollment token" },
        WAIT,
      );
      await act(async () => {
        fireEvent.click(
          within(form).getByRole("button", { name: "Create token" }),
        );
      });
      const secret = await screen.findByRole(
        "dialog",
        { name: "Your new enrollment token" },
        WAIT,
      );
      await act(async () => {
        fireEvent.keyDown(secret, { key: "Escape" });
      });
      await waitFor(
        () =>
          expect(
            screen.queryByRole("dialog", { name: "Your new enrollment token" }),
          ).toBeNull(),
        WAIT,
      );
      expect(created).toHaveLength(1);
      const { enrollmentTokenId, tokenPrefix } = created[0]!;
      expect(tokenPrefix).not.toBe("");
      const rows = await waitForRows("Enrollment tokens", ALL_ROWS + 1);
      // Find the created token's row by its prefix. A seeded row can share a
      // random prefix; the console then also shows the record ID of each such
      // row, which tells them apart.
      const byPrefix = rows.filter((candidate) =>
        candidate.textContent?.includes(`${tokenPrefix}…`),
      );
      const matching =
        byPrefix.length === 1
          ? byPrefix
          : byPrefix.filter((candidate) =>
              candidate.textContent?.includes(enrollmentTokenId),
            );
      expect(matching).toHaveLength(1);
      const row = matching[0]!;
      // The row follows all `ALL_ROWS` loaded rows, so it comes from a later
      // page than the first request of `EXTRA_ROWS` rows.
      expect(rows.indexOf(row)).toBe(ALL_ROWS);
      // Creating the token reloaded the list, including its later page.
      expect(state.tokens.slice(requestsBeforeCreate)).toContain("");
      expect(
        state.tokens.slice(requestsBeforeCreate).some((token) => token !== ""),
      ).toBe(true);
      expect(row.textContent).toContain("Not used");

      await act(async () => {
        fireEvent.click(within(row).getByRole("button", { name: /^Revoke/ }));
      });
      // Revoking asks for a confirmation first.
      const confirmation = await screen.findByRole("alertdialog", {}, WAIT);
      await act(async () => {
        fireEvent.click(
          within(confirmation).getByRole("button", { name: "Revoke token" }),
        );
      });
      await waitFor(() => {
        const after = itemsOf("Enrollment tokens");
        expect(after).toHaveLength(ALL_ROWS + 1);
        expect(after[ALL_ROWS]!.textContent).toContain("Revoked");
      }, WAIT);
      // The revoke request names the created token, and only its row changed.
      expect(revoked).toEqual([enrollmentTokenId]);
      const after = itemsOf("Enrollment tokens");
      expect(
        after.filter((item) => item.textContent?.includes("Revoked")),
      ).toHaveLength(1);
      expect(
        within(after[ALL_ROWS]!).queryByRole("button", {
          name: /^Revoke/,
        }),
      ).toBeNull();
      expect(
        after.filter((item) => item.textContent?.includes("Not used")),
      ).toHaveLength(EXTRA_ROWS);
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test(
    "keeps the loaded tokens and offers Try again when a later page fails",
    async () => {
      const { transport, state } = pagedTransport(
        "ListEnrollmentTokens",
        withTokens(),
      );
      state.failLaterPages = true;
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      expect(
        await screen.findByText(
          "Some enrollment tokens are not shown yet.",
          {},
          WAIT,
        ),
      ).toBeTruthy();
      expect(itemsOf("Enrollment tokens")).toHaveLength(FIRST_PAGE_ROWS);
      const [, failedToken] = state.tokens;
      expect(failedToken).toBeTruthy();
      state.failLaterPages = false;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitForRows("Enrollment tokens", ALL_ROWS);
      expect(state.tokens).toEqual(["", failedToken, failedToken]);
      await waitFor(
        () =>
          expect(
            screen.queryByText("Some enrollment tokens are not shown yet."),
          ).toBeNull(),
        WAIT,
      );
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test(
    "restarts from the first page when the server rejects a later page token",
    async () => {
      const { transport, state } = pagedTransport(
        "ListEnrollmentTokens",
        withTokens(),
      );
      state.rejectNextLaterPage = true;
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, { transport });
      expect(
        await screen.findByText(
          "Some enrollment tokens are not shown yet.",
          {},
          WAIT,
        ),
      ).toBeTruthy();
      expect(itemsOf("Enrollment tokens")).toHaveLength(FIRST_PAGE_ROWS);
      const [, rejectedToken] = state.tokens;
      expect(rejectedToken).toBeTruthy();
      // Nothing sends the rejected token again, so the list waits for the user.
      await settle(60);
      expect(state.tokens).toEqual(["", rejectedToken]);

      // The retry refetches the loaded first page and then follows the token
      // of that response, instead of sending the rejected one.
      let release = () => {};
      state.hold = new Promise<void>((resolve) => {
        release = resolve;
      });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitFor(() => expect(state.tokens).toHaveLength(3), WAIT);
      expect(state.tokens[2]).toBe("");
      // The rejected request is no refresh failure of its own.
      expect(screen.queryByText(/The last refresh failed/)).toBeNull();
      expect(itemsOf("Enrollment tokens")).toHaveLength(FIRST_PAGE_ROWS);
      state.hold = null;
      await act(async () => {
        release();
      });
      await waitForRows("Enrollment tokens", ALL_ROWS);
      expect(state.tokens).toHaveLength(4);
      expect(state.tokens[3]).toBeTruthy();
      await waitFor(
        () =>
          expect(
            screen.queryByText("Some enrollment tokens are not shown yet."),
          ).toBeNull(),
        WAIT,
      );
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test(
    "shows no token of the previous organization after the organization changes",
    async () => {
      const mock = withTokens();
      const { organization } = await createClient(
        OrganizationService,
        mock,
      ).createOrganization({ name: "Initech" });
      renderConsole(`/orgs/${MOCK_IDS.acme}/enrollment-tokens`, {
        transport: mock,
      });
      await waitForRows("Enrollment tokens", ALL_ROWS);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("combobox", { name: "Organization" }, WAIT),
        );
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("option", { name: "Initech" }, WAIT),
        );
      });
      await waitFor(
        () =>
          expect(window.location.pathname).toBe(
            `/orgs/${organization!.organizationId}/enrollment-tokens`,
          ),
        WAIT,
      );
      expect(
        await screen.findByText("No enrollment tokens", {}, WAIT),
      ).toBeTruthy();
      expect(
        screen.queryByRole("list", { name: "Enrollment tokens" }),
      ).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );
});

describe("API keys list", () => {
  /** A mock whose acme organization holds the seeded key and `EXTRA_ROWS` active ones. */
  const withKeys = () => createMockTransport({ extraApiKeys: EXTRA_ROWS });

  test(
    "shows the seeded key from one request of 200 rows",
    async () => {
      const { transport, state } = pagedTransport(
        "ListApiKeys",
        createMockTransport(),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      expect(await screen.findByText(/ci-runner/, {}, WAIT)).toBeTruthy();
      // The absence of a second request cannot be awaited; give a request that
      // the console would wrongly send time to arrive.
      await settle(60);
      expect(state.tokens).toEqual([""]);
      expect(itemsOf("API keys")).toHaveLength(1);
      expect(screen.queryByText(/Loading more API keys/)).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the empty state of an organization without keys",
    async () => {
      const mock = createMockTransport();
      const { organization } = await createClient(
        OrganizationService,
        mock,
      ).createOrganization({ name: "Initech" });
      renderConsole(`/orgs/${organization!.organizationId}/api-keys`, {
        transport: mock,
      });
      expect(await screen.findByText("No API keys", {}, WAIT)).toBeTruthy();
      expect(screen.queryByRole("list", { name: "API keys" })).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  /** Creates a key and revokes it, so the organization holds one revoked key. */
  async function addRevokedKey(mock: Transport, organizationId: string) {
    const client = createClient(ApiKeyService, mock);
    const { apiKey } = await client.createApiKey({
      organizationId,
      name: "old-key",
    });
    await client.revokeApiKey({ organizationId, apiKeyId: apiKey!.apiKeyId });
  }

  /** A mock with an organization whose only API key is revoked. */
  async function withOnlyRevokedKey() {
    const mock = createMockTransport();
    const { organization } = await createClient(
      OrganizationService,
      mock,
    ).createOrganization({ name: "Initech" });
    const { organizationId } = organization!;
    await addRevokedKey(mock, organizationId);
    return { mock, organizationId };
  }

  test(
    "shows no empty state when the Active filter hides only revoked keys",
    async () => {
      const { mock, organizationId } = await withOnlyRevokedKey();
      renderConsole(`/orgs/${organizationId}/api-keys`, { transport: mock });
      const [row] = await waitForRows("API keys", 1);
      expect(row!.textContent).toContain("Revoked");

      await selectSegment("Active (0)");
      expect(screen.queryByText("No API keys")).toBeNull();
      expect(screen.queryByRole("list", { name: "API keys" })).toBeNull();

      await selectSegment("All keys (1)");
      expect(itemsOf("API keys")[0]!.textContent).toContain("old-key");
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "lists only active keys under the Active filter",
    async () => {
      const mock = createMockTransport();
      await addRevokedKey(mock, MOCK_IDS.acme);
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport: mock });
      await waitForRows("API keys", 2);

      await selectSegment("Active (1)");
      const [row, ...others] = itemsOf("API keys");
      expect(others).toHaveLength(0);
      expect(row!.textContent).toContain("ci-runner");
      expect(
        within(row!).getByRole("button", { name: /^Revoke/ }),
      ).toBeTruthy();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows the incomplete-list notice under the Active filter without an active key",
    async () => {
      const { mock, organizationId } = await withOnlyRevokedKey();
      renderConsole(`/orgs/${organizationId}/api-keys`, {
        transport: withFailingLaterPage("ListApiKeys", mock),
      });
      const incomplete = "Some API keys are not shown yet.";
      expect(await screen.findByText(incomplete, {}, WAIT)).toBeTruthy();

      await selectSegment("Active (0)");
      expect(screen.getByText(incomplete)).toBeTruthy();
      expect(screen.queryByText("No API keys")).toBeNull();
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "lists every page and revokes a new key that sorts after the first page",
    async () => {
      const { transport, state } = pagedTransport("ListApiKeys", withKeys());
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      await waitForRows("API keys", ALL_ROWS);
      expect(state.tokens).toHaveLength(2);
      expect(state.tokens[0]).toBe("");
      expect(state.tokens[1]).not.toBe("");

      // Create one more key in the console. It is the last row.
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Create API key" }));
      });
      const form = await screen.findByRole(
        "dialog",
        { name: "Create an API key" },
        WAIT,
      );
      await act(async () => {
        fireEvent.input(within(form).getByRole("textbox", { name: "Name" }), {
          target: { value: "late-key" },
        });
      });
      await act(async () => {
        fireEvent.click(
          within(form).getByRole("button", { name: "Create key" }),
        );
      });
      const secret = await screen.findByRole(
        "dialog",
        { name: "Your new API key" },
        WAIT,
      );
      await act(async () => {
        fireEvent.keyDown(secret, { key: "Escape" });
      });
      await waitFor(
        () =>
          expect(
            screen.queryByRole("dialog", { name: "Your new API key" }),
          ).toBeNull(),
        WAIT,
      );
      const rows = await waitForRows("API keys", ALL_ROWS + 1);
      const last = rows[rows.length - 1]!;
      expect(last.textContent).toContain("late-key");

      await act(async () => {
        fireEvent.click(within(last).getByRole("button", { name: /^Revoke/ }));
      });
      const dialog = await screen.findByRole(
        "alertdialog",
        { name: "Revoke late-key?" },
        WAIT,
      );
      await act(async () => {
        fireEvent.click(
          within(dialog).getByRole("button", { name: "Revoke key" }),
        );
      });
      await waitFor(() => {
        const after = itemsOf("API keys");
        expect(after).toHaveLength(ALL_ROWS + 1);
        const revoked = after[after.length - 1]!;
        expect(revoked.textContent).toContain("late-key");
        expect(revoked.textContent).toContain("Revoked");
      }, WAIT);
      const after = itemsOf("API keys");
      expect(
        within(after[after.length - 1]!).queryByRole("button", {
          name: /^Revoke/,
        }),
      ).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test(
    "keeps the loaded keys and offers Try again when a later page fails",
    async () => {
      const { transport, state } = pagedTransport("ListApiKeys", withKeys());
      state.failLaterPages = true;
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      expect(
        await screen.findByText("Some API keys are not shown yet.", {}, WAIT),
      ).toBeTruthy();
      expect(itemsOf("API keys")).toHaveLength(FIRST_PAGE_ROWS);
      const [, failedToken] = state.tokens;
      expect(failedToken).toBeTruthy();
      state.failLaterPages = false;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      await waitForRows("API keys", ALL_ROWS);
      expect(state.tokens).toEqual(["", failedToken, failedToken]);
      await waitFor(
        () =>
          expect(
            screen.queryByText("Some API keys are not shown yet."),
          ).toBeNull(),
        WAIT,
      );
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );

  test.each(["refresh", "incomplete-list"] as const)(
    "shows the failed restart of a repeated token and recovers from the %s notice",
    async (retryFrom) => {
      const mock = createMockTransport();
      const state = {
        tokens: [] as string[],
        failRestart: false,
        repeatToken: true,
      };
      const transport: Transport = {
        ...mock,
        async unary(method, signal, timeout, header, input, contextValues) {
          if (method.name !== "ListApiKeys") {
            return mock.unary(
              method,
              signal,
              timeout,
              header,
              input,
              contextValues,
            );
          }
          const request = input as typeof input & { pageToken: string };
          state.tokens.push(request.pageToken);
          if (state.failRestart) {
            throw new ConnectError("the restart failed", Code.Internal);
          }
          const response = await mock.unary(
            method,
            signal,
            timeout,
            header,
            { ...request, pageToken: "" },
            contextValues,
          );
          return {
            ...response,
            message: {
              ...response.message,
              nextPageToken: state.repeatToken ? "page-2" : "",
            },
          };
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport });
      const incomplete = "Some API keys are not shown yet.";
      const refreshFailed = /The last refresh failed/;
      expect(await screen.findByText(incomplete, {}, WAIT)).toBeTruthy();
      expect(state.tokens).toEqual(["", "page-2"]);
      expect(screen.queryByText(refreshFailed)).toBeNull();

      state.failRestart = true;
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      });
      const notice = (
        await screen.findByText(refreshFailed, {}, WAIT)
      ).closest<HTMLElement>('[role="alert"]')!;
      expect(state.tokens).toEqual(["", "page-2", ""]);
      expect(itemsOf("API keys")).toHaveLength(1);
      expect(screen.getByText(incomplete)).toBeTruthy();

      state.failRestart = false;
      state.repeatToken = false;
      const retry = screen
        .getAllByRole("button", { name: "Try again" })
        .find(
          (button) => notice.contains(button) === (retryFrom === "refresh"),
        )!;
      await act(async () => {
        fireEvent.click(retry);
      });
      await waitFor(() => {
        expect(screen.queryByText(refreshFailed)).toBeNull();
        expect(screen.queryByText(incomplete)).toBeNull();
      }, WAIT);
      expect(state.tokens).toEqual(["", "page-2", "", ""]);
      expect(itemsOf("API keys")).toHaveLength(1);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "shows no key of the previous organization after the organization changes",
    async () => {
      const mock = withKeys();
      const { organization } = await createClient(
        OrganizationService,
        mock,
      ).createOrganization({ name: "Initech" });
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, { transport: mock });
      await waitForRows("API keys", ALL_ROWS);
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("combobox", { name: "Organization" }, WAIT),
        );
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("option", { name: "Initech" }, WAIT),
        );
      });
      await waitFor(
        () =>
          expect(window.location.pathname).toBe(
            `/orgs/${organization!.organizationId}/api-keys`,
          ),
        WAIT,
      );
      expect(await screen.findByText("No API keys", {}, WAIT)).toBeTruthy();
      expect(screen.queryByRole("list", { name: "API keys" })).toBeNull();
      expect(screen.queryByText(/key-0/)).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );
});

describe.each([
  {
    path: "api-keys",
    method: "ListApiKeys",
    list: "API keys",
    notShown: "Some API keys are not shown yet.",
    options: { extraApiKeys: EXTRA_ROWS },
  },
  {
    path: "enrollment-tokens",
    method: "ListEnrollmentTokens",
    list: "Enrollment tokens",
    notShown: "Some enrollment tokens are not shown yet.",
    options: { extraEnrollmentTokens: EXTRA_ROWS },
  },
])("$list incomplete-list alert", (fixture) => {
  test(
    "includes the incomplete-list warning in the alert and on Try again after an internal continuation error",
    async () => {
      const { transport, calls } = holdingTransport(
        [fixture.method],
        () => true,
        createMockTransport(fixture.options),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/${fixture.path}`, { transport });
      await waitFor(() => expect(calls[fixture.method]).toHaveLength(1), WAIT);
      await act(async () => calls[fixture.method]![0]!.settle());
      await waitFor(() => expect(calls[fixture.method]).toHaveLength(2), WAIT);
      await act(async () =>
        calls[fixture.method]![1]!.settle(
          new ConnectError("the page failed", Code.Internal),
        ),
      );

      const warning = await screen.findByText(fixture.notShown, {}, WAIT);
      const alert = warning.closest<HTMLElement>('[role="alert"]');
      expect(alert).toBeTruthy();
      expect(alert!.textContent).toContain("Something went wrong. Try again.");
      const retry = within(alert!).getByRole("button", {
        name: "Try again",
      });
      const describedBy = retry.getAttribute("aria-describedby");
      expect(describedBy).toBeTruthy();
      const description = document.getElementById(describedBy!);
      expect(description?.textContent).toBe(fixture.notShown);
      expect(alert!.contains(description)).toBe(true);
      expect(itemsOf(fixture.list)).toHaveLength(FIRST_PAGE_ROWS);

      await act(async () => {
        fireEvent.click(retry);
      });
      await waitFor(() => expect(calls[fixture.method]).toHaveLength(3), WAIT);
      await act(async () => calls[fixture.method]![2]!.settle());
      await waitForRows(fixture.list, ALL_ROWS);
      await waitFor(
        () => expect(screen.queryByText(fixture.notShown)).toBeNull(),
        WAIT,
      );
      expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );
});

describe.each([
  {
    path: "api-keys",
    method: "ListApiKeys",
    list: "API keys",
    noun: "API keys",
    create: "Create API key",
    options: { extraApiKeys: EXTRA_ROWS },
  },
  {
    path: "enrollment-tokens",
    method: "ListEnrollmentTokens",
    list: "Enrollment tokens",
    noun: "enrollment tokens",
    create: "Create token",
    options: { extraEnrollmentTokens: EXTRA_ROWS },
  },
])("$list terminal continuation errors", (fixture) => {
  test.each([
    [Code.Unauthenticated, "Your session ended. Sign in again."],
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
  ])(
    "replaces loaded rows and actions with the full notice for %s",
    async (code, message) => {
      const paged = pagedTransport(
        fixture.method,
        createMockTransport(fixture.options),
      );
      const { transport, calls } = holdingTransport(
        [fixture.method],
        () => true,
        paged.transport,
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/${fixture.path}`, { transport });
      await waitFor(() => expect(calls[fixture.method]).toHaveLength(1), WAIT);
      await act(async () => calls[fixture.method]![0]!.settle());
      await waitFor(() => expect(calls[fixture.method]).toHaveLength(2), WAIT);

      const list = screen.getByRole("list", { name: fixture.list });
      await act(async () =>
        fireEvent.click(
          within(list).getAllByRole("button", { name: /^Revoke/ })[0]!,
        ),
      );
      await screen.findByRole("alertdialog", {}, WAIT);
      await act(async () =>
        calls[fixture.method]![1]!.settle(
          new ConnectError("the page failed", code),
        ),
      );

      expect(await screen.findByText(message, {}, WAIT)).toBeTruthy();
      expect(screen.queryByRole("list", { name: fixture.list })).toBeNull();
      expect(screen.queryByRole("button", { name: /^Revoke/ })).toBeNull();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(
        screen.queryByText(`Some ${fixture.noun} are not shown yet.`),
      ).toBeNull();
      expect(screen.getByRole("button", { name: fixture.create })).toBeTruthy();
      if (code === Code.Unauthenticated) {
        expect(
          screen.getByRole("button", { name: "Sign in with Delino" }),
        ).toBeTruthy();
      }
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );
});

test.each([
  {
    path: "api-keys",
    method: ApiKeyService.method.listApiKeys,
    list: "API keys",
    action: /^Revoke API key/,
    confirm: "Revoke key",
    mutation: "RevokeApiKey",
  },
  {
    path: "enrollment-tokens",
    method: DeviceService.method.listEnrollmentTokens,
    list: "Enrollment tokens",
    action: /^Revoke enrollment token/,
    confirm: "Revoke token",
    mutation: "RevokeEnrollmentToken",
    mockOptions: { extraEnrollmentTokens: 1 },
  },
  {
    path: "members",
    method: MemberService.method.listInvitations,
    list: "Pending invitations",
    action: /^Revoke Member invitation/,
    confirm: "Revoke invitation",
    mutation: "RevokeInvitation",
    otherList: "Members",
  },
  {
    path: "members",
    method: MemberService.method.listMembers,
    list: "Members",
    action: "Remove Jun Park",
    confirm: "Remove member",
    mutation: "RemoveMember",
    otherList: "Pending invitations",
  },
])(
  "closes the $list confirmation only after a terminal full refresh",
  async ({
    path,
    method,
    list,
    action,
    confirm,
    mutation,
    otherList,
    mockOptions,
  }) => {
    const { transport, queryClient, refetch, failedTokens, seen } =
      fullListRefresh(method, createMockTransport(mockOptions));

    renderConsole(`/orgs/${MOCK_IDS.acme}/${path}`, { transport, queryClient });
    const rows = await screen.findByRole("list", { name: list }, WAIT);
    await act(async () => {
      fireEvent.click(within(rows).getByRole("button", { name: action }));
    });
    expect(await screen.findByRole("alertdialog", {}, WAIT)).toBeTruthy();

    await refetch(Code.Unavailable);
    expect(
      await screen.findByText(/The last refresh failed/, {}, WAIT),
    ).toBeTruthy();
    expect(failedTokens).toEqual(["", "", ""]);
    expect(document.body.contains(rows)).toBe(true);
    const dialog = screen.getByRole("alertdialog");
    expect(
      within(dialog)
        .getByRole("button", { name: confirm })
        .hasAttribute("disabled"),
    ).toBe(false);

    await refetch(Code.PermissionDenied);
    expect(
      await screen.findByText(
        "You do not have permission to do this.",
        {},
        WAIT,
      ),
    ).toBeTruthy();
    expect(failedTokens).toEqual(["", "", "", ""]);
    expect(screen.queryByRole("list", { name: list })).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    if (otherList)
      expect(screen.getByRole("list", { name: otherList })).toBeTruthy();

    await refetch();
    await screen.findByRole("list", { name: list }, WAIT);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(seen[mutation]).toBeUndefined();
  },
  5 * WAIT.timeout + TEST_SETUP_MS,
);

describe("member removal confirmation", () => {
  const path = `/orgs/${MOCK_IDS.acme}/members`;
  const target = "user-admin-jun";

  test("uses the refreshed member and reads the roster again after removal", async () => {
    const mock = createMockTransport();
    let name = "Jun Park";
    const renamedRoster: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name !== "ListMembers") return response;
        const { members } = response.message as ListMembersResponse;
        return {
          ...response,
          message: {
            ...response.message,
            members: members.map((m) =>
              m.userId === target ? { ...m, displayName: name } : m,
            ),
          },
        };
      },
    };
    const { transport, queryClient, refetch, seen } = fullListRefresh(
      MemberService.method.listMembers,
      renamedRoster,
    );
    renderConsole(path, { transport, queryClient });
    fireEvent.click(
      await screen.findByRole("button", { name: "Remove Jun Park" }, WAIT),
    );
    await screen.findByRole("alertdialog", { name: "Remove Jun Park?" }, WAIT);

    name = "Jun Lee";
    await refetch();
    const dialog = await screen.findByRole(
      "alertdialog",
      { name: "Remove Jun Lee?" },
      WAIT,
    );
    const reads = seen.ListMembers ?? 0;
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Remove member" }),
    );

    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.queryByText("Jun Lee")).toBeNull();
    }, WAIT);
    expect(seen.RemoveMember).toBe(1);
    expect(seen.ListMembers).toBe(reads + 1);
  });

  test.each(["missing", "an owner in the latest row"])(
    "checks the cache when the target becomes %s before the dialog renders again",
    async (reason) => {
      const { transport, queryClient, seen } = fullListRefresh(
        MemberService.method.listMembers,
      );
      renderConsole(path, { transport, queryClient });
      fireEvent.click(
        await screen.findByRole("button", { name: "Remove Jun Park" }, WAIT),
      );
      const dialog = await screen.findByRole(
        "alertdialog",
        { name: "Remove Jun Park?" },
        WAIT,
      );
      const confirm = within(dialog).getByRole("button", {
        name: "Remove member",
      });
      const key = createConnectQueryKey({
        schema: MemberService.method.listMembers,
        input: { organizationId: MOCK_IDS.acme, pageSize: 200, pageToken: "" },
        transport,
        cardinality: "infinite",
        pageParamKey: "pageToken",
      });

      await act(async () => {
        queryClient.setQueryData(key, (data) => {
          if (data === undefined) return data;
          const page = data.pages[0]!;
          if (reason === "missing") {
            return {
              ...data,
              pages: [
                {
                  ...page,
                  members: page.members.filter((m) => m.userId !== target),
                },
              ],
            };
          }
          const member = page.members.find((m) => m.userId === target)!;
          return {
            pages: [
              { ...page, nextPageToken: "page-2" },
              { ...page, members: [member, { ...member, role: Role.OWNER }] },
            ],
            pageParams: [...data.pageParams, "page-2"],
          };
        });
        fireEvent.click(confirm);
      });

      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      expect(seen.RemoveMember).toBeUndefined();
    },
  );
});

describe.each([
  {
    service: MemberService,
    method: "ListMembers",
    path: `/orgs/${MOCK_IDS.acme}/members`,
    list: "Members",
    field: "members",
  },
  {
    service: OrganizationService,
    method: "ListOrganizations",
    path: "/",
    list: "Your organizations",
    field: "organizations",
  },
])("$list automatic pagination after a refresh", (fixture) => {
  async function loadCachedPage() {
    const mock = createMockTransport();
    const queryClient = createQueryClient();
    const defaults = queryClient.getDefaultOptions();
    queryClient.setDefaultOptions({
      ...defaults,
      queries: { ...defaults.queries, retryDelay: 0 },
    });
    const state = {
      tokens: [] as string[],
      refreshError: undefined as Code | undefined,
      continuationError: undefined as Code | undefined,
      nextPageToken: "cached-token",
    };
    const transport: Transport = {
      ...mock,
      async unary(method, signal, timeout, header, input, contextValues) {
        if (method.name !== fixture.method) {
          return mock.unary(
            method,
            signal,
            timeout,
            header,
            input,
            contextValues,
          );
        }
        const request = input as typeof input & { pageToken: string };
        const token = request.pageToken;
        state.tokens.push(token);
        const code =
          token === "" ? state.refreshError : state.continuationError;
        if (code !== undefined) throw new ConnectError("the page failed", code);
        // Keep only the first page cached until the full refresh cancels this request.
        if (token === "cached-token" && state.tokens.length === 2) {
          await new Promise<never>((_, reject) => {
            signal?.addEventListener("abort", () => reject(signal.reason), {
              once: true,
            });
          });
        }
        const response = await mock.unary(
          method,
          signal,
          timeout,
          header,
          { ...request, pageToken: "" },
          contextValues,
        );
        const message =
          token === ""
            ? { ...response.message, nextPageToken: state.nextPageToken }
            : { ...response.message, [fixture.field]: [], nextPageToken: "" };
        return { ...response, message };
      },
    };
    renderConsole(fixture.path, { queryClient, transport });
    const list = { name: fixture.list };
    await screen.findByRole("list", list, WAIT);
    await waitFor(
      () => expect(state.tokens).toEqual(["", "cached-token"]),
      WAIT,
    );
    return {
      list,
      state,
      refetch: () =>
        act(() => invalidateServices(queryClient, fixture.service)),
    };
  }

  test.each([
    [
      Code.NotFound,
      "This item was not found, or you no longer have access to it.",
    ],
    [Code.PermissionDenied, "You do not have permission to do this."],
    [Code.Unauthenticated, "Your session ended. Sign in again."],
  ])(
    "preserves terminal refresh error %s until recovery",
    async (code, error) => {
      const { list, state, refetch } = await loadCachedPage();
      state.tokens.length = 0;
      state.refreshError = code;
      // If the old token is requested, a transient failure would replace the full error.
      state.continuationError = Code.Internal;
      await refetch();
      await settle();
      expect(state.tokens).toEqual([""]);
      await screen.findByText(error, {}, WAIT);
      expect(screen.queryByRole("list", list)).toBeNull();

      state.refreshError = undefined;
      state.continuationError = undefined;
      state.nextPageToken = "fresh-token";
      await refetch();
      await screen.findByRole("list", list, WAIT);
      await waitFor(
        () => expect(state.tokens).toEqual(["", "", "fresh-token"]),
        WAIT,
      );
      await settle();
      expect(screen.queryByText(error)).toBeNull();
      expect(state.tokens).toEqual(["", "", "fresh-token"]);
    },
    5 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "follows a cached token after a transient refresh and waits for continuation retry",
    async () => {
      const { list, state, refetch } = await loadCachedPage();
      state.tokens.length = 0;
      state.refreshError = Code.Unavailable;
      state.continuationError = Code.Internal;
      await refetch();
      await screen.findByText(
        `Some ${fixture.field} are not shown yet.`,
        {},
        WAIT,
      );
      expect(screen.getByRole("list", list)).toBeTruthy();
      await settle();
      expect(state.tokens).toEqual(["", "", "", "cached-token"]);

      state.continuationError = undefined;
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => {
        expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      }, WAIT);
      expect(state.tokens).toEqual([
        "",
        "",
        "",
        "cached-token",
        "cached-token",
      ]);
    },
    4 * WAIT.timeout + TEST_SETUP_MS,
  );
});

test(
  "lets a sent revoke settle after a terminal full refresh closes its confirmation",
  async () => {
    const held = holdingTransport(["RevokeApiKey"]);
    const { transport, queryClient, refetch } = fullListRefresh(
      ApiKeyService.method.listApiKeys,
      held.transport,
    );
    renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`, {
      transport,
      queryClient,
    });
    const revoke = await screen.findByRole(
      "button",
      { name: /^Revoke API key/ },
      WAIT,
    );
    await act(async () => fireEvent.click(revoke));
    await act(async () =>
      fireEvent.click(screen.getByRole("button", { name: "Revoke key" })),
    );
    await waitFor(() => expect(held.calls.RevokeApiKey).toHaveLength(1), WAIT);

    await refetch(Code.PermissionDenied);
    await screen.findByText("You do not have permission to do this.", {}, WAIT);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await act(async () => {
      held.calls.RevokeApiKey![0]!.settle();
    });
    await waitFor(() => expect(queryClient.isMutating()).toBe(0), WAIT);

    await refetch();
    expect(await screen.findByText("Revoked", {}, WAIT)).toBeTruthy();
    expect(held.seen.RevokeApiKey).toBe(1);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  },
  5 * WAIT.timeout + TEST_SETUP_MS,
);

describe("device inventory", () => {
  test(
    "keeps exactly 200 unique rows when the final page is empty",
    async () => {
      const { transport, state } = pagedTransport(
        "ListDevices",
        createMockTransport({ extraDevices: 198 }),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/devices`, { transport });
      const table = await screen.findByRole("table", {}, WAIT);
      await waitFor(() => {
        expect(within(table).getAllByRole("link")).toHaveLength(200);
        expect(state.tokens).toHaveLength(2);
        expect(screen.queryByText("Loading more devices")).toBeNull();
      }, WAIT);
      expect(
        new Set(
          within(table)
            .getAllByRole("link")
            .map((link) => link.getAttribute("href")),
        ).size,
      ).toBe(200);
      expect(state.tokens[0]).toBe("");
      expect(state.tokens[1]).not.toBe("");
    },
    LONG_LIST_TEST_TIMEOUT_MS,
  );
});

describe.each([
  {
    list: "Snapshots",
    method: "ListSnapshots",
    path: `/orgs/${MOCK_IDS.acme}/snapshots`,
    showMore: "Show more snapshots",
    notShown: "Some snapshots are not shown yet.",
  },
  {
    list: "Templates",
    method: "ListTemplates",
    path: `/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`,
    showMore: "Show more templates",
    notShown: "Some templates are not shown yet.",
  },
])(
  "$list Show more after the server rejects the token",
  ({ list, method, path, showMore, notShown }) => {
    /**
     * Serves one row per page, gives each first page its own continuation token
     * and rejects the token of the first one with `invalid_argument`. While
     * `state.failFirst` is set, a first page fails.
     */
    function rejectingTransport() {
      const mock = createMockTransport({
        extraSnapshots: 1,
        extraTemplates: 1,
      });
      const state = {
        tokens: [] as string[],
        firstPages: 0,
        failFirst: false,
      };
      const transport: Transport = {
        ...mock,
        async unary(m, signal, timeout, header, input, contextValues) {
          const send = (request: typeof input) =>
            mock.unary(m, signal, timeout, header, request, contextValues);
          if (m.name !== method) return send(input);

          const request = input as typeof input & { pageToken: string };
          const [token = "", page] = request.pageToken.split("#");
          state.tokens.push(request.pageToken);
          if (request.pageToken === "") {
            if (state.failFirst) {
              throw new ConnectError("the page failed", Code.Unavailable);
            }
          } else if (page === "1") {
            throw new ConnectError("invalid page token", Code.InvalidArgument);
          }
          const response = await send({
            ...request,
            pageSize: 1,
            pageToken: token,
          });
          const message = response.message as ListSnapshotsResponse;
          if (request.pageToken === "" && message.nextPageToken !== "") {
            state.firstPages += 1;
            message.nextPageToken += `#${state.firstPages}`;
          }
          return response;
        },
      };
      return { transport, state };
    }

    test.each([false, true])(
      "restarts from the first page without sending the rejected token again (restart fails first: %s)",
      async (restartFails) => {
        const { transport, state } = rejectingTransport();
        renderConsole(path, {
          transport,
          queryClient: new QueryClient({
            defaultOptions: { queries: { retry: false } },
          }),
        });
        await waitForRows(list, 1);
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: showMore }));
        });
        expect(await screen.findByText(notShown, {}, WAIT)).toBeTruthy();
        const rejected = state.tokens[1]!;
        expect(state.tokens).toEqual(["", rejected]);
        expect(itemsOf(list)).toHaveLength(1);
        // Show more would send the rejected token again.
        expect(screen.queryByRole("button", { name: showMore })).toBeNull();

        state.failFirst = restartFails;
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: "Try again" }));
        });
        if (restartFails) {
          await screen.findByText(/The last refresh failed/, {}, WAIT);
          expect(itemsOf(list)).toHaveLength(1);
          expect(screen.getByText(notShown)).toBeTruthy();
          expect(screen.queryByRole("button", { name: showMore })).toBeNull();
          state.failFirst = false;
          // The notice of the rejected token is the last one on the page.
          await act(async () => {
            fireEvent.click(
              screen.getAllByRole("button", { name: "Try again" }).at(-1)!,
            );
          });
        }
        const more = await screen.findByRole(
          "button",
          { name: showMore },
          WAIT,
        );
        expect(screen.queryByText(notShown)).toBeNull();
        expect(itemsOf(list)).toHaveLength(1);

        await act(async () => {
          fireEvent.click(more);
        });
        await waitForRows(list, 2);
        expect(state.tokens.filter((token) => token === rejected)).toHaveLength(
          1,
        );
        expect(state.tokens.at(-1)).not.toBe("");
      },
      LONG_LIST_TEST_TIMEOUT_MS,
    );
  },
);
