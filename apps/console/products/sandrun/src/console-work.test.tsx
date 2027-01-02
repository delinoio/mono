// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import type { DescMethodUnary, MessageInitShape } from "@bufbuild/protobuf";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { AuditAction, AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  GuestOs,
  RequestEndReason,
  RequestState,
  Role,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionService,
  type ListDevSessionsResponse,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import {
  type ListRequestsRequest,
  type ListRequestsResponseSchema,
  type ListRunnersResponse,
  type Request,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  type InfiniteData,
  onlineManager,
  QueryClient,
} from "@tanstack/react-query";
import {
  DEV_SESSION_REFRESH_CASES,
  devSessionRefreshFixture,
} from "../e2e/dev-session-refresh-fixture.ts";
import {
  MEMBER_SESSION_LABEL,
  REMOVED_MEMBER_ID,
  memberRemovalFixture,
} from "../e2e/member-removal-fixture.ts";
import {
  requestCancellationFixture,
  requestCancellationLongListFixture,
} from "../e2e/request-cancellation-fixture.ts";
import {
  editProfile,
  ownSessionDelete,
  runnerDelete,
  type WorkListMode,
  workDialogOpenings,
  workDialogPermissionFixture,
} from "../e2e/work-dialog-permission-fixture.ts";
import { invalidateServices, MAX_PAGE_SIZE, PAGE_SIZE } from "./api.ts";
import { formatTime } from "./format.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  CANCEL,
  renderConsole,
  settle,
  click,
  holdDialogExit,
  waitForDialogExit,
  UNMOUNTED_ON_DISMISSAL,
  type,
  refetch,
  gatedTransport,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("work management dialogs and organization role refresh", () => {
  function renderWorkDialog(
    opening: (typeof workDialogOpenings)[number],
    base = createMockTransport(),
  ) {
    const fixture = workDialogPermissionFixture(base);
    const path = `/orgs/${MOCK_IDS.acme}/${opening.page}`;
    const queryClient = renderConsole(path, { transport: fixture.transport });
    return {
      ...fixture,
      path,
      async refreshRole(role: Role) {
        const readCount = fixture.organizationReads.length;
        fixture.setRole(role);
        await act(() => invalidateServices(queryClient, OrganizationService));
        expect(fixture.organizationReads.slice(readCount)).toEqual([role]);
      },
    };
  }

  async function controls(opening: (typeof workDialogOpenings)[number]) {
    const row = await waitFor(() => {
      const match = screen
        .getAllByRole(opening.rowRole)
        .find((element) => element.textContent?.includes(opening.row));
      expect(match).toBeDefined();
      return match!;
    });
    const opener =
      opening.opener === "Create runner profile" ? screen : within(row);
    return {
      row,
      opener,
      async open() {
        await click(
          await opener.findByRole("button", {
            name: opening.opener,
          }),
        );
        return screen.findByRole(opening.role, { name: opening.title });
      },
    };
  }

  test.each(workDialogOpenings)(
    "dismisses $title when the caller loses permission",
    async (opening) => {
      const { mutations, path, refreshRole } = renderWorkDialog(opening);
      const { row, opener, open } = await controls(opening);
      const dialog = await open();
      const form = within(dialog);
      if (opening.draftDefault !== undefined) {
        await type(form.getByLabelText("Name"), "unsent-draft");
      }
      const submit = form.getByRole("button", { name: opening.action });
      const endExit = holdDialogExit(dialog);

      await refreshRole(Role.MEMBER);

      if (UNMOUNTED_ON_DISMISSAL.has(opening.title)) {
        await waitFor(() => expect(submit.isConnected).toBe(false));
      } else {
        await waitForDialogExit(dialog);
        await click(submit);
        expect(mutations).toEqual([]);
        await endExit();
      }
      expect(opener.queryByRole("button", { name: opening.opener })).toBeNull();
      expect(row.isConnected).toBe(true);
      expect(window.location.pathname).toBe(path);
      expect(mutations).toEqual([]);

      await refreshRole(Role.ADMIN);

      await opener.findByRole("button", { name: opening.opener });
      expect(
        screen.queryByRole(opening.role, { name: opening.title }),
      ).toBeNull();
      const reopened = within(await open());
      if (opening.draftDefault !== undefined) {
        expect(reopened.getByLabelText("Name")).toHaveProperty(
          "value",
          opening.draftDefault,
        );
      }
      expect(mutations).toEqual([]);
    },
  );

  test("keeps a profile draft and submits it after an admin refresh", async () => {
    const { refreshRole, mutations } = renderWorkDialog(editProfile);
    const { open } = await controls(editProfile);
    const dialog = await open();
    const form = within(dialog);
    const name = form.getByLabelText("Name");
    await type(name, "linux-build-updated");

    await refreshRole(Role.ADMIN);

    expect(screen.getByRole("dialog", { name: editProfile.title })).toBe(
      dialog,
    );
    expect(name).toHaveProperty("value", "linux-build-updated");
    await click(form.getByRole("button", { name: editProfile.action }));
    await waitFor(() => expect(mutations[0]?.result).toBeDefined());
    expect(mutations).toHaveLength(1);
    expect(mutations[0]).toMatchObject({
      method: "UpdateRunnerProfile",
      input: {
        runnerProfileId: MOCK_IDS.linuxProfile,
        profile: { name: "linux-build-updated" },
        updateMask: { paths: ["name"] },
      },
    });
    expect(mutations[0]?.error).toBeUndefined();
    expect(await screen.findByText(/linux-build-updated ·/)).toBeTruthy();
  });

  test("keeps the caller's dev session confirmation after a downgrade", async () => {
    const { refreshRole, mutations } = renderWorkDialog(ownSessionDelete);
    const { open } = await controls(ownSessionDelete);
    const dialog = await open();

    await refreshRole(Role.MEMBER);

    expect(
      screen.getByRole("alertdialog", { name: ownSessionDelete.title }),
    ).toBe(dialog);
    await click(
      within(dialog).getByRole("button", { name: ownSessionDelete.action }),
    );
    expect(mutations).toMatchObject([
      {
        method: "DeleteDevSession",
        input: { devSessionId: MOCK_IDS.queuedDev },
      },
    ]);
  });

  /**
   * Changes the selected row in the exact cached list and clicks the
   * still-connected, enabled confirmation in one synchronous step. React cannot
   * commit the cache change before the click handler runs, so this reaches the
   * submit guard that reads the fresh cache. A click on a button that the
   * browser already removed never reaches React, so it cannot do this.
   */
  async function confirmAfterListChange(
    queryClient: QueryClient,
    list: { method: "ListRunners" | "ListDevSessions"; selectedId: string },
    mode: WorkListMode,
    confirm: HTMLElement,
  ) {
    const [query, ...others] = queryClient.getQueryCache().findAll({
      predicate: (candidate) =>
        (candidate.queryKey[1] as { methodName?: string } | undefined)
          ?.methodName === list.method,
    });
    if (!query || others.length > 0) {
      throw new Error("expected exactly one cached list");
    }
    expect(confirm.isConnected).toBe(true);
    expect(confirm).toHaveProperty("disabled", false);
    await act(async () => {
      switch (mode) {
        case "active":
          break;
        case "unavailable":
          // A transient refresh failure keeps the former data behind the
          // error, as the browser fixture does.
          query.setState({
            status: "error",
            error: new ConnectError(
              "Fixture refresh failed.",
              Code.Unavailable,
            ),
          });
          break;
        default:
          if (list.method === "ListRunners") {
            queryClient.setQueryData<InfiniteData<ListRunnersResponse>>(
              query.queryKey,
              (former) =>
                former && {
                  ...former,
                  pages: former.pages.map((page) => ({
                    ...page,
                    runners:
                      mode === "missing"
                        ? page.runners.filter(
                            (runner) => runner.runnerId !== list.selectedId,
                          )
                        : page.runners.map((runner) =>
                            runner.runnerId === list.selectedId
                              ? {
                                  ...runner,
                                  state:
                                    mode === "ended"
                                      ? RunnerState.DELETED
                                      : RunnerState.DELETING,
                                }
                              : runner,
                          ),
                  })),
                },
            );
          } else {
            queryClient.setQueryData<InfiniteData<ListDevSessionsResponse>>(
              query.queryKey,
              (former) =>
                former && {
                  ...former,
                  pages: former.pages.map((page) => ({
                    ...page,
                    devSessions:
                      mode === "missing"
                        ? page.devSessions.filter(
                            (session) =>
                              session.devSessionId !== list.selectedId,
                          )
                        : page.devSessions.map((session) =>
                            session.devSessionId === list.selectedId
                              ? { ...session, state: RequestState.ENDED }
                              : session,
                          ),
                  })),
                },
            );
          }
      }
      fireEvent.click(confirm);
    });
    await settle();
  }

  for (const { opening, list, modes } of [
    {
      opening: runnerDelete,
      list: { method: "ListRunners", selectedId: MOCK_IDS.warmRunner },
      modes: ["ended", "missing", "deleting"],
    },
    {
      opening: ownSessionDelete,
      list: { method: "ListDevSessions", selectedId: MOCK_IDS.queuedDev },
      modes: ["ended", "missing"],
    },
  ] as const) {
    test.each(modes)(
      `submits no ${opening.page} deletion when the cached row is %s before the dialog closes`,
      async (mode) => {
        const { mutations, ...fixture } = workDialogPermissionFixture(
          createMockTransport(),
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/${opening.page}`,
          {
            transport: fixture.transport,
          },
        );
        const { open } = await controls(opening);
        const dialog = await open();
        const confirm = within(dialog).getByRole("button", {
          name: opening.action,
        });

        await confirmAfterListChange(queryClient, list, mode, confirm);

        expect(mutations).toEqual([]);
        await waitFor(() => expect(dialog.isConnected).toBe(false));
        expect(mutations).toEqual([]);
      },
    );

    test.each(["active", "unavailable"] as const)(
      `submits the ${opening.page} deletion when the cached row stays %s`,
      async (mode) => {
        const { mutations, ...fixture } = workDialogPermissionFixture(
          createMockTransport(),
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/${opening.page}`,
          {
            transport: fixture.transport,
          },
        );
        const { open } = await controls(opening);
        const dialog = await open();
        const confirm = within(dialog).getByRole("button", {
          name: opening.action,
        });

        await confirmAfterListChange(queryClient, list, mode, confirm);

        expect(mutations).toMatchObject([
          opening.page === "runners"
            ? { method: "DeleteRunner", input: { runnerId: list.selectedId } }
            : {
                method: "DeleteDevSession",
                input: { devSessionId: list.selectedId },
              },
        ]);
      },
    );
  }

  test("refreshes profiles when a save sent before the downgrade succeeds", async () => {
    const { transport, calls } = gatedTransport("UpdateRunnerProfile");
    const { refreshRole } = renderWorkDialog(editProfile, transport);
    const { open } = await controls(editProfile);
    const dialog = await open();
    const form = within(dialog);
    await type(form.getByLabelText("Name"), "linux-build-updated");
    await click(form.getByRole("button", { name: editProfile.action }));
    expect(calls).toHaveLength(1);

    await refreshRole(Role.MEMBER);
    await waitFor(() => expect(dialog.isConnected).toBe(false));
    await act(async () => calls[0].settle());

    expect(await screen.findByText(/linux-build-updated ·/)).toBeTruthy();
    expect(calls).toHaveLength(1);
  });
});

describe("audit", () => {
  function auditActions(table: HTMLElement) {
    return within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[1]!.textContent);
  }

  test("shows the seeded audit events newest first", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`);

    const table = await screen.findByRole("table", { name: "Audit events" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(3);
    expect(auditActions(table)).toEqual([
      "Dev session created",
      "Dev session created",
      "OwnSand link set",
    ]);
    expect(within(rows[0]!).getByText(MOCK_IDS.queuedDev)).toBeTruthy();
    expect(within(rows[1]!).getByText(MOCK_IDS.devSessionOther)).toBeTruthy();
    expect(within(rows[2]!).getByText(MOCK_IDS.ownsandAcmeLink)).toBeTruthy();
  });

  test("shows a request cancellation before the seeded audit events", async () => {
    const transport = createMockTransport();
    await createClient(WorkService, transport).cancelRequest({
      organizationId: MOCK_IDS.acme,
      requestId: MOCK_IDS.queuedJob,
    });
    renderConsole(`/orgs/${MOCK_IDS.acme}/audit`, { transport });

    const table = await screen.findByRole("table", { name: "Audit events" });
    expect(auditActions(table)).toEqual([
      "Request canceled",
      "Dev session created",
      "Dev session created",
      "OwnSand link set",
    ]);
  });

  test("lists one audit event per page in newest-first order", async () => {
    const client = createClient(AuditService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const all = await client.listAuditEvents({ organizationId });
    const first = await client.listAuditEvents({ organizationId, pageSize: 1 });
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });

    expect(first.events).toMatchObject([
      { action: AuditAction.DEV_SESSION_CREATED, targetId: MOCK_IDS.queuedDev },
    ]);
    expect(second.events).toMatchObject([
      {
        action: AuditAction.DEV_SESSION_CREATED,
        targetId: MOCK_IDS.devSessionOther,
      },
    ]);
    expect(second.nextPageToken).not.toBe("");
    const third = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: second.nextPageToken,
    });
    expect(third.events).toMatchObject([
      {
        action: AuditAction.OWNSAND_LINK_SET,
        targetId: MOCK_IDS.ownsandAcmeLink,
      },
    ]);
    expect([...first.events, ...second.events, ...third.events]).toEqual(
      all.events,
    );
    // A full page returns the last event ID, so the list ends with an empty
    // terminal page, as in the production API.
    expect(third.nextPageToken).toBe(third.events[0].auditEventId);
    const terminal = await client.listAuditEvents({
      organizationId,
      pageSize: 1,
      pageToken: third.nextPageToken,
    });
    expect(terminal.events).toEqual([]);
    expect(terminal.nextPageToken).toBe("");
  });
});

describe("work", () => {
  test("updates queue wait from the local clock without refetching requests", async () => {
    rs.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    try {
      const organizationId = MOCK_IDS.acme;
      const now = Date.now();
      const mock = createMockTransport({
        workFixtures: [
          {
            organizationId,
            requests: [
              {
                requestId: "canceled-before-start",
                sourceKey: "Canceled fixture",
                state: RequestState.CANCELED,
                queuedAt: timestampFromMs(now - 15 * 60_000),
                endedAt: timestampFromMs(now - 13 * 60_000),
              },
              {
                requestId: "missing-queue-timestamp",
                sourceKey: "Undated fixture",
                state: RequestState.QUEUED,
              },
            ],
          },
        ],
      });
      const calls: DescMethodUnary[] = [];
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          calls.push(method);
          return mock.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${organizationId}/requests`, { transport });
      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );

      const table = within(
        await screen.findByRole("table", { name: "Requests" }),
      );
      const queueWaitColumn = table
        .getAllByRole("columnheader")
        .indexOf(table.getByRole("columnheader", { name: "Queue wait" }));
      const queueWait = (name: RegExp) =>
        within(table.getByRole("row", { name })).getAllByRole("cell")[
          queueWaitColumn
        ].textContent;
      const readWaits = () => [
        queueWait(/test \(ubuntu\)/),
        queueWait(/build \(ubuntu\)/),
        queueWait(/Canceled fixture/),
        queueWait(/Undated fixture/),
      ];
      expect(readWaits()).toEqual(["4 min", "1 min", "2 min", "—"]);
      const callsBeforeTick = calls.length;
      expect(
        calls.filter((method) => method === WorkService.method.listRequests),
      ).toHaveLength(2);

      await act(async () => rs.advanceTimersByTime(59_999));
      expect(readWaits()).toEqual(["4 min", "1 min", "2 min", "—"]);
      await act(async () => rs.advanceTimersByTime(1));
      expect(readWaits()).toEqual(["5 min", "1 min", "2 min", "—"]);
      expect(calls).toHaveLength(callsBeforeTick);

      expect(rs.getTimerCount()).toBe(1);
      cleanup();
      expect(rs.getTimerCount()).toBe(0);
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test("shows active requests in queue order and can include ended requests", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`);
    const table = await screen.findByRole("table", { name: "Requests" });
    expect(
      screen.getByText(
        "The list shows GitHub Actions jobs and dev sessions, plus historical requests from retired workload kinds. Active requests are sorted by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first. A request that changes while more pages load, including one that ends, keeps its loaded position until the list reloads.",
      ),
    ).toBeTruthy();
    const requestIds = (table: HTMLElement) =>
      within(table)
        .getAllByRole("row")
        .slice(1)
        .map((row) => row.querySelector("code")?.title);
    const active = [
      MOCK_IDS.runningJob,
      MOCK_IDS.queuedJob,
      MOCK_IDS.queuedDev,
    ];
    expect(requestIds(table)).toEqual(active);

    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));

    const updatedTable = await screen.findByRole("table", {
      name: "Requests",
    });
    expect(requestIds(updatedTable)).toEqual([...active, MOCK_IDS.endedJob]);
  });

  test("reflects the selected state in Show ended requests", async () => {
    // The mock derives its rows from the states, so only the recorded
    // request shows which includeEnded value the page sent.
    const mock = createMockTransport();
    const firstPages: ListRequestsRequest[] = [];
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (method.name === WorkService.method.listRequests.name) {
            const input = args[3] as ListRequestsRequest;
            if (input.pageToken === "") firstPages.push(input);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    await screen.findByRole("table", { name: "Requests" });
    const expectSent = (states: RequestState[], includeEnded: boolean) =>
      waitFor(() => {
        const sent = firstPages.at(-1);
        expect(sent?.states).toEqual(states);
        expect(sent?.includeEnded).toBe(includeEnded);
      });
    const showEnded = () =>
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: "Show ended requests",
      });
    const requestIds = async () =>
      within(await screen.findByRole("table", { name: "Requests" }))
        .getAllByRole("row")
        .slice(1)
        .map((row) => row.querySelector("code")?.title);
    const chooseState = async (name: string) => {
      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name }));
    };
    const expectHistory = (checked: boolean, disabled: boolean) =>
      waitFor(() => {
        expect(showEnded().getAttribute("aria-checked")).toBe(String(checked));
        expect(
          showEnded().disabled || showEnded().ariaDisabled === "true",
        ).toBe(disabled);
      });

    expect(showEnded().getAttribute("aria-checked")).toBe("false");

    // An ended state is checked and disabled; All states restores the
    // unchecked preference.
    await chooseState("Ended");
    await expectHistory(true, true);
    await expectSent([RequestState.ENDED], true);
    await waitFor(async () =>
      expect(await requestIds()).toEqual([MOCK_IDS.endedJob]),
    );
    await chooseState("All states");
    await expectHistory(false, false);
    await expectSent([], false);
    await waitFor(async () =>
      expect(await requestIds()).not.toContain(MOCK_IDS.endedJob),
    );

    // An active state is unchecked and disabled; All states restores the
    // checked preference.
    await click(showEnded());
    await expectHistory(true, false);
    await chooseState("Running");
    await expectHistory(false, true);
    await expectSent([RequestState.RUNNING], false);
    await waitFor(async () =>
      expect(await requestIds()).toEqual([MOCK_IDS.runningJob]),
    );
    await chooseState("All states");
    await expectHistory(true, false);
    await expectSent([], true);
    await waitFor(async () =>
      expect(await requestIds()).toEqual(
        expect.arrayContaining([MOCK_IDS.runningJob, MOCK_IDS.endedJob]),
      ),
    );

    // A terminal state without rows still shows the checked, disabled box.
    await chooseState("Failed");
    await expectHistory(true, true);
    expect(await screen.findByText("No requests match")).toBeTruthy();
  });

  test("explains a paused Requests filter while offline and resumes when online", async () => {
    const mock = createMockTransport();
    const calls: DescMethodUnary[] = [];
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        if (method.name === WorkService.method.listRequests.name) {
          calls.push(method);
        }
        return mock.unary(method, ...args);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
    await screen.findByRole("table", { name: "Requests" });
    expect(calls).toHaveLength(1);

    try {
      await act(async () => {
        onlineManager.setOnline(false);
      });
      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name: "Failed" }));

      expect(
        await screen.findByText(
          "You are offline. Loading is paused until the connection returns.",
        ),
      ).toBeTruthy();
      expect(
        screen.queryByRole("status", { name: "Loading requests" }),
      ).toBeNull();
      expect(screen.queryByRole("table", { name: "Requests" })).toBeNull();
      expect(calls).toHaveLength(1);

      await act(async () => {
        onlineManager.setOnline(true);
      });
      expect(await screen.findByText("No requests match")).toBeTruthy();
      expect(
        screen.queryByText(
          "You are offline. Loading is paused until the connection returns.",
        ),
      ).toBeNull();
      expect(calls).toHaveLength(2);
    } finally {
      await act(async () => {
        onlineManager.setOnline(true);
      });
    }
  });

  test("pages active requests before ended requests in descending end time", async () => {
    const client = createClient(WorkService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const time = Date.now();
    const clock = rs.spyOn(Date, "now").mockReturnValue(time);
    try {
      await client.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedJob,
      });
      clock.mockReturnValue(time + 1);
      await client.cancelRequest({
        organizationId,
        requestId: MOCK_IDS.queuedDev,
      });
    } finally {
      clock.mockRestore();
    }

    const expected = [
      MOCK_IDS.runningJob,
      MOCK_IDS.queuedDev,
      MOCK_IDS.queuedJob,
      MOCK_IDS.endedJob,
    ];
    let token = "";
    for (const [index, requestId] of expected.entries()) {
      const page = await client.listRequests({
        organizationId,
        includeEnded: true,
        pageSize: 1,
        pageToken: token,
      });
      expect(page.requests.map((request) => request.requestId)).toEqual([
        requestId,
      ]);
      token = page.nextPageToken;
      expect(token === "").toBe(index === expected.length - 1);
    }
  });

  test("canceling a request needs a confirmation", async () => {
    const { transport, calls } = gatedTransport("CancelRequest");
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
    const table = within(
      await screen.findByRole("table", { name: "Requests" }),
    );
    const jobName = /acme-robotics\/firmware · test \(ubuntu\)/;
    const cancelJob = () =>
      within(table.getByRole("row", { name: jobName })).getByRole("button", {
        name: CANCEL,
      });
    const dialogName = "Cancel this request?";

    await click(cancelJob());
    const dialog = within(
      await screen.findByRole("alertdialog", { name: dialogName }),
    );
    expect(calls).toHaveLength(0);
    expect(cancelJob()).toBeTruthy();

    await click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog", { name: dialogName })).toBeNull();
    expect(calls).toHaveLength(0);
    expect(cancelJob()).toBeTruthy();

    await click(cancelJob());
    const reopenedDialog = within(
      await screen.findByRole("alertdialog", { name: dialogName }),
    );
    await click(reopenedDialog.getByRole("button", { name: "Cancel request" }));
    expect(calls).toHaveLength(1);
    expect(calls[0].input).toMatchObject({
      organizationId: MOCK_IDS.acme,
      requestId: MOCK_IDS.queuedJob,
    });
    expect(cancelJob()).toBeTruthy();

    await act(async () => calls[0].settle());
    await waitFor(() =>
      expect(table.queryByRole("row", { name: jobName })).toBeNull(),
    );
    for (const name of [/windows-dev/]) {
      const row = table.getByRole("row", { name });
      expect(within(row).getByRole("button", { name: CANCEL })).toBeTruthy();
    }
    expect(calls).toHaveLength(1);
  });

  test("a reopened cancellation confirmation waits for the request in flight", async () => {
    const { transport, calls } = gatedTransport("CancelRequest");
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
    const table = within(
      await screen.findByRole("table", { name: "Requests" }),
    );
    const jobName = /acme-robotics\/firmware · test \(ubuntu\)/;
    const cancelJob = () =>
      within(table.getByRole("row", { name: jobName })).getByRole("button", {
        name: CANCEL,
      });
    const dialogName = "Cancel this request?";
    const openDialog = async () =>
      within(await screen.findByRole("alertdialog", { name: dialogName }));

    await click(cancelJob());
    const first = await openDialog();
    await click(first.getByRole("button", { name: "Cancel request" }));
    expect(calls).toHaveLength(1);

    // Dismiss the dialog while the first request is still in flight.
    await click(first.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog", { name: dialogName })).toBeNull();

    // The row stays queued, so the same confirmation opens again.
    await click(cancelJob());
    const reopened = await openDialog();
    const confirm = reopened.getByRole("button", { name: "Cancel request" });
    expect((confirm as HTMLButtonElement).disabled).toBe(true);
    await click(confirm);
    expect(calls).toHaveLength(1);

    await act(async () => calls[0].settle());
    await waitFor(() =>
      expect(table.queryByRole("row", { name: jobName })).toBeNull(),
    );
    expect(calls).toHaveLength(1);
  });

  test("a failed cancellation releases a closed confirmation for another try", async () => {
    const { transport, calls } = gatedTransport("CancelRequest");
    renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
    const table = within(
      await screen.findByRole("table", { name: "Requests" }),
    );
    const jobName = /acme-robotics\/firmware · test \(ubuntu\)/;
    const cancelJob = () =>
      within(table.getByRole("row", { name: jobName })).getByRole("button", {
        name: CANCEL,
      });
    const dialogName = "Cancel this request?";
    const openDialog = async () =>
      within(await screen.findByRole("alertdialog", { name: dialogName }));

    await click(cancelJob());
    const first = await openDialog();
    await click(first.getByRole("button", { name: "Cancel request" }));
    await click(first.getByRole("button", { name: "Cancel" }));

    await act(async () =>
      calls[0].settle(new ConnectError("Unavailable", Code.Unavailable)),
    );
    await click(cancelJob());
    const reopened = await openDialog();
    const confirm = reopened.getByRole("button", { name: "Cancel request" });
    expect((confirm as HTMLButtonElement).disabled).toBe(false);
    await click(confirm);
    expect(calls).toHaveLength(2);
    await act(async () => calls[1].settle());
  });

  describe("stale request cancellation", () => {
    const requestPage = `/orgs/${MOCK_IDS.acme}/requests`;
    const queuedJob = /acme-robotics\/firmware · test \(ubuntu\)/;
    const rejection = "The request is no longer queued.";
    const attemptChanged =
      "The selected attempt changed. The request is queued again and can be canceled.";
    const dialog = () =>
      screen.queryByRole("alertdialog", { name: "Cancel this request?" });
    const jobRow = () => screen.getByRole("row", { name: queuedJob });
    const cancelJob = () =>
      within(jobRow()).queryByRole("button", { name: CANCEL });

    async function openCancellation(rowName: RegExp) {
      const row = await screen.findByRole("row", { name: rowName });
      await click(within(row).getByRole("button", { name: CANCEL }));
      return within(
        await screen.findByRole("alertdialog", {
          name: "Cancel this request?",
        }),
      );
    }

    async function submitCancellation() {
      const confirmation = await openCancellation(queuedJob);
      await click(confirmation.getByRole("button", { name: "Cancel request" }));
      return confirmation;
    }

    test("keeps cancellation pending after Escape, Audit and Back", async () => {
      const { transport, calls } = gatedTransport("CancelRequest");
      renderConsole(
        `${requestPage}?kind=${WorkloadKind.GITHUB_JOB}&state=${RequestState.QUEUED}`,
        { transport },
      );
      await submitCancellation();
      expect(calls).toHaveLength(1);
      expect(calls[0].input).toMatchObject({
        requestId: MOCK_IDS.queuedJob,
        expectedStartAttempts: 0,
      });

      await act(async () =>
        fireEvent.keyDown(screen.getByRole("alertdialog"), { key: "Escape" }),
      );
      await waitFor(() => expect(dialog()).toBeNull());
      await click(screen.getByRole("link", { name: /Audit/ }));
      await screen.findByRole("table", { name: "Audit events" });
      await act(async () => window.history.back());

      const reopened = await openCancellation(queuedJob);
      const confirm = reopened.getByRole("button", {
        name: "Cancel request",
      }) as HTMLButtonElement;
      expect(confirm.disabled).toBe(true);
      await click(confirm);
      expect(calls).toHaveLength(1);

      await act(async () =>
        calls[0].settle(new ConnectError("Unavailable", Code.Unavailable)),
      );
      await waitFor(() => expect(confirm.disabled).toBe(false));
      await click(confirm);
      expect(calls).toHaveLength(2);
      await act(async () => calls[1].settle());
    });

    test("allows a new queue attempt while the previous cancellation is pending", async () => {
      let requests: Request[] = [];
      const mock = createMockTransport({
        onSeededRequests(organizationId, rows) {
          if (organizationId === MOCK_IDS.acme) requests = rows;
        },
      });
      const { transport, calls } = gatedTransport("CancelRequest", mock);
      const client = renderConsole(requestPage, { transport });
      await submitCancellation();

      const index = requests.findIndex(
        (r) => r.requestId === MOCK_IDS.queuedJob,
      );
      requests[index] = { ...requests[index], startAttempts: 1 };
      await refetch(client);
      await waitFor(() => expect(dialog()).toBeNull());
      await submitCancellation();
      expect(calls.map((call) => call.input)).toMatchObject([
        { requestId: MOCK_IDS.queuedJob, expectedStartAttempts: 0 },
        { requestId: MOCK_IDS.queuedJob, expectedStartAttempts: 1 },
      ]);
      await act(async () => calls[0].settle());
      await act(async () => calls[1].settle());
      await waitFor(() => expect(dialog()).toBeNull());
    });

    test.each(["running", "ended", "requeued"] as const)(
      "retires the rejected queue attempt while refreshing a %s request",
      async (outcome) => {
        const fixture = requestCancellationFixture(createMockTransport);
        renderConsole(requestPage, { transport: fixture.transport });

        await submitCancellation();
        await act(async () => fixture.completeCancellation(outcome));
        const message = await screen.findByText(rejection);
        expect(message.closest('[role="alert"]')).not.toBeNull();
        await waitFor(() => expect(dialog()).toBeNull());
        expect(jobRow().textContent).toContain("Queued");
        expect(cancelJob()).toBeNull();
        expect(fixture.state.cancellations).toEqual([MOCK_IDS.queuedJob]);
        await waitFor(() => expect(fixture.state.refreshCalls).toBe(1));

        await act(async () => fixture.completeRefresh());
        if (outcome === "running") {
          await waitFor(() =>
            expect(jobRow().textContent).toContain("Running"),
          );
          expect(cancelJob()).toBeNull();
        } else if (outcome === "ended") {
          await waitFor(() => {
            expect(screen.queryByRole("row", { name: queuedJob })).toBeNull();
          });
        } else {
          await waitFor(() => expect(cancelJob()).not.toBeNull());
          const changed = await screen.findByText(attemptChanged);
          expect(changed.closest('[role="alert"]')).not.toBeNull();
          expect(screen.queryByText(rejection)).toBeNull();
        }
      },
    );

    test("hides the rejection notice when filters remove the rejected request", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      await submitCancellation();
      await act(async () => {
        fixture.completeCancellation("running");
        fixture.completeRefresh();
      });
      const message = await screen.findByText(rejection);
      expect(message.closest('[role="alert"]')).not.toBeNull();

      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name: "Failed" }));
      expect(await screen.findByText("No requests match")).toBeTruthy();
      expect(screen.queryByText(rejection)).toBeNull();

      await click(screen.getByRole("combobox", { name: "State" }));
      await click(await screen.findByRole("option", { name: "All states" }));
      expect(
        (await screen.findByText(rejection)).closest('[role="alert"]'),
      ).not.toBeNull();
    });

    test("keeps the rejection focused at the final row when a refresh removes the request", async () => {
      const fixture = requestCancellationLongListFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      const table = await screen.findByRole("table", { name: "Requests" });
      const finalRow = await screen.findByRole("row", {
        name: /acme-robotics\/firmware · job 30/,
      });
      await click(within(finalRow).getByRole("button", { name: CANCEL }));
      const confirmation = within(
        await screen.findByRole("alertdialog", {
          name: "Cancel this request?",
        }),
      );
      await click(confirmation.getByRole("button", { name: "Cancel request" }));
      await act(async () => fixture.completeCancellation());
      const notice = (await screen.findByText(rejection)).closest<HTMLElement>(
        '[role="alert"]',
      );
      expect(notice).not.toBeNull();
      await waitFor(() => expect(dialog()).toBeNull());
      expect(document.activeElement).toBe(notice);

      await act(async () => fixture.completeRefresh());
      await waitFor(() =>
        expect(screen.queryByRole("row", { name: /job 30/ })).toBeNull(),
      );
      const refreshedNotice = (
        await screen.findByText(rejection)
      ).closest<HTMLElement>('[role="alert"]');
      expect(refreshedNotice).not.toBeNull();
      expect(document.activeElement).toBe(refreshedNotice);
      expect(
        within(table).getAllByRole("button", { name: CANCEL }),
      ).toHaveLength(29);
      const rows = within(table).getAllByRole("row");
      expect(rows.at(-1)?.contains(refreshedNotice)).toBe(true);
    });

    test("keeps focus on the rejection when a refresh empties the list", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(
        `${requestPage}?kind=${WorkloadKind.GITHUB_JOB}&state=${RequestState.QUEUED}`,
        { transport: fixture.transport },
      );
      const table = await screen.findByRole("table", { name: "Requests" });
      expect(
        within(table).getAllByRole("button", { name: CANCEL }),
      ).toHaveLength(1);
      await submitCancellation();
      await act(async () => fixture.completeCancellation("ended"));
      const notice = (await screen.findByText(rejection)).closest<HTMLElement>(
        '[role="alert"]',
      );
      expect(notice).not.toBeNull();
      await waitFor(() => expect(dialog()).toBeNull());
      expect(document.activeElement).toBe(notice);

      await act(async () => fixture.completeRefresh());
      expect(await screen.findByText("No requests match")).toBeTruthy();
      expect(screen.queryByRole("table", { name: "Requests" })).toBeNull();
      const refreshedNotice = (
        await screen.findByText(rejection)
      ).closest<HTMLElement>('[role="alert"]');
      expect(refreshedNotice).not.toBeNull();
      expect(document.activeElement).toBe(refreshedNotice);
    });

    test("explains a requeued attempt and cancels the new attempt with its count", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      await submitCancellation();
      await act(async () => fixture.completeCancellation("requeued"));
      await screen.findByText(rejection);

      await act(async () => fixture.completeRefresh());
      const changed = await screen.findByText(attemptChanged);
      expect(changed.closest('[role="alert"]')).not.toBeNull();
      expect(screen.queryByText(rejection)).toBeNull();
      expect(jobRow().textContent).toContain("Queued");

      const cancel = cancelJob();
      expect(cancel).not.toBeNull();
      await click(cancel!);
      const confirmation = within(
        await screen.findByRole("alertdialog", {
          name: "Cancel this request?",
        }),
      );
      await click(confirmation.getByRole("button", { name: "Cancel request" }));
      await waitFor(() =>
        expect(fixture.state.expectedStartAttempts).toEqual([0, 1]),
      );
      expect(fixture.state.cancellations).toEqual([
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedJob,
      ]);
      await waitFor(() =>
        expect(screen.queryByRole("row", { name: queuedJob })).toBeNull(),
      );
    });

    test("refetches Dev Sessions after the server rejects a cancellation", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      let devSessionReads = 0;
      const transport: Transport = {
        ...fixture.transport,
        unary(method, ...args) {
          if (method.name === "ListDevSessions") devSessionReads += 1;
          return fixture.transport.unary(method, ...args);
        },
      };
      renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
        transport,
        staleTime: 10_000,
      });
      await screen.findByRole("table", { name: "Dev sessions" });
      const initialReads = devSessionReads;
      expect(initialReads).toBeGreaterThan(0);

      // Leaving and returning within the stale time reuses the cached list.
      await click(screen.getByRole("link", { name: "Requests" }));
      await submitCancellation();
      await act(async () => {
        fixture.completeCancellation("ended");
        fixture.completeRefresh();
      });
      await waitFor(() => expect(fixture.state.refreshCalls).toBe(1));

      await click(screen.getByRole("link", { name: "Dev sessions" }));
      await waitFor(() =>
        expect(devSessionReads).toBeGreaterThan(initialReads),
      );
    });

    test("keeps the stale action hidden when refresh fails, including after returning to Requests", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      await submitCancellation();
      await act(async () => {
        fixture.completeCancellation("running");
        fixture.completeRefresh(true);
      });

      const retry = await screen.findByRole("button", { name: "Try again" });
      expect(retry.hasAttribute("disabled")).toBe(false);
      expect(cancelJob()).toBeNull();
      await click(screen.getByRole("link", { name: "Runners" }));
      await click(screen.getByRole("link", { name: "Requests" }));
      expect(jobRow().textContent).toContain("Queued");
      expect(cancelJob()).toBeNull();

      fixture.completeRefresh();
      await click(await screen.findByRole("button", { name: "Try again" }));
      await waitFor(() => expect(jobRow().textContent).toContain("Running"));
      expect(fixture.state.cancellations).toEqual([MOCK_IDS.queuedJob]);
    });

    test("refreshes after a late rejection and preserves the next confirmation", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      const first = await submitCancellation();
      await click(first.getByRole("button", { name: "Cancel" }));
      const next = await openCancellation(/windows-dev/);

      await act(async () => {
        fixture.completeCancellation("running");
        fixture.completeRefresh();
      });
      await waitFor(() => expect(jobRow().textContent).toContain("Running"));
      expect(dialog()).not.toBeNull();
      expect(screen.queryByText(rejection)).toBeNull();

      await click(next.getByRole("button", { name: "Cancel request" }));
      expect(fixture.state.cancellations).toEqual([
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedDev,
      ]);
    });

    test("allows a retry after Unavailable and refreshes after success", async () => {
      const fixture = requestCancellationFixture(createMockTransport);
      renderConsole(requestPage, { transport: fixture.transport });
      const confirmation = await submitCancellation();
      await act(async () => fixture.completeCancellation("unavailable"));

      const retry = confirmation.getByRole("button", {
        name: "Cancel request",
      });
      expect((await confirmation.findByRole("alert")).textContent).toContain(
        "SandRun is not available right now.",
      );
      expect(retry.hasAttribute("disabled")).toBe(false);
      expect(fixture.state.refreshCalls).toBe(0);
      await click(retry);

      await waitFor(() => {
        expect(dialog()).toBeNull();
        expect(screen.queryByRole("row", { name: queuedJob })).toBeNull();
      });
      expect(fixture.state.cancellations).toEqual([
        MOCK_IDS.queuedJob,
        MOCK_IDS.queuedJob,
      ]);
    });
  });

  describe("request pagination", () => {
    const path = (organizationId: string) => `/orgs/${organizationId}/requests`;
    const request = (number: number, sourceKey = `request-${number}`) => ({
      requestId: `request-${number}`,
      state: RequestState.QUEUED,
      sourceKey,
    });
    const firstPage = Array.from({ length: PAGE_SIZE }, (_, i) =>
      request(i + 1),
    );

    function requestPages(
      listRequests: (
        token: string,
      ) => MessageInitShape<typeof ListRequestsResponseSchema>,
    ) {
      const mock = createMockTransport();
      const calls: ListRequestsRequest[] = [];
      const pages = createRouterTransport((router) => {
        router.service(WorkService, {
          listRequests(req) {
            calls.push(req);
            return listRequests(req.pageToken);
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (method, ...args) =>
          (method.name === WorkService.method.listRequests.name
            ? pages
            : mock
          ).unary(method, ...args),
      };
      return { transport, calls };
    }

    function rows() {
      return within(screen.getByRole("table", { name: "Requests" }))
        .getAllByRole("row")
        .slice(1);
    }

    const sources = () =>
      rows().map((row) => within(row).getAllByRole("cell")[3]?.textContent);

    test.each([
      { role: "admin", organizationId: MOCK_IDS.globex, overlap: true },
      { role: "admin", organizationId: MOCK_IDS.globex, overlap: false },
      { role: "member", organizationId: MOCK_IDS.northwind, overlap: true },
    ])(
      "shows unique requests in order for a $role (overlap: $overlap)",
      async ({ organizationId, role, overlap }) => {
        const later = [request(51), request(52)];
        const continuation = overlap
          ? [request(50, "changed source"), ...later]
          : later;
        const { transport, calls } = requestPages((token) =>
          token === ""
            ? { requests: firstPage, nextPageToken: "50" }
            : { requests: continuation },
        );
        renderConsole(path(organizationId), { transport });

        await click(await screen.findByRole("button", { name: "Show more" }));

        expect(sources()).toEqual(
          [...firstPage, ...later].map((row) => row.sourceKey),
        );
        const boundary = screen.getByRole("row", { name: /\brequest-50\b/ });
        expect(
          within(boundary).queryAllByRole("button", {
            name: CANCEL,
          }),
        ).toHaveLength(role === "admin" ? 1 : 0);
        expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
        expect(
          calls.map(({ pageSize, pageToken }) => [pageSize, pageToken]),
        ).toEqual([
          [PAGE_SIZE, ""],
          [PAGE_SIZE, "50"],
        ]);
      },
    );

    test("shows a repeated terminal request at its original position", async () => {
      const queuedAt = Date.UTC(2026, 0, 1);
      const { transport, calls } = requestPages((token) =>
        token === ""
          ? { requests: firstPage, nextPageToken: "50" }
          : {
              requests: [
                {
                  ...request(25),
                  state: RequestState.EXPIRED,
                  endReason: RequestEndReason.MAX_QUEUE_WAIT,
                  queuedAt: timestampFromMs(queuedAt),
                  endedAt: timestampFromMs(queuedAt + 2 * 60_000),
                },
              ],
            },
      );
      renderConsole(path(MOCK_IDS.globex), { transport });

      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );
      await click(await screen.findByRole("button", { name: "Show more" }));

      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));
      const terminal = within(
        screen.getByRole("row", { name: /\brequest-25\b/ }),
      );
      expect(terminal.getByRole("cell", { name: "Expired" })).toBeTruthy();
      expect(
        terminal.getByRole("cell", { name: "Maximum queue wait reached" }),
      ).toBeTruthy();
      expect(terminal.getByRole("cell", { name: "2 min" })).toBeTruthy();
      expect(terminal.queryByRole("button", { name: CANCEL })).toBeNull();
      const queued = within(
        screen.getByRole("row", { name: /\brequest-49\b/ }),
      );
      expect(queued.getAllByRole("button", { name: CANCEL })).toHaveLength(1);
      expect(
        calls.map(({ pageToken, includeEnded }) => [pageToken, includeEnded]),
      ).toEqual([
        ["", false],
        ["", true],
        ["50", true],
      ]);
    });

    test("explains that a request that ends while paging keeps its loaded position", async () => {
      const queuedAt = Date.UTC(2026, 0, 1);
      const canceled = {
        ...request(1),
        state: RequestState.CANCELED,
        queuedAt: timestampFromMs(queuedAt),
        endedAt: timestampFromMs(queuedAt + 60 * 60_000),
      };
      const olderEnded = {
        ...request(51),
        state: RequestState.ENDED,
        queuedAt: timestampFromMs(queuedAt - 120 * 60_000),
        endedAt: timestampFromMs(queuedAt - 60 * 60_000),
      };
      const finalRequests = [...firstPage.slice(1), canceled, olderEnded];
      const description =
        "The list shows GitHub Actions jobs and dev sessions, plus historical requests from retired workload kinds. Active requests are sorted by priority, highest first, then by queue time, oldest first. When shown, ended requests follow, most recently ended first. A request that changes while more pages load, including one that ends, keeps its loaded position until the list reloads.";
      const paged = requestPages((token) =>
        token === ""
          ? { requests: firstPage, nextPageToken: "50" }
          : { requests: [canceled, olderEnded] },
      );
      renderConsole(path(MOCK_IDS.globex), { transport: paged.transport });
      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );
      await click(await screen.findByRole("button", { name: "Show more" }));

      expect(screen.getByText(description)).toBeTruthy();
      expect(sources()).toEqual([
        ...firstPage.map((row) => row.sourceKey),
        "request-51",
      ]);
      expect(
        rows().map((row) => within(row).getAllByRole("cell")[4]?.textContent),
      ).toEqual([
        "Canceled",
        ...firstPage.slice(1).map(() => "Queued"),
        "Ended",
      ]);
      expect(screen.getAllByRole("button", { name: CANCEL })).toHaveLength(49);

      cleanup();
      const fresh = requestPages((token) =>
        token === ""
          ? { requests: finalRequests.slice(0, 50), nextPageToken: "50" }
          : { requests: finalRequests.slice(50) },
      );
      renderConsole(path(MOCK_IDS.globex), { transport: fresh.transport });
      await screen.findByRole("table", { name: "Requests" });
      await click(
        screen.getByRole("checkbox", { name: "Show ended requests" }),
      );
      await click(await screen.findByRole("button", { name: "Show more" }));

      expect(screen.getByText(description)).toBeTruthy();
      expect(sources()).toEqual(finalRequests.map((row) => row.sourceKey));
      expect(
        rows().map((row) => within(row).getAllByRole("cell")[4]?.textContent),
      ).toEqual([
        ...firstPage.slice(1).map(() => "Queued"),
        "Canceled",
        "Ended",
      ]);
      expect(screen.getAllByRole("button", { name: CANCEL })).toHaveLength(49);
    });

    test("passes the opaque continuation to load the last two requests", async () => {
      const continuation = "cTE6MiwyMDI2LTExLTI4VDAwOjAwOjAwWiw1MA";
      const { transport, calls } = requestPages((token) => {
        if (token === "") {
          return { requests: firstPage, nextPageToken: continuation };
        }
        if (token === continuation) {
          return { requests: [request(51), request(52)] };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.northwind), { transport });

      const showMore = await screen.findByRole("button", { name: "Show more" });
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));

      await click(showMore);

      expect(calls.map(({ pageToken }) => pageToken)).toEqual([
        "",
        continuation,
      ]);
      expect(sources().slice(-2)).toEqual(["request-51", "request-52"]);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
    });

    test("restarts the request list from the first page after an invalid page token", async () => {
      let invalid = true;
      let pageOne = firstPage;
      const { transport, calls } = requestPages((token) => {
        if (token === "") {
          return { requests: pageOne, nextPageToken: "50" };
        }
        if (token === "50") {
          if (invalid) {
            throw new ConnectError("invalid page token", Code.InvalidArgument);
          }
          return { requests: [request(51)] };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });
      const table = await screen.findByRole("table", { name: "Requests" });

      await click(await screen.findByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Start over" });
      // The rejected token can never succeed, so no plain retry is offered.
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(screen.getByRole("table", { name: "Requests" })).toBe(table);
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50"]);

      invalid = false;
      pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
      await click(screen.getByRole("button", { name: "Start over" }));
      await waitFor(() => expect(sources()[0]).toBe("refreshed"));
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50", ""]);
      expect(screen.queryByRole("button", { name: "Start over" })).toBeNull();
      await click(await screen.findByRole("button", { name: "Show more" }));
      expect(calls.map(({ pageToken }) => pageToken)).toEqual([
        "",
        "50",
        "",
        "50",
      ]);
      expect(sources().at(-1)).toBe("request-51");
    });

    test("uses the next token after a duplicate-only page to load and retry", async () => {
      let failContinuation = true;
      const { transport, calls } = requestPages((token) => {
        switch (token) {
          case "":
            return { requests: firstPage, nextPageToken: "50" };
          case "50":
            return { requests: firstPage, nextPageToken: "100" };
          case "100":
            if (failContinuation) {
              failContinuation = false;
              throw new ConnectError(
                "Temporarily unavailable",
                Code.Unavailable,
              );
            }
            return { requests: [request(51)] };
          default:
            throw new ConnectError(
              "Unexpected page token",
              Code.InvalidArgument,
            );
        }
      });
      renderConsole(path(MOCK_IDS.globex), { transport });

      await click(await screen.findByRole("button", { name: "Show more" }));
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));

      await click(screen.getByRole("button", { name: "Show more" }));
      expect(sources()).toEqual(firstPage.map((row) => row.sourceKey));
      await click(await screen.findByRole("button", { name: "Try again" }));
      expect(sources()).toEqual([
        ...firstPage.map((row) => row.sourceKey),
        "request-51",
      ]);
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(calls.map(({ pageToken }) => pageToken)).toEqual([
        "",
        "50",
        "100",
        "100",
      ]);
    });

    test("keeps a failed continuation and its retry when the tab regains focus", async () => {
      let failContinuation = true;
      let pageOne = firstPage;
      const { transport, calls } = requestPages((token) => {
        if (token === "") return { requests: pageOne, nextPageToken: "50" };
        if (token === "50") {
          if (failContinuation) {
            failContinuation = false;
            throw new ConnectError("Temporarily unavailable", Code.Unavailable);
          }
          return { requests: [request(51)] };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });

      await click(await screen.findByRole("button", { name: "Show more" }));
      await screen.findByRole("button", { name: "Try again" });
      const failed = sources();
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50"]);

      // The list is stale after the failure. Focus must not refresh page one,
      // which would replace the loaded rows and the token of the retry.
      pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await settle();

      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50"]);
      expect(sources()).toEqual(failed);
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "50", "50"]);
      expect(sources().at(-1)).toBe("request-51");
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    });

    test("refreshes a stale successful list when the tab regains focus", async () => {
      let pageOne = firstPage;
      const { transport, calls } = requestPages((token) => {
        if (token === "") return { requests: pageOne, nextPageToken: "50" };
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });
      await screen.findByRole("button", { name: "Show more" });
      expect(sources()[0]).toBe("request-1");

      pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
      await act(async () => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await settle();

      expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", ""]);
      expect(sources()[0]).toBe("refreshed");
    });

    test("disables Show more during a paused refresh and then continues with the current token", async () => {
      let pageOne = firstPage;
      let token = "50";
      const { transport, calls } = requestPages((pageToken) => {
        if (pageToken === "") {
          return { requests: pageOne, nextPageToken: token };
        }
        if (pageToken === "60") return { requests: [request(61)] };
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      });
      renderConsole(path(MOCK_IDS.globex), { transport });
      const showMore = await screen.findByRole<HTMLButtonElement>("button", {
        name: "Show more",
      });
      expect(showMore.disabled).toBe(false);
      const loaded = sources();

      try {
        // The refresh waits for the network, so React Query reports it as
        // paused with isFetching false. A click would only join that refresh.
        await act(async () => {
          onlineManager.setOnline(false);
        });
        pageOne = firstPage.map((row) => ({ ...row, sourceKey: "refreshed" }));
        token = "60";
        await act(async () => {
          window.dispatchEvent(new Event("visibilitychange"));
        });
        await settle();

        const paused = screen.getByRole<HTMLButtonElement>("button", {
          name: "Show more",
        });
        expect(paused.disabled).toBe(true);
        await click(paused);
        expect(calls.map(({ pageToken }) => pageToken)).toEqual([""]);
        expect(sources()).toEqual(loaded);

        await act(async () => {
          onlineManager.setOnline(true);
        });
        await waitFor(() => expect(sources()[0]).toBe("refreshed"));
        expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", ""]);
        const resumed = await screen.findByRole<HTMLButtonElement>("button", {
          name: "Show more",
        });
        expect(resumed.disabled).toBe(false);

        await click(resumed);
        expect(calls.map(({ pageToken }) => pageToken)).toEqual(["", "", "60"]);
        expect(sources().at(-1)).toBe("request-61");
      } finally {
        onlineManager.setOnline(true);
      }
    });
  });

  test("resets fresh Dev Sessions pages for the issuing organization and transport after removing a member", async () => {
    const { transport, reads, finishRemoval, finishRead } =
      memberRemovalFixture(createMockTransport, false);
    const organizationId = MOCK_IDS.acme;
    const client = renderConsole(`/orgs/${organizationId}/dev-sessions`, {
      transport,
      staleTime: 10_000,
    });
    const rowName = new RegExp(MEMBER_SESSION_LABEL);
    const initial = await screen.findByRole("row", { name: rowName });
    expect(
      within(initial).getByRole("button", { name: "Delete" }),
    ).toBeTruthy();
    expect(reads).toEqual([{ organizationId, includeEnded: false }]);

    const schema = DevSessionService.method.listDevSessions;
    const input = {
      organizationId,
      pageSize: MAX_PAGE_SIZE,
      includeEnded: true,
      owner: { case: "ownedByCaller", value: true } as const,
    };
    const affected = createConnectQueryKey({
      schema,
      input,
      transport,
      cardinality: "infinite",
    });
    // Removing a member ends that member's requests and runners too, so the
    // other work lists of the organization are reset with the Dev Sessions list.
    const alsoAffected: (readonly unknown[])[] = [
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRunners,
        input: { organizationId },
        transport,
        cardinality: "infinite",
      }),
    ];
    const preserved = [
      createConnectQueryKey({
        schema,
        input: { ...input, organizationId: MOCK_IDS.northwind },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema,
        input,
        transport: createRouterTransport(() => {}),
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema,
        input,
        transport,
        cardinality: "finite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId: MOCK_IDS.northwind },
        transport,
        cardinality: "infinite",
      }),
      createConnectQueryKey({
        schema: WorkService.method.listRequests,
        input: { organizationId },
        transport: createRouterTransport(() => {}),
        cardinality: "infinite",
      }),
    ];
    const data = {
      pages: [create(schema.output), create(schema.output)],
      pageParams: ["", "next"],
    };
    client.setQueryData(affected, data);
    for (const key of alsoAffected) client.setQueryData(key, data);
    for (const key of preserved) client.setQueryData(key, data);

    await click(screen.getByRole("link", { name: "Members" }));
    const member = await screen.findByText(REMOVED_MEMBER_ID);
    const memberRow = within(member.closest("li")!);
    await click(memberRow.getByRole("button", { name: "Remove" }));
    const dialog = within(
      screen.getByRole("alertdialog", {
        name: `Remove ${REMOVED_MEMBER_ID}?`,
      }),
    );
    await click(dialog.getByRole("button", { name: "Remove member" }));
    await act(async () => finishRemoval());
    await waitFor(() =>
      expect(screen.queryByText(REMOVED_MEMBER_ID)).toBeNull(),
    );

    expect(client.getQueryData(affected)).toBeUndefined();
    for (const key of alsoAffected) {
      expect(client.getQueryData(key)).toBeUndefined();
    }
    for (const key of preserved) expect(client.getQueryData(key)).toBe(data);
    await click(screen.getByRole("link", { name: "Dev sessions" }));
    expect(reads).toEqual([
      { organizationId, includeEnded: false },
      { organizationId, includeEnded: false },
    ]);
    expect(
      screen.getByRole("status", { name: "Loading dev sessions" }),
    ).toBeTruthy();
    expect(screen.queryByRole("row", { name: rowName })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();

    await act(async () => finishRead(false));
    await screen.findByRole("row", { name: /msvc build/ });
    expect(screen.queryByRole("row", { name: rowName })).toBeNull();
    await click(
      screen.getByRole("checkbox", { name: "Show ended dev sessions" }),
    );
    const ended = within(await screen.findByRole("row", { name: rowName }));
    expect(ended.getByRole("cell", { name: "Canceled" })).toBeTruthy();
    expect(ended.getByRole("cell", { name: "Member removed" })).toBeTruthy();
    expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
  });

  test("omits the request of a removed member from Requests and shows it in the history after returning within the stale time", async () => {
    const { transport, finishRemoval, finishRead } = memberRemovalFixture(
      createMockTransport,
      false,
    );
    // The removal itself is not under test here, so release the held read.
    finishRead(false);
    const organizationId = MOCK_IDS.acme;
    const client = renderConsole(`/orgs/${organizationId}/requests`, {
      transport,
      staleTime: 10_000,
    });
    const rowName = /0193b000…00a3/;
    const initial = await screen.findByRole("row", { name: rowName });
    expect(within(initial).getByRole("button", { name: CANCEL })).toBeTruthy();
    // Another organization's cached Requests list must survive the removal.
    const otherOrganization = createConnectQueryKey({
      schema: WorkService.method.listRequests,
      input: { organizationId: MOCK_IDS.northwind },
      transport,
      cardinality: "infinite",
    });
    const otherData = {
      pages: [create(WorkService.method.listRequests.output)],
      pageParams: [""],
    };
    client.setQueryData(otherOrganization, otherData);

    await click(screen.getByRole("link", { name: "Members" }));
    const member = await screen.findByText(REMOVED_MEMBER_ID);
    await click(
      within(member.closest("li")!).getByRole("button", { name: "Remove" }),
    );
    const dialog = within(
      screen.getByRole("alertdialog", { name: `Remove ${REMOVED_MEMBER_ID}?` }),
    );
    await click(dialog.getByRole("button", { name: "Remove member" }));
    await act(async () => finishRemoval());
    await waitFor(() =>
      expect(screen.queryByText(REMOVED_MEMBER_ID)).toBeNull(),
    );

    await click(screen.getByRole("link", { name: "Requests" }));
    await waitFor(() =>
      expect(screen.queryByRole("row", { name: rowName })).toBeNull(),
    );
    await click(screen.getByRole("checkbox", { name: "Show ended requests" }));
    const ended = within(await screen.findByRole("row", { name: rowName }));
    expect(ended.getByRole("cell", { name: "Canceled" })).toBeTruthy();
    expect(ended.getByRole("cell", { name: "Member removed" })).toBeTruthy();
    expect(ended.queryByRole("button", { name: CANCEL })).toBeNull();
    expect(client.getQueryData(otherOrganization)).toBe(otherData);
  });

  describe("dev session refresh from work", () => {
    const endedFilter = () =>
      screen.getByRole("checkbox", { name: "Show ended dev sessions" });
    const sessionRow = (label: string) =>
      screen.queryByRole("row", { name: new RegExp(label) });
    const navigate = (name: string) =>
      click(screen.getByRole("link", { name }));

    test.each(DEV_SESSION_REFRESH_CASES)(
      "refreshes both cached session lists after a successful $page action",
      async (scenario) => {
        const { transport, reads } = devSessionRefreshFixture(
          createMockTransport,
          "success",
        );
        // An indefinitely fresh cache can only refetch on return if invalidated.
        renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
          transport,
          staleTime: Infinity,
        });
        const rowName = new RegExp(scenario.session);
        const initial = await screen.findByRole("row", { name: rowName });
        expect(
          within(initial).getByRole("button", { name: "Delete" }),
        ).toBeTruthy();
        await click(endedFilter());
        await screen.findByRole("row", { name: /compiler check/ });
        expect(reads).toEqual([false, true]);

        await navigate(scenario.page);
        const workRow = new RegExp(scenario.workRow);
        const active = await screen.findByRole("row", { name: workRow });
        await click(
          within(active).getByRole("button", { name: scenario.action }),
        );
        const dialog = await screen.findByRole("alertdialog", {
          name: scenario.dialog,
        });
        await click(
          within(dialog).getByRole("button", { name: scenario.confirm }),
        );
        await waitFor(() =>
          expect(screen.queryByRole("row", { name: workRow })).toBeNull(),
        );

        await navigate("Dev sessions");
        expect(endedFilter().getAttribute("aria-checked")).toBe("false");
        await waitFor(() => expect(sessionRow(scenario.session)).toBeNull());
        expect(reads).toEqual([false, true, false]);

        await click(endedFilter());
        await waitFor(() => {
          const ended = within(screen.getByRole("row", { name: rowName }));
          expect(
            ended.getByRole("cell", { name: scenario.endedState }),
          ).toBeTruthy();
          expect(
            ended.getByRole("cell", { name: scenario.reason }),
          ).toBeTruthy();
          expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
        });
        expect(reads).toEqual([false, true, false, true]);
      },
    );

    test("ends the cached dev session when the deleted runner comes back as failed while the read is pending", async () => {
      const scenario = DEV_SESSION_REFRESH_CASES[1];
      const { transport, control } = devSessionRefreshFixture(
        createMockTransport,
        "failed-runner",
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, {
        transport,
        staleTime: Infinity,
      });
      const rowName = new RegExp(scenario.session);
      const initial = await screen.findByRole("row", { name: rowName });
      expect(
        within(initial).getByRole("button", { name: "Delete" }),
      ).toBeTruthy();
      await click(endedFilter());
      await screen.findByRole("row", { name: /compiler check/ });

      await navigate(scenario.page);
      const active = await screen.findByRole("row", {
        name: new RegExp(scenario.workRow),
      });
      await click(
        within(active).getByRole("button", { name: scenario.action }),
      );
      const dialog = await screen.findByRole("alertdialog", {
        name: scenario.dialog,
      });
      await click(
        within(dialog).getByRole("button", { name: scenario.confirm }),
      );
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

      await navigate("Dev sessions");
      await waitFor(() =>
        expect(control.pendingReads().length).toBeGreaterThan(0),
      );
      // The replacement read is held, so the table shows the cache.
      expect(sessionRow(scenario.session)).toBeNull();
      await click(endedFilter());
      const ended = within(await screen.findByRole("row", { name: rowName }));
      expect(ended.getByRole("cell", { name: "Ended" })).toBeTruthy();
      expect(ended.queryByRole("cell", { name: "Running" })).toBeNull();
      expect(ended.queryByRole("button", { name: "Delete" })).toBeNull();
      control.settleReads();
    });

    test.each(DEV_SESSION_REFRESH_CASES)(
      "keeps the error and active session after a rejected $page action",
      async (scenario) => {
        const { transport, reads } = devSessionRefreshFixture(
          createMockTransport,
          scenario.failureMode,
        );
        const queryClient = renderConsole(
          `/orgs/${MOCK_IDS.acme}/dev-sessions`,
          {
            transport,
            staleTime: Infinity,
          },
        );
        const invalidation = rs.spyOn(queryClient, "invalidateQueries");
        const rowName = new RegExp(scenario.session);
        await screen.findByRole("row", { name: rowName });

        await navigate(scenario.page);
        const active = await screen.findByRole("row", {
          name: new RegExp(scenario.workRow),
        });
        await click(
          within(active).getByRole("button", { name: scenario.action }),
        );
        const dialog = within(
          await screen.findByRole("alertdialog", { name: scenario.dialog }),
        );
        await click(dialog.getByRole("button", { name: scenario.confirm }));
        expect(await dialog.findByText(scenario.error)).toBeTruthy();
        expect(
          dialog
            .getByRole("button", { name: scenario.confirm })
            .hasAttribute("disabled"),
        ).toBe(false);
        expect(invalidation).not.toHaveBeenCalled();

        await click(dialog.getByRole("button", { name: "Cancel" }));
        await navigate("Dev sessions");
        expect(reads).toEqual([false]);
        await refetch(queryClient);
        expect(reads).toEqual([false, false]);
        const session = within(screen.getByRole("row", { name: rowName }));
        expect(
          session.getByRole("cell", { name: scenario.activeState }),
        ).toBeTruthy();
        expect(session.getByRole("button", { name: "Delete" })).toBeTruthy();
      },
    );
  });

  test("dev sessions show only metadata and delete actions by role", async () => {
    // Commands, output and file contents have their own RPCs, so the route
    // keeps them out only while it calls no dev session RPC but the listing.
    const mock = createMockTransport();
    const devSessionCalls = new Set<string>();
    const record = (method: { name: string; parent: { typeName: string } }) => {
      if (method.parent.typeName === DevSessionService.typeName)
        devSessionCalls.add(method.name);
    };
    const transport: Transport = {
      unary(method, ...args) {
        record(method);
        return mock.unary(method, ...args);
      },
      stream(method, ...args) {
        record(method);
        return mock.stream(method, ...args);
      },
    };
    const { devSessions } = await createClient(
      DevSessionService,
      mock,
    ).listDevSessions({ organizationId: MOCK_IDS.acme });

    renderConsole(`/orgs/${MOCK_IDS.acme}/dev-sessions`, { transport });
    const table = await screen.findByRole("table", { name: "Dev sessions" });
    // Compare every cell of every row, so no other content fits in the table.
    const id = MOCK_IDS.queuedDev;
    await waitFor(() =>
      expect(
        within(table)
          .getAllByRole("row")
          .slice(1)
          .map((row) =>
            within(row)
              .getAllByRole("cell")
              .map((cell) => cell.textContent?.trim()),
          ),
      ).toEqual([
        [
          `msvc build ${id.slice(0, 8)}…${id.slice(-4)}`,
          "Mina Kim (you)",
          "windows-dev",
          "Windows",
          "Queued",
          "—",
          formatTime(devSessions[0]?.queuedAt, "en"),
          "Delete",
        ],
      ]),
    );
    expect(
      within(table).getAllByRole("button", { name: "Delete" }).length,
    ).toBe(1);
    expect(document.body.textContent).toContain(
      "shows no commands, output or files",
    );
    await settle();
    expect([...devSessionCalls]).toEqual([
      DevSessionService.method.listDevSessions.name,
    ]);
  });

  test("a member sees Delete only on their own active dev session, not on another member's", async () => {
    // MOCK_USER is a plain member of Northwind, so only the session they own
    // may offer Delete. The other member's session is active, so the table
    // hides nothing and only the ownership check can withhold the action.
    const ownLabel = "own dev session";
    const otherLabel = "other member dev session";
    renderConsole(`/orgs/${MOCK_IDS.northwind}/dev-sessions`, {
      mock: {
        workFixtures: [
          {
            organizationId: MOCK_IDS.northwind,
            devSessions: [
              {
                devSessionId: "0193b000-0000-7000-8000-0000000000a1",
                runnerProfileName: "linux-dev",
                ownerUserId: MOCK_USER,
                label: ownLabel,
                guestOs: GuestOs.LINUX,
                state: RequestState.QUEUED,
                queuedAt: timestampFromMs(Date.now() - 60_000),
              },
              {
                devSessionId: "0193b000-0000-7000-8000-0000000000a2",
                runnerProfileName: "linux-dev",
                ownerUserId: "mock-user-ada",
                label: otherLabel,
                guestOs: GuestOs.LINUX,
                state: RequestState.QUEUED,
                queuedAt: timestampFromMs(Date.now() - 30_000),
              },
            ],
          },
        ],
      },
    });
    const table = await screen.findByRole("table", { name: "Dev sessions" });
    const rowFor = (label: string) =>
      within(table).getByText(label).closest("tr")!;
    expect(within(table).getByText(otherLabel)).toBeTruthy();
    expect(
      within(rowFor(ownLabel)).getByRole("button", { name: "Delete" }),
    ).toBeTruthy();
    expect(
      within(rowFor(otherLabel)).queryByRole("button", { name: "Delete" }),
    ).toBeNull();
    expect(
      within(table).getAllByRole("button", { name: "Delete" }),
    ).toHaveLength(1);
  });
});
