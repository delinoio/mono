// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  DeviceState,
  GuestOs,
  RequestEndReason,
  RequestState,
  Role,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionSchema,
  DevSessionService,
  ListDevSessionsResponseSchema,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { PAGE_SIZE } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { canPauseDevSession } from "./roles.ts";

const OWN = "0193b000-0000-7000-8000-0000000000e7";
const QUEUED = "0193b000-0000-7000-8000-0000000000e9";
const OTHER = "0193b000-0000-7000-8000-0000000000e8";
const RUNNER = "0193b000-0000-7000-8000-0000000000f7";
const organizationId = MOCK_IDS.acme;
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));
const TABBABLE_SELECTOR = [
  "a[href]",
  "button",
  "input:not([type='hidden'])",
  "select",
  "textarea",
  "summary",
  "[tabindex]",
].join(",");

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
  rs.useRealTimers();
});

/** A mock with one session of the caller and one of another member. */
function pauseMock(
  state: RequestState,
  session: { deviceState?: DeviceState; resumeQueuedAt?: typeof at } = {},
): Transport {
  const common = {
    runnerProfileId: MOCK_IDS.devProfile,
    guestOs: GuestOs.LINUX,
    queuedAt: at,
    startedAt: at,
  };
  return createMockTransport({
    workFixtures: [
      {
        organizationId,
        requests: [
          {
            ...common,
            requestId: OWN,
            runnerId: RUNNER,
            ownerUserId: MOCK_USER,
            kind: WorkloadKind.DEV_SESSION,
            state,
          },
        ],
        runners: [
          {
            runnerId: RUNNER,
            requestId: OWN,
            kind: WorkloadKind.DEV_SESSION,
            state: RunnerState.BUSY,
            createdAt: at,
          },
        ],
        devSessions: [
          {
            ...common,
            devSessionId: OWN,
            runnerId: RUNNER,
            ownerUserId: MOCK_USER,
            label: "own session",
            state,
            pausedAt: state === RequestState.RUNNING ? undefined : at,
            deviceState: session.deviceState ?? DeviceState.ONLINE,
            resumeQueuedAt: session.resumeQueuedAt,
          },
          {
            ...common,
            devSessionId: OTHER,
            ownerUserId: "another-member",
            label: "other session",
            state,
            deviceState: DeviceState.ONLINE,
          },
        ],
      },
    ],
  });
}

/** A Dev Sessions list page with the caller's session and another session. */
function devSessionPage(ownState: RequestState, otherState: RequestState) {
  const common = {
    organizationId,
    runnerProfileId: MOCK_IDS.devProfile,
    runnerProfileName: "dev-profile",
    guestOs: GuestOs.LINUX,
    deviceState: DeviceState.ONLINE,
    queuedAt: at,
    startedAt: at,
  };
  return create(ListDevSessionsResponseSchema, {
    devSessions: [
      create(DevSessionSchema, {
        ...common,
        devSessionId: OWN,
        ownerUserId: MOCK_USER,
        label: "own session",
        state: ownState,
        pausedAt: ownState === RequestState.RUNNING ? undefined : at,
      }),
      create(DevSessionSchema, {
        ...common,
        devSessionId: OTHER,
        ownerUserId: "another-member",
        label: "other session",
        state: otherState,
        pausedAt: otherState === RequestState.RUNNING ? undefined : at,
      }),
    ],
  });
}

async function renderSessions(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${organizationId}/dev-sessions`);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
  await screen.findByRole("row", { name: /own session/ });
  return client;
}

const row = (name: RegExp) => within(screen.getByRole("row", { name }));

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
}

async function refetch(client: QueryClient) {
  await act(async () => {
    await client.refetchQueries({ type: "active" });
  });
}

/** A mock with the caller's Running or Paused session and an owned queued session. */
function pauseFocusMock(state: RequestState): Transport {
  const common = {
    runnerProfileId: MOCK_IDS.devProfile,
    guestOs: GuestOs.LINUX,
    queuedAt: at,
    startedAt: at,
  };
  return createMockTransport({
    workFixtures: [
      {
        organizationId,
        devSessions: [
          {
            ...common,
            devSessionId: OWN,
            ownerUserId: MOCK_USER,
            label: "own session",
            state,
            pausedAt: state === RequestState.PAUSED ? at : undefined,
            deviceState: DeviceState.ONLINE,
          },
          {
            ...common,
            devSessionId: QUEUED,
            ownerUserId: MOCK_USER,
            label: "queued session",
            state: RequestState.QUEUED,
            deviceState: DeviceState.ONLINE,
          },
        ],
      },
    ],
  });
}

/** Holds a Pause or Resume request until the test rejects it with internal. */
function heldAction(state: RequestState, actionMethod: string) {
  const mock = pauseFocusMock(state);
  // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
  let releaseAction!: () => void;
  const actionGate = new Promise<void>((resolve) => {
    releaseAction = resolve;
  });
  const calls = { action: 0, list: 0 };
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === "ListDevSessions") calls.list += 1;
      if (method.name === actionMethod) {
        calls.action += 1;
        await actionGate;
        throw new ConnectError(
          "The fixture rejected the action.",
          Code.Internal,
        );
      }
      return mock.unary(method, ...args);
    },
  };
  return {
    transport,
    calls,
    release: () => releaseAction(),
  };
}

async function pressEnter(element: HTMLElement) {
  await act(async () => {
    element.focus();
    // A click event is what Enter on a native button produces.
    fireEvent.keyDown(element, { key: "Enter" });
    fireEvent.click(element);
  });
}

async function dropFocusToBody() {
  await act(async () => {
    document.body.focus();
  });
}

/** Moves focus to the next tabbable element, as Tab does in the browser. */
async function pressTab() {
  const elements = Array.from(
    document.querySelectorAll<HTMLElement>(TABBABLE_SELECTOR),
  ).filter(
    (element) =>
      element.tabIndex >= 0 &&
      !element.hasAttribute("disabled") &&
      !element.closest("[hidden], [inert], [aria-hidden='true']"),
  );
  const active = document.activeElement;
  const index = active instanceof HTMLElement ? elements.indexOf(active) : -1;
  const next = elements[(index + 1) % elements.length] ?? document.body;
  await act(async () => {
    next.focus();
  });
}

const ACTION_CASES = [
  {
    action: "Pause",
    method: "PauseDevSession",
    state: RequestState.RUNNING,
  },
  {
    action: "Resume",
    method: "ResumeDevSession",
    state: RequestState.PAUSED,
  },
] as const;

describe("dev session pause and resume", () => {
  test("pauses and resumes the caller's session through every state", async () => {
    const transport = pauseMock(RequestState.RUNNING);
    const client = await renderSessions(transport);
    // Only the owner gets the action, also when the caller is an admin.
    expect(row(/other session/).queryByRole("button", { name: "Pause" })).toBe(
      null,
    );

    await click(row(/own session/).getByRole("button", { name: "Pause" }));
    await waitFor(() =>
      expect(row(/own session/).getByText("Pausing")).toBeTruthy(),
    );
    expect(row(/own session/).queryByRole("button", { name: "Pause" })).toBe(
      null,
    );
    expect(row(/own session/).queryByRole("button", { name: "Resume" })).toBe(
      null,
    );
    // A session that is not ended can be deleted in every pause state.
    expect(
      row(/own session/).getByRole("button", { name: "Delete" }),
    ).toBeTruthy();

    await refetch(client);
    await waitFor(() =>
      expect(row(/own session/).getByText("Paused")).toBeTruthy(),
    );
    expect(row(/own session/).getByText(/^Paused: /)).toBeTruthy();

    await click(row(/own session/).getByRole("button", { name: "Resume" }));
    await waitFor(() =>
      expect(row(/own session/).getByText("Waiting to resume")).toBeTruthy(),
    );
    expect(row(/own session/).getByText(/^Resume requested: /)).toBeTruthy();
    await refetch(client);
    await waitFor(() =>
      expect(
        row(/own session/).getByRole("button", { name: "Pause" }),
      ).toBeTruthy(),
    );
    expect(row(/own session/).queryByText(/^Paused: /)).toBeNull();

    const { events } = await createClient(
      AuditService,
      transport,
    ).listAuditEvents({ organizationId });
    expect(
      events
        .filter((event) => event.targetId === OWN)
        .map((event) => [event.action, event.subjectUserId]),
    ).toEqual([
      [AuditAction.DEV_SESSION_RESUMED, MOCK_USER],
      [AuditAction.DEV_SESSION_PAUSED, MOCK_USER],
    ]);
  });

  test("keeps the pending guard after leaving and returning to the route", async () => {
    const mock = pauseMock(RequestState.RUNNING);
    let calls = 0;
    let releasePause!: () => void;
    const gate = new Promise<void>((resolve) => {
      releasePause = resolve;
    });
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== "PauseDevSession") {
          return mock.unary(method, ...args);
        }
        calls++;
        await gate;
        return mock.unary(method, ...args);
      },
    };
    await renderSessions(transport);
    const pauseButton = () =>
      row(/own session/).getByRole("button", {
        name: "Pause",
      }) as HTMLButtonElement;
    await click(pauseButton());
    expect(calls).toBe(1);
    expect(pauseButton().disabled).toBe(true);

    // Leaving the route unmounts the page while the request is still pending.
    await click(screen.getByRole("link", { name: "Requests" }));
    await screen.findByRole("table", { name: "Requests" });
    await click(screen.getByRole("link", { name: "Dev sessions" }));
    await screen.findByRole("row", { name: /own session/ });
    expect(pauseButton().disabled).toBe(true);
    await click(pauseButton());
    expect(calls).toBe(1);

    await act(async () => {
      releasePause();
    });
    await waitFor(() =>
      expect(row(/own session/).getByText("Pausing")).toBeTruthy(),
    );
    expect(calls).toBe(1);
  });

  test.each([
    {
      action: "Pause",
      actionMethod: "PauseDevSession",
      before: RequestState.RUNNING,
      otherBefore: RequestState.PAUSING,
      otherAfter: RequestState.PAUSED,
      completed: RequestState.PAUSED,
      completedText: "Paused",
      completedTime: /^Paused: /,
      nextAction: "Resume",
      previousAction: "Pause",
      intermediateText: "Pausing",
    },
    {
      action: "Resume",
      actionMethod: "ResumeDevSession",
      before: RequestState.PAUSED,
      otherBefore: RequestState.RESUMING,
      otherAfter: RequestState.RUNNING,
      completed: RequestState.RUNNING,
      completedText: "Running",
      completedTime: undefined,
      nextAction: "Pause",
      previousAction: "Resume",
      intermediateText: "Waiting to resume",
    },
  ])(
    "keeps a completed $action after its late response and a failed list refresh",
    async ({
      action,
      actionMethod,
      before,
      otherBefore,
      otherAfter,
      completed,
      completedText,
      completedTime,
      nextAction,
      previousAction,
      intermediateText,
    }) => {
      rs.useFakeTimers({
        toFake: ["Date", "setInterval", "clearInterval"],
        shouldAdvanceTime: true,
      });
      const mock = pauseMock(before);
      let releaseAction!: () => void;
      const actionGate = new Promise<void>((resolve) => {
        releaseAction = resolve;
      });
      let listCalls = 0;
      const listRouter = createRouterTransport((routes) => {
        routes.service(DevSessionService, {
          listDevSessions() {
            listCalls++;
            if (listCalls === 1) return devSessionPage(before, otherBefore);
            if (listCalls === 2) return devSessionPage(completed, otherAfter);
            throw new ConnectError("List refresh failed.", Code.Internal);
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary(method, ...args) {
          if (method.name === DevSessionService.method.listDevSessions.name) {
            return listRouter.unary(method, ...args);
          }
          if (method.name === actionMethod) {
            return actionGate.then(() => mock.unary(method, ...args));
          }
          return mock.unary(method, ...args);
        },
      };
      await renderSessions(transport);
      expect(listCalls).toBe(1);

      await click(row(/own session/).getByRole("button", { name: action }));
      await act(async () => {
        await rs.advanceTimersByTimeAsync(5_000);
      });
      await waitFor(() => expect(listCalls).toBe(2));
      await waitFor(() =>
        expect(row(/own session/).getByText(completedText)).toBeTruthy(),
      );

      await act(async () => {
        releaseAction();
      });
      await screen.findByRole("button", { name: "Try again" });
      expect(listCalls).toBe(3);

      const own = row(/own session/);
      expect(own.getByText(completedText)).toBeTruthy();
      if (completedTime !== undefined) {
        expect(own.getByText(completedTime)).toBeTruthy();
      }
      const next = own.getByRole("button", {
        name: nextAction,
      }) as HTMLButtonElement;
      expect(next.disabled).toBe(false);
      expect(own.queryByText(intermediateText)).toBeNull();
      expect(own.queryByRole("button", { name: previousAction })).toBeNull();
    },
  );

  test("shows the state after a pause on a Requests read that started earlier", async () => {
    const mock = pauseMock(RequestState.RUNNING);
    let releasePause!: () => void;
    const pauseGate = new Promise<void>((resolve) => {
      releasePause = resolve;
    });
    let releaseOldRead!: () => void;
    const oldReadGate = new Promise<void>((resolve) => {
      releaseOldRead = resolve;
    });
    let listCalls = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name === "PauseDevSession") {
          await pauseGate;
        }
        if (method.name === "ListRequests" && (listCalls += 1) === 1) {
          // The first read answers with the state from before the pause, but
          // only after the pause response arrived.
          const before = await mock.unary(method, ...args);
          await oldReadGate;
          return before;
        }
        return mock.unary(method, ...args);
      },
    };
    await renderSessions(transport);
    await click(row(/own session/).getByRole("button", { name: "Pause" }));
    await click(screen.getByRole("link", { name: "Requests" }));
    await waitFor(() => expect(listCalls).toBe(1));

    await act(async () => {
      releasePause();
    });
    // The pause restarts the first read that has no cached data.
    await waitFor(() => expect(listCalls).toBe(2));
    await act(async () => {
      releaseOldRead();
    });
    const requests = await screen.findByRole("table", { name: "Requests" });
    const ownRequest = () =>
      within(within(requests).getByRole("row", { name: /0193b000…00e7/ }));
    await waitFor(() => expect(ownRequest().getByText("Pausing")).toBeTruthy());
    expect(ownRequest().queryByText("Running")).toBeNull();
  });

  test("shows a rejected pause and the current state", async () => {
    const mock = pauseMock(RequestState.RUNNING);
    let rejected = 0;
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== "PauseDevSession") {
          return mock.unary(method, ...args);
        }
        rejected++;
        // Another client deleted the session after this console read the list.
        await createClient(DevSessionService, mock).deleteDevSession({
          organizationId,
          devSessionId: OWN,
        });
        throw new ConnectError(
          "only a RUNNING dev session can be paused",
          Code.FailedPrecondition,
        );
      },
    };
    await renderSessions(transport);
    await click(row(/own session/).getByRole("button", { name: "Pause" }));
    expect(
      await screen.findByText(/only a RUNNING dev session can be paused/),
    ).toBeTruthy();
    await waitFor(() =>
      expect(screen.queryByRole("row", { name: /own session/ })).toBeNull(),
    );
    expect(rejected).toBe(1);
  });

  test.each(ACTION_CASES)(
    "returns focus to $action after a rejected request",
    async ({ action, method, state }) => {
      const fixture = heldAction(state, method);
      await renderSessions(fixture.transport);
      expect(row(/queued session/).getByText("Queued")).toBeTruthy();
      const actionButton = () =>
        row(/own session/).getByRole<HTMLButtonElement>("button", {
          name: action,
        });
      const button = actionButton();
      await pressEnter(button);
      expect(fixture.calls.action).toBe(1);
      expect(button.disabled).toBe(true);
      // A browser drops the focus of a button that becomes disabled to the
      // page body.
      await dropFocusToBody();
      expect(document.activeElement).toBe(document.body);

      const listCalls = fixture.calls.list;
      await act(async () => {
        fixture.release();
      });
      // The rejected action refreshes the list with the unchanged state.
      await waitFor(() => expect(fixture.calls.list).toBe(listCalls + 1));
      await waitFor(() => {
        expect(actionButton().disabled).toBe(false);
        expect(document.activeElement).toBe(actionButton());
      });
      expect(
        row(/own session/).getByText(
          state === RequestState.RUNNING ? "Running" : "Paused",
        ),
      ).toBeTruthy();
      await pressTab();
      expect(document.activeElement).toBe(
        row(/own session/).getByRole("button", { name: "Delete" }),
      );
    },
  );

  test.each(ACTION_CASES)(
    "keeps a moved focus after a rejected $action request",
    async ({ action, method, state }) => {
      const fixture = heldAction(state, method);
      await renderSessions(fixture.transport);
      const button = row(/own session/).getByRole<HTMLButtonElement>("button", {
        name: action,
      });
      await pressEnter(button);
      expect(button.disabled).toBe(true);
      await dropFocusToBody();
      const outside = screen.getByRole<HTMLButtonElement>("button", {
        name: "Hide CLI & MCP quick start",
      });
      await act(async () => {
        outside.focus();
      });
      const listCalls = fixture.calls.list;
      await act(async () => {
        fixture.release();
      });
      await waitFor(() => expect(fixture.calls.list).toBe(listCalls + 1));
      await waitFor(() =>
        expect(
          row(/own session/).getByRole<HTMLButtonElement>("button", {
            name: action,
          }).disabled,
        ).toBe(false),
      );
      expect(document.activeElement).toBe(outside);
    },
  );

  test("does not show a late pause failure on the Requests page", async () => {
    const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
    try {
      const mock = pauseMock(RequestState.RUNNING);
      let releasePause!: () => void;
      const pauseGate = new Promise<void>((resolve) => {
        releasePause = resolve;
      });
      let listRequests = 0;
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name === "PauseDevSession") {
            await pauseGate;
            throw new ConnectError("Simulated failure", Code.Internal);
          }
          if (method.name === "ListRequests") {
            listRequests++;
          }
          return mock.unary(method, ...args);
        },
      };
      await renderSessions(transport);
      await click(row(/own session/).getByRole("button", { name: "Pause" }));
      await click(screen.getByRole("link", { name: "Requests" }));
      const requests = await screen.findByRole("table", { name: "Requests" });
      expect(listRequests).toBe(1);

      await act(async () => {
        releasePause();
      });
      // The rejected pause refreshes the work lists on the Requests page.
      await waitFor(() => expect(listRequests).toBe(2));

      expect(notify).not.toHaveBeenCalled();
      expect(
        within(requests).getByRole("row", { name: /0193b000…00e7/ }),
      ).toBeTruthy();
    } finally {
      notify.mockRestore();
    }
  });

  test.each([
    {
      action: "Pause",
      actionMethod: "PauseDevSession",
      state: RequestState.RUNNING,
    },
    {
      action: "Resume",
      actionMethod: "ResumeDevSession",
      state: RequestState.PAUSED,
    },
  ])(
    "keeps an in-flight Audit continuation when $action is rejected",
    async ({ action, actionMethod, state }) => {
      const firstPage = Array.from({ length: PAGE_SIZE }, (_, index) =>
        create(AuditEventSchema, {
          auditEventId: `audit-${index}`,
          organizationId,
          action: AuditAction.DEV_SESSION_CREATED,
          actorUserId: MOCK_USER,
          targetKind: AuditTargetKind.DEV_SESSION,
          targetId: OWN,
          subjectUserId: MOCK_USER,
          createTime: at,
        }),
      );
      const olderEvent = create(AuditEventSchema, {
        auditEventId: "audit-older",
        organizationId,
        action: AuditAction.DEV_SESSION_CREATED,
        actorUserId: MOCK_USER,
        targetKind: AuditTargetKind.DEV_SESSION,
        targetId: OWN,
        subjectUserId: MOCK_USER,
        createTime: at,
      });
      const mock = pauseMock(state);
      let actionCalls = 0;
      let releaseAction!: () => void;
      const actionGate = new Promise<void>((resolve) => {
        releaseAction = resolve;
      });
      const auditCalls: string[] = [];
      let releaseContinuation!: () => void;
      const continuationGate = new Promise<void>((resolve) => {
        releaseContinuation = resolve;
      });
      const audit = createRouterTransport((router) => {
        router.service(AuditService, {
          async listAuditEvents(req) {
            auditCalls.push(req.pageToken);
            if (req.pageToken === "") {
              return { events: firstPage, nextPageToken: "cursor-1" };
            }
            await continuationGate;
            return { events: [olderEvent], nextPageToken: "" };
          },
        });
      });
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name === actionMethod) {
            actionCalls++;
            await actionGate;
            throw new ConnectError(
              "Fixture rejected the action.",
              Code.Internal,
            );
          }
          return method.name === AuditService.method.listAuditEvents.name
            ? audit.unary(method, ...args)
            : mock.unary(method, ...args);
        },
      };
      await renderSessions(transport);
      await click(row(/own session/).getByRole("button", { name: action }));
      expect(actionCalls).toBe(1);

      await click(screen.getByRole("link", { name: "Audit events" }));
      const table = await screen.findByRole("table", { name: "Audit events" });
      expect(within(table).getAllByRole("row")).toHaveLength(PAGE_SIZE + 1);
      expect(auditCalls).toEqual([""]);
      await click(screen.getByRole("button", { name: "Show more" }));
      await waitFor(() => expect(auditCalls).toEqual(["", "cursor-1"]));
      expect(
        screen
          .getByRole("button", { name: "Show more" })
          .getAttribute("aria-disabled"),
      ).toBe("true");

      await act(async () => {
        releaseAction();
      });
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 40));
      });
      expect(auditCalls).toEqual(["", "cursor-1"]);
      expect(
        screen
          .getByRole("button", { name: "Show more" })
          .getAttribute("aria-disabled"),
      ).toBe("true");

      await act(async () => {
        releaseContinuation();
      });
      await waitFor(() =>
        expect(within(table).getAllByRole("row")).toHaveLength(PAGE_SIZE + 2),
      );
      expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
      expect(auditCalls).toEqual(["", "cursor-1"]);
    },
  );

  test("shows an offline device and the time of a waiting resume", async () => {
    await renderSessions(
      pauseMock(RequestState.RESUME_QUEUED, {
        deviceState: DeviceState.OFFLINE,
        resumeQueuedAt: at,
      }),
    );
    const own = row(/own session/);
    expect(own.getByText("Device offline")).toBeTruthy();
    expect(own.getByText(/^Resume requested: .*2026/)).toBeTruthy();
    expect(own.queryByRole("button", { name: "Resume" })).toBeNull();
    expect(row(/other session/).queryByText("Device offline")).toBeNull();
  });

  test("shows a failed restore as the end reason", async () => {
    const transport = createMockTransport({
      workFixtures: [
        {
          organizationId,
          devSessions: [
            {
              devSessionId: OWN,
              ownerUserId: MOCK_USER,
              label: "own session",
              state: RequestState.FAILED,
              endReason: RequestEndReason.RESTORE_FAILED,
              pausedAt: at,
              deviceState: DeviceState.OFFLINE,
              queuedAt: at,
              endedAt: at,
            },
            {
              devSessionId: OTHER,
              ownerUserId: MOCK_USER,
              label: "own session that runs",
              state: RequestState.RUNNING,
              queuedAt: at,
            },
          ],
        },
      ],
    });
    await renderSessions(transport);
    await click(
      screen.getByRole("checkbox", { name: "Show ended dev sessions" }),
    );
    const failed = await screen.findByRole("row", { name: /Restore failed/ });
    expect(within(failed).getByText("Failed")).toBeTruthy();
    expect(within(failed).queryByText("Device offline")).toBeNull();
    expect(within(failed).queryByRole("button")).toBeNull();
  });
});

describe("mock dev session pause", () => {
  test("follows the control plane state rules", async () => {
    const transport = pauseMock(RequestState.RUNNING);
    const sessions = createClient(DevSessionService, transport);
    const work = createClient(WorkService, transport);
    const own = { organizationId, devSessionId: OWN };
    const code = (call: Promise<unknown>) =>
      call.then(
        () => undefined,
        (error: unknown) => ConnectError.from(error).code,
      );
    const other = { organizationId, devSessionId: OTHER };
    expect(await code(sessions.pauseDevSession(other))).toBe(
      Code.PermissionDenied,
    );
    expect(await code(sessions.resumeDevSession(other))).toBe(
      Code.PermissionDenied,
    );
    expect(
      await code(
        sessions.pauseDevSession({
          organizationId,
          devSessionId: MOCK_IDS.queuedDev,
        }),
      ),
    ).toBe(Code.FailedPrecondition);

    expect((await sessions.resumeDevSession(own)).devSession?.state).toBe(
      RequestState.RUNNING,
    );
    expect((await sessions.pauseDevSession(own)).devSession?.state).toBe(
      RequestState.PAUSING,
    );
    expect((await sessions.pauseDevSession(own)).devSession?.state).toBe(
      RequestState.PAUSING,
    );
    expect(await code(sessions.resumeDevSession(own))).toBe(
      Code.FailedPrecondition,
    );
    // The request follows its session and stays in the active list.
    const { requests } = await work.listRequests({ organizationId });
    expect(requests.find((r) => r.requestId === OWN)?.state).toBe(
      RequestState.PAUSING,
    );
    await sessions.getDevSession(own);
    const paused = (await sessions.getDevSession(own)).devSession;
    expect(paused?.state).toBe(RequestState.PAUSED);
    expect(paused?.pausedAt).toBeDefined();
    const deleted = (await sessions.deleteDevSession(own)).devSession;
    expect(deleted).toMatchObject({
      state: RequestState.ENDED,
      endReason: RequestEndReason.SESSION_DELETED,
      deviceState: DeviceState.UNSPECIFIED,
    });
    const { runners } = await work.listRunners({
      organizationId,
      includeEnded: true,
    });
    expect(runners.find((r) => r.runnerId === RUNNER)?.state).toBe(
      RunnerState.DELETED,
    );
    expect(await code(sessions.pauseDevSession(own))).toBe(
      Code.FailedPrecondition,
    );
  });
});

describe("dev session pause permission", () => {
  test("allows only the session owner", () => {
    const session = { ownerUserId: "owner" };
    for (const role of [Role.OWNER, Role.ADMIN, Role.MEMBER]) {
      expect(canPauseDevSession(role, "owner", session)).toBe(true);
      expect(canPauseDevSession(role, "other", session)).toBe(false);
    }
    expect(canPauseDevSession(undefined, "owner", session)).toBe(false);
    expect(canPauseDevSession(Role.OWNER, undefined, session)).toBe(false);
    expect(canPauseDevSession(Role.OWNER, "", { ownerUserId: "" })).toBe(false);
  });
});
