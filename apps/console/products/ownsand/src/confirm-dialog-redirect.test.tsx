// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import type { ListDevicesResponse } from "@delino/ownsand-protos/v1/device_pb";
import {
  OrganizationService,
  type GetOrganizationResponse,
} from "@delino/ownsand-protos/v1/organization_pb";
import {
  ListSandboxesResponseSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  ListSnapshotsResponseSchema,
  SnapshotService,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { type InfiniteData, QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { deviceListOptions } from "./devices.ts";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  LIST_SURFACES,
  snapshotListOptions,
  templateListOptions,
} from "./snapshot-lists.ts";
import { holdingTransport, renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/** One flow whose confirmed request redirects when its opening is current. */
interface Flow {
  name: string;
  /** The RPC that the confirmation sends. */
  method: string;
  /** The page that the flow starts on. */
  path: string;
  /** The organization of the page, which the Sandboxes link navigates within. */
  organizationId: string;
  userId?: string;
  /** The button that opens the confirmation, and the dialog's confirm button. */
  opener: string;
  confirm: string;
  /** Where a current opening redirects to. */
  redirect: string;
  /** A query that the success refreshes while the user is elsewhere. */
  refreshed: string;
  /**
   * Whether the page survives the success. Leaving or deleting the
   * organization makes the refreshed organization queries fail with
   * not_found, which replaces the page.
   */
  pageSurvives: boolean;
}

const FLOWS: Flow[] = [
  {
    name: "device removal",
    method: "RemoveDevice",
    path: `/orgs/${MOCK_IDS.acme}/devices/${MOCK_IDS.buildBox}`,
    organizationId: MOCK_IDS.acme,
    opener: "Remove device",
    confirm: "Remove device",
    redirect: `/orgs/${MOCK_IDS.acme}/devices`,
    refreshed: "ListDevices",
    pageSurvives: true,
  },
  {
    name: "organization deletion",
    method: "DeleteOrganization",
    path: `/orgs/${MOCK_IDS.acme}/settings?tab=danger`,
    organizationId: MOCK_IDS.acme,
    opener: "Delete organization",
    confirm: "Delete organization",
    redirect: "/",
    refreshed: "ListOrganizations",
    pageSurvives: false,
  },
  {
    name: "self-removal",
    method: "RemoveMember",
    path: `/orgs/${MOCK_IDS.northwind}/members`,
    organizationId: MOCK_IDS.northwind,
    opener: "Leave organization",
    confirm: "Leave organization",
    redirect: "/",
    refreshed: "ListOrganizations",
    pageSurvives: false,
  },
];

test("device removal redirects while the detail refresh is pending", async () => {
  const devicesPath = `/orgs/${MOCK_IDS.acme}/devices`;
  const userId = "user-admin-jun";
  let holdDetail = false;
  const { transport, calls, seen } = holdingTransport(
    ["GetDevice"],
    () => holdDetail,
    createMockTransport({ userId }),
  );
  renderConsole(`${devicesPath}/${MOCK_IDS.buildBox}`, { transport, userId });

  fireEvent.click(await screen.findByRole("button", { name: "Remove device" }));
  const dialog = await screen.findByRole("alertdialog");
  const entries = window.history.length;
  try {
    holdDetail = true;
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Remove device" }),
    );

    await waitFor(() => expect(calls.GetDevice).toHaveLength(1));
    expect(
      await screen.findByRole("link", { name: "studio-mac" }),
    ).toBeTruthy();
    expect(window.location.pathname).toBe(devicesPath);
    expect(window.history.length).toBe(entries + 1);
    expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
    expect(seen.RemoveDevice).toBe(1);
  } finally {
    await act(async () => {
      for (const call of calls.GetDevice ?? []) call.settle();
    });
  }
});

describe("device removal permission refresh", () => {
  const organizationId = MOCK_IDS.acme;
  const devicesPath = `/orgs/${organizationId}/devices`;
  const detailPath = `${devicesPath}/${MOCK_IDS.buildBox}`;
  const removeButton = { name: "Remove device" };

  async function start() {
    const userId = "user-admin-jun";
    const mock = createMockTransport({ userId });
    const queryClient = new QueryClient();
    let callerRole = Role.ADMIN;
    const roleTransport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name !== "GetOrganization") return response;
        const { organization } = response.message as GetOrganizationResponse;
        if (organization?.organizationId !== organizationId) return response;
        return {
          ...response,
          message: {
            ...response.message,
            organization: { ...organization, callerRole },
          },
        };
      },
    };
    const held = holdingTransport(["RemoveDevice"], undefined, roleTransport);
    async function refreshRole(role: Role) {
      callerRole = role;
      await act(async () => {
        await queryClient.refetchQueries({
          queryKey: createConnectQueryKey({
            schema: OrganizationService.method.getOrganization,
            input: { organizationId },
            cardinality: "finite",
          }),
        });
      });
    }
    renderConsole(detailPath, {
      transport: held.transport,
      queryClient,
      userId,
    });
    fireEvent.click(await screen.findByRole("button", removeButton));
    const dialog = await screen.findByRole("alertdialog");
    return { ...held, queryClient, refreshRole, dialog };
  }

  test("a refresh that retains removal permission keeps the same confirmation", async () => {
    const { calls, dialog, refreshRole } = await start();
    await refreshRole(Role.OWNER);
    await within(document.querySelector(".sidenav-org")!).findByText("Owner");
    expect(screen.getByRole("alertdialog")).toBe(dialog);
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(calls.RemoveDevice).toHaveLength(1));
    await act(() => calls.RemoveDevice![0]!.settle());
    await waitFor(() => expect(window.location.pathname).toBe(devicesPath));
    expect(calls.RemoveDevice).toHaveLength(1);
  });

  test("demotion closes the confirmation until the opener is used again", async () => {
    const { dialog, refreshRole, seen } = await start();
    const confirm = within(dialog).getByRole("button", removeButton);
    await refreshRole(Role.MEMBER);
    await within(document.querySelector(".sidenav-org")!).findByText("Member");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByRole("button", removeButton)).toBeNull();
    const heading = screen.getByRole("heading", { name: "build-box-1" });
    fireEvent.keyDown(heading, { key: "Enter" });
    fireEvent.click(confirm);
    expect(seen.RemoveDevice ?? 0).toBe(0);

    await refreshRole(Role.ADMIN);
    const opener = await screen.findByRole("button", removeButton);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    fireEvent.click(opener);
    await screen.findByRole("alertdialog");
    expect(seen.RemoveDevice ?? 0).toBe(0);
  });

  test("a late success refreshes all affected caches and leaves the route in place", async () => {
    const { calls, dialog, queryClient, refreshRole } = await start();
    const sandboxes = createConnectQueryKey({
      schema: SandboxService.method.listSandboxes,
      input: { organizationId },
      cardinality: "finite",
    });
    const snapshots = createConnectQueryKey({
      schema: SnapshotService.method.listSnapshots,
      input: { organizationId },
      cardinality: "finite",
    });
    queryClient.setQueryData(sandboxes, create(ListSandboxesResponseSchema));
    queryClient.setQueryData(snapshots, create(ListSnapshotsResponseSchema));
    const entries = window.history.length;
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(calls.RemoveDevice).toHaveLength(1));
    await refreshRole(Role.MEMBER);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await act(() => calls.RemoveDevice![0]!.settle());
    await screen.findByText("Removed", { exact: true });
    expect(window.location.pathname).toBe(detailPath);
    expect(window.history.length).toBe(entries);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(queryClient.getQueryState(sandboxes)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(snapshots)?.isInvalidated).toBe(true);
  });

  test("a late failure leaves a newer confirmation free of errors after recovery", async () => {
    const { calls, dialog, queryClient, refreshRole } = await start();
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(calls.RemoveDevice).toHaveLength(1));
    await refreshRole(Role.MEMBER);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await refreshRole(Role.ADMIN);
    fireEvent.click(await screen.findByRole("button", removeButton));
    const current = await screen.findByRole("alertdialog");
    await act(() =>
      calls.RemoveDevice![0]!.settle(
        new ConnectError("the earlier removal failed", Code.PermissionDenied),
      ),
    );
    await waitFor(() =>
      expect(queryClient.getMutationCache().getAll()[0]?.state.status).toBe(
        "error",
      ),
    );
    expect(window.location.pathname).toBe(detailPath);
    expect(screen.getByRole("alertdialog")).toBe(current);
    expect(current.querySelector(".notice-error")).toBeNull();
  });
});

/** A ListDevices read whose pre-removal response a test releases later. */
interface StaleListRead {
  organizationId: string;
  release(): void;
}

/**
 * Holds the ListDevices reads that `shouldHold` accepts. A held read computes
 * its response when it starts, so the response still lists a device that is
 * removed before the test releases the read.
 */
function staleListTransport(
  shouldHold: (organizationId: string, index: number) => boolean,
) {
  const mock = createMockTransport({ userId: "user-admin-jun" });
  const held: StaleListRead[] = [];
  const started: string[] = [];
  const transport: Transport = {
    ...mock,
    async unary(method, ...rest) {
      if (method.name !== "ListDevices") return mock.unary(method, ...rest);
      const { organizationId } = rest[3] as { organizationId: string };
      const index = started.length;
      started.push(organizationId);
      const response = await mock.unary(method, ...rest);
      if (shouldHold(organizationId, index)) {
        await new Promise<void>((resolve) => {
          held.push({ organizationId, release: resolve });
        });
      }
      return response;
    },
  };
  return { transport, held, started };
}

describe("device removal refreshes an uncached first device list", () => {
  const organizationId = MOCK_IDS.acme;
  const devicesPath = `/orgs/${organizationId}/devices`;
  const detailPath = `${devicesPath}/${MOCK_IDS.buildBox}`;
  const removeButton = { name: "Remove device" };
  const userId = "user-admin-jun";

  async function dismissOpenConfirmation(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
  }

  test("the older first read cannot put the removed device back", async () => {
    const stale = staleListTransport(
      (org, index) => org === organizationId && index === 0,
    );
    const removal = holdingTransport(
      ["RemoveDevice"],
      undefined,
      stale.transport,
    );
    const queryClient = new QueryClient();
    renderConsole(detailPath, {
      transport: removal.transport,
      queryClient,
      userId,
    });
    fireEvent.click(await screen.findByRole("button", removeButton));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(removal.calls.RemoveDevice).toHaveLength(1));
    await dismissOpenConfirmation(dialog);

    // The first list read starts before the removal succeeds.
    await act(async () => {
      fireEvent.click(await screen.findByRole("link", { name: "Devices" }));
    });
    await waitFor(() => expect(stale.held).toHaveLength(1));
    expect(stale.started).toEqual([organizationId]);
    const entries = window.history.length;

    await act(() => removal.calls.RemoveDevice![0]!.settle());
    // The success starts a replacement read and does not wait for it.
    await waitFor(() => expect(stale.started).toHaveLength(2));
    expect(window.location.pathname).toBe(devicesPath);
    expect(window.history.length).toBe(entries);
    expect(
      await screen.findByRole("link", { name: "studio-mac" }),
    ).toBeTruthy();
    expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();

    // The older response arrives late.
    await act(async () => {
      stale.held[0]!.release();
    });
    await settle(100);
    expect(screen.getByRole("link", { name: "studio-mac" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
    const cached = queryClient.getQueryData<InfiniteData<ListDevicesResponse>>(
      deviceListOptions(removal.transport, organizationId).queryKey,
    );
    const ids = cached?.pages.flatMap((page) =>
      page.devices.map((device) => device.deviceId),
    );
    expect(ids).toEqual([MOCK_IDS.studioMac]);
  });

  test("a current confirmation still navigates while the first read is pending", async () => {
    const stale = staleListTransport(
      (org, index) => org === organizationId && index === 0,
    );
    const removal = holdingTransport(
      ["RemoveDevice"],
      undefined,
      stale.transport,
    );
    renderConsole(detailPath, { transport: removal.transport, userId });
    fireEvent.click(await screen.findByRole("button", removeButton));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(removal.calls.RemoveDevice).toHaveLength(1));
    const entries = window.history.length;
    await act(() => removal.calls.RemoveDevice![0]!.settle());
    // The first list read starts on the Devices route and stays held.
    await waitFor(() => expect(stale.held).toHaveLength(1));
    expect(window.location.pathname).toBe(devicesPath);
    expect(window.history.length).toBe(entries + 1);
    await act(async () => {
      stale.held[0]!.release();
    });
    await settle(100);
    expect(window.location.pathname).toBe(devicesPath);
    expect(screen.queryByRole("link", { name: "build-box-1" })).toBeNull();
  });

  /** Spies on the cancellations that the removal success requests. */
  function recordCancellations(queryClient: QueryClient) {
    const filters: Parameters<QueryClient["cancelQueries"]>[0][] = [];
    const cancel = queryClient.cancelQueries.bind(queryClient);
    queryClient.cancelQueries = (...args) => {
      filters.push(args[0]);
      return cancel(...args);
    };
    return filters;
  }

  test("a cached list is not cancelled and the cancellations target only the submitted organization and transport", async () => {
    const stale = staleListTransport(() => false);
    const removal = holdingTransport(
      ["RemoveDevice"],
      undefined,
      stale.transport,
    );
    const queryClient = new QueryClient();
    const filters = recordCancellations(queryClient);
    renderConsole(devicesPath, {
      transport: removal.transport,
      queryClient,
      userId,
    });
    await screen.findByRole("link", { name: "build-box-1" });
    const key = deviceListOptions(removal.transport, organizationId).queryKey;
    const sandboxKey = createConnectQueryKey({
      schema: SandboxService.method.listSandboxes,
      cardinality: "infinite",
      transport: removal.transport,
      input: { organizationId },
    });
    const expectedKeys = [
      key,
      sandboxKey,
      ...LIST_SURFACES.map(
        (surface) =>
          snapshotListOptions(removal.transport, organizationId, surface)
            .queryKey,
      ),
      ...LIST_SURFACES.map(
        (surface) =>
          templateListOptions(removal.transport, organizationId, surface)
            .queryKey,
      ),
    ];
    expect(queryClient.getQueryData(key)).toBeDefined();

    await act(async () => {
      fireEvent.click(await screen.findByRole("link", { name: "build-box-1" }));
    });
    fireEvent.click(await screen.findByRole("button", removeButton));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", removeButton));
    await waitFor(() => expect(removal.calls.RemoveDevice).toHaveLength(1));
    await act(() => removal.calls.RemoveDevice![0]!.settle());
    await waitFor(() => expect(filters).toHaveLength(expectedKeys.length));

    expect(filters.map((filter) => filter?.queryKey)).toEqual(expectedKeys);
    for (const filter of filters) {
      expect(filter?.fetchStatus).toBe("fetching");
    }
    const [filter] = filters;
    expect(filter?.exact).toBe(true);
    const cachedQuery = queryClient.getQueryCache().find({ queryKey: key });
    expect(cachedQuery?.state.data).toBeDefined();
    // Only an uncached read matches the cancellation.
    expect(filter?.predicate?.(cachedQuery!)).toBe(false);
    const matched = queryClient.getQueryCache().findAll({ queryKey: key });
    expect(matched.map((query) => query.queryKey)).toEqual([key]);
  });
});

describe.each(FLOWS)("$name confirmation redirect", (flow) => {
  async function start(shouldHoldDeviceRefresh = () => false) {
    const held = holdingTransport(
      [flow.method, "GetDevice"],
      (method) => method === flow.method || shouldHoldDeviceRefresh(),
    );
    renderConsole(flow.path, {
      transport: held.transport,
      userId: flow.userId,
    });
    return held;
  }

  async function open() {
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: flow.opener }));
    });
    await settle();
    return screen.findByRole("alertdialog");
  }

  async function confirm(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.click(
        within(dialog).getByRole("button", { name: flow.confirm }),
      );
    });
    await settle();
  }

  async function escape(dialog: HTMLElement) {
    await act(async () => {
      fireEvent.keyDown(dialog, { key: "Escape" });
    });
    await settle(60);
  }

  async function release(
    held: Awaited<ReturnType<typeof start>>,
    error?: Error,
  ) {
    await act(async () => {
      held.calls[flow.method]?.[0]?.settle(error);
    });
    await settle(100);
  }

  /**
   * Asserts that the dismissal closed the confirmation while the request is
   * still held and the user is still on the starting route. Unmounting the
   * page would also invalidate the opening, so the dialog must be gone before
   * the user navigates.
   */
  async function expectDismissed(startPath: string, entries: number) {
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(`${window.location.pathname}${window.location.search}`).toBe(
      startPath,
    );
    expect(window.history.length).toBe(entries);
  }

  /** Goes to the Sandboxes page of the organization, as a user who left the dialog. */
  async function goElsewhere() {
    await act(async () => {
      fireEvent.click(await screen.findByRole("link", { name: "Sandboxes" }));
    });
    await settle(60);
    return window.location.pathname;
  }

  test("a request that succeeds after Escape does not move the user", async () => {
    const held = await start();
    const dialog = await open();
    await confirm(dialog);
    expect(held.calls[flow.method]).toHaveLength(1);
    const startEntries = window.history.length;
    await escape(dialog);
    await expectDismissed(flow.path, startEntries);
    const elsewhere = await goElsewhere();
    expect(elsewhere).toBe(`/orgs/${flow.organizationId}/sandboxes`);
    const entries = window.history.length;
    const before = held.seen[flow.refreshed] ?? 0;
    await release(held);
    expect(window.location.pathname).toBe(elsewhere);
    expect(window.history.length).toBe(entries);
    // The cache work of the success still runs for the dismissed opening.
    expect(held.seen[flow.refreshed] ?? 0).toBeGreaterThan(before);
  });

  test("a request that succeeds after Cancel does not move the user", async () => {
    const held = await start();
    const dialog = await open();
    await confirm(dialog);
    const startEntries = window.history.length;
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    });
    await settle(60);
    await expectDismissed(flow.path, startEntries);
    const elsewhere = await goElsewhere();
    expect(elsewhere).toBe(`/orgs/${flow.organizationId}/sandboxes`);
    const entries = window.history.length;
    await release(held);
    expect(window.location.pathname).toBe(elsewhere);
    expect(window.history.length).toBe(entries);
  });

  test("a request that succeeds while a newer confirmation is open does not move the user and hides removed device actions", async () => {
    let holdDeviceRefresh = false;
    const held = await start(() => holdDeviceRefresh);
    const first = await open();
    await confirm(first);
    await escape(first);
    const path = window.location.pathname;
    const entries = window.history.length;
    await open();
    // Hold the device readback: the confirmed removal alone closes the newer
    // confirmation and hides the management actions.
    holdDeviceRefresh = true;
    try {
      await release(held);
      expect(window.location.pathname).toBe(path);
      expect(window.history.length).toBe(entries);
      if (flow.pageSurvives) {
        await waitFor(() => expect(held.calls.GetDevice).toHaveLength(1));
        await waitFor(() =>
          expect(screen.queryByRole("alertdialog")).toBeNull(),
        );
        expect(screen.getByText("Removed")).toBeTruthy();
        expect(screen.queryByRole("button", { name: flow.opener })).toBeNull();
      }
    } finally {
      await act(async () => {
        for (const call of held.calls.GetDevice ?? []) call.settle();
      });
    }
  });

  test("a request that succeeds while its confirmation is open redirects", async () => {
    const held = await start();
    const dialog = await open();
    await confirm(dialog);
    const entries = window.history.length;
    await release(held);
    expect(window.location.pathname).toBe(flow.redirect);
    expect(window.history.length).toBe(entries + 1);
  });

  test("a failed request keeps the dialog with its notice and a retry can succeed", async () => {
    const held = await start();
    const dialog = await open();
    await confirm(dialog);
    await release(
      held,
      new ConnectError("the request failed", Code.Unavailable),
    );
    expect(window.location.pathname).toBe(
      new URL(flow.path, "http://x").pathname,
    );
    expect(dialog.querySelector(".notice-error")).not.toBeNull();
    await confirm(dialog);
    expect(held.calls[flow.method]).toHaveLength(2);
    await act(async () => {
      held.calls[flow.method]?.[1]?.settle();
    });
    await settle(100);
    expect(window.location.pathname).toBe(flow.redirect);
  });
});
