// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createQueryOptions,
} from "@connectrpc/connect-query";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  GitHubInstallationState,
  OwnSandLinkState,
  RequestState,
  RunnerState,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import {
  type ListMembersRequest,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import {
  type GetOrganizationResponse,
  OrganizationSettingsSchema,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  linkedSetupTransport,
  setupWithGitHubInstallations,
} from "../e2e/setup-guidance-fixture.ts";
import { MAX_PAGE_SIZE } from "./api.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
  settle,
  click,
  type,
  refetch,
  failingTransport,
  gatedTransport,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

/** The point at which a held `WatchQueue` stream waits for its test. */
enum QueueGate {
  /** The first stream, before its terminal error. */
  Failure,
  /** The stream that replaces it, before its snapshot. */
  Replacement,
}

type QueueStream = AsyncGenerator<
  MessageInitShape<typeof WatchQueueResponseSchema>
>;

/**
 * A `WatchQueue` transport whose streams wait until a test releases them.
 * Each wait also ends when the stream's signal aborts. The console aborts its
 * stream when it unmounts, so the file's `afterEach` hook ends the handler
 * even when a test fails before it releases the stream.
 */
function heldQueue(
  script: (
    stream: number,
    hold: (gate: QueueGate) => Promise<void>,
  ) => QueueStream,
) {
  const releases = new Map<QueueGate, () => void>();
  const released = new Map(
    [QueueGate.Failure, QueueGate.Replacement].map((gate) => [
      gate,
      new Promise<void>((resolve) => releases.set(gate, resolve)),
    ]),
  );
  const state = {
    streams: 0,
    ended: 0,
    held: [] as QueueGate[],
  };
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      async *watchQueue(_request, { signal }) {
        const hold = async (gate: QueueGate) => {
          state.held.push(gate);
          await Promise.race([
            released.get(gate),
            new Promise<void>((resolve) => {
              if (signal.aborted) resolve();
              signal.addEventListener("abort", () => resolve(), { once: true });
            }),
          ]);
          signal.throwIfAborted();
        };
        try {
          yield* script(++state.streams, hold);
        } finally {
          state.ended++;
        }
      },
    });
  });
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
  };
  return Object.assign(state, {
    transport,
    release: (gate: QueueGate) => releases.get(gate)!(),
  });
}

/** The first stream fails before its first snapshot. */
function queueFailingBeforeSnapshot(withPartialData: boolean) {
  return heldQueue(async function* (stream, hold): QueueStream {
    if (stream === 1) {
      if (withPartialData) {
        yield {
          event: {
            case: "request",
            value: { requestId: "partial", state: RequestState.QUEUED },
          },
        };
        yield {
          event: {
            case: "runner",
            value: { runnerId: "partial", state: RunnerState.WARM },
          },
        };
      }
      await hold(QueueGate.Failure);
      throw new ConnectError("internal error", Code.Internal);
    }
    await hold(QueueGate.Replacement);
    yield { event: { case: "snapshotComplete", value: {} } };
  });
}

/** The first snapshot arrives, and then the stream fails for good. */
function queueFailingAfterSnapshot(afterReconnect: boolean) {
  return heldQueue(async function* (stream, hold): QueueStream {
    if (stream === 1) {
      yield {
        event: {
          case: "request",
          value: { requestId: "queued", state: RequestState.QUEUED },
        },
      };
      yield {
        event: {
          case: "runner",
          value: { runnerId: "warm", state: RunnerState.WARM },
        },
      };
      yield { event: { case: "snapshotComplete", value: {} } };
      await hold(QueueGate.Failure);
      if (afterReconnect) {
        throw new ConnectError("retryable error", Code.Unavailable);
      }
    }
    if (stream === (afterReconnect ? 2 : 1)) {
      throw new ConnectError("internal error", Code.Internal);
    }
    await hold(QueueGate.Replacement);
    yield { event: { case: "snapshotComplete", value: {} } };
  });
}

describe("organization navigation focus", () => {
  test("moves focus to the destination heading after navigation and browser Back", async () => {
    const requestsPath = `/orgs/${MOCK_IDS.acme}/requests`;
    renderConsole(requestsPath);

    await screen.findByRole("heading", { level: 1, name: "Requests" });
    await click(screen.getByRole("link", { name: "Runners" }));

    const runnersHeading = await screen.findByRole("heading", {
      level: 1,
      name: "Runners",
    });
    expect(document.activeElement).toBe(runnersHeading);

    await act(async () => {
      window.history.replaceState(null, "", requestsPath);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });

    const requestsHeading = await screen.findByRole("heading", {
      level: 1,
      name: "Requests",
    });
    await waitFor(() => expect(document.activeElement).toBe(requestsHeading));
  });

  test("waits for an uncached organization and focuses only the latest route", async () => {
    const { transport, calls } = gatedTransport("GetOrganization");
    renderConsole("/", { transport });

    await click(await screen.findByRole("link", { name: /Acme Robotics/ }));
    await waitFor(() => expect(calls).toHaveLength(1));
    const requestsPath = `/orgs/${MOCK_IDS.acme}/requests`;
    await act(async () => {
      window.history.pushState(null, "", requestsPath);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });

    await act(async () => calls[0].settle());

    const requestsHeading = await screen.findByRole("heading", {
      level: 1,
      name: "Requests",
    });
    expect(screen.queryByRole("heading", { name: "Overview" })).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(requestsHeading));
  });

  test("keeps later user focus while an uncached organization loads", async () => {
    const { transport, calls } = gatedTransport("GetOrganization");
    const queryClient = renderConsole("/", { transport });

    await click(await screen.findByRole("link", { name: /Acme Robotics/ }));
    await waitFor(() => expect(calls).toHaveLength(1));
    const accountSettings = screen.getByRole("link", {
      name: "Account settings",
    });
    accountSettings.focus();

    await act(async () => calls[0].settle());

    await screen.findByRole("heading", { level: 1, name: "Overview" });
    expect(document.activeElement).toBe(accountSettings);

    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId: MOCK_IDS.acme },
      transport,
      cardinality: "finite",
    });
    await act(async () => {
      queryClient.setQueryData<GetOrganizationResponse>(queryKey, (former) =>
        former?.organization
          ? {
              ...former,
              organization: {
                ...former.organization,
                settings: create(OrganizationSettingsSchema, {
                  maxDevSessionsPerUser: 3,
                }),
              },
            }
          : former,
      );
    });
    expect(
      queryClient.getQueryData<GetOrganizationResponse>(queryKey)?.organization
        ?.settings?.maxDevSessionsPerUser,
    ).toBe(3);
    expect(document.activeElement).toBe(accountSettings);
  });

  test("keeps input focus when a settings save refreshes organization without navigation", async () => {
    const { transport, calls } = gatedTransport("UpdateOrganizationSettings");
    const queryClient = renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, {
      transport,
    });
    await screen.findByRole("heading", { level: 1, name: "Requests" });
    await click(screen.getByRole("link", { name: "Settings" }));
    await screen.findByRole("heading", { level: 1, name: "Settings" });
    const input = await screen.findByRole("textbox", {
      name: "Limit per user",
    });
    await type(input, "3");
    await click(screen.getByRole("button", { name: "Save limit" }));
    await waitFor(() => expect(calls).toHaveLength(1));

    input.focus();
    await type(input, "4");

    const queryKey = createConnectQueryKey({
      schema: OrganizationService.method.getOrganization,
      input: { organizationId: MOCK_IDS.acme },
      transport,
      cardinality: "finite",
    });
    await act(async () => calls[0].settle());
    await waitFor(() =>
      expect(
        queryClient.getQueryData<GetOrganizationResponse>(queryKey)
          ?.organization?.settings?.maxDevSessionsPerUser,
      ).toBe(3),
    );
    expect(
      document.activeElement,
      "The settings cache refresh must not replace the user's focused input",
    ).toBe(input);
  });
});

describe("overview", () => {
  test.each([
    [MOCK_IDS.globex, "link an OwnSand organization", false],
    [MOCK_IDS.northwind, "replace the OwnSand API key", true],
  ])(
    "guides organization %s to integrations when the OwnSand link is inactive",
    async (organizationId, nextStep, hasInvalidLink) => {
      const mock = createMockTransport();
      const getCapacity = rs.fn();
      const transport: Transport = {
        ...mock,
        unary: (method, ...rest) => {
          if (method.name === "GetCapacity") getCapacity();
          return mock.unary(method, ...rest);
        },
      };
      renderConsole(`/orgs/${organizationId}`, { transport });
      const pool = within(
        await screen.findByRole("region", { name: "Device pool" }),
      );
      const integrations = await pool.findByRole("link", {
        name: "Go to integrations",
      });
      expect(integrations.getAttribute("href")).toBe(
        `/orgs/${organizationId}/integrations`,
      );
      expect(pool.getByText(new RegExp(nextStep))).toBeTruthy();
      expect(pool.queryByRole("alert")).toBeNull();
      expect(pool.queryByRole("button", { name: "Try again" })).toBeNull();
      expect(getCapacity).not.toHaveBeenCalled();
      if (hasInvalidLink) {
        const banner = screen.getByRole("alert", { name: "OwnSand link" });
        expect(
          within(banner).getByText("Runners are not starting"),
        ).toBeTruthy();
      }
    },
  );

  test("shows no devices when the active OwnSand link has an empty pool", async () => {
    const transport = createMockTransport();
    await createClient(OwnSandLinkService, transport).setOwnSandLink({
      organizationId: MOCK_IDS.globex,
      ownsandOrganizationId: "ownsand-globex-fixture",
      ownsandApiKey: "osk_fixture",
    });
    renderConsole(`/orgs/${MOCK_IDS.globex}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    expect(await pool.findByText("No devices")).toBeTruthy();
    expect(pool.queryByRole("region", { name: "Devices table" })).toBeNull();
  });

  test("offers to retry a failed capacity request for an active link", async () => {
    const mock = createMockTransport();
    let failCapacity = true;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetCapacity" && failCapacity) {
          throw new ConnectError("Capacity unavailable", Code.Unavailable);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    const alert = await pool.findByRole("alert");
    expect(alert.textContent).toContain("SandRun is not available right now");
    failCapacity = false;
    await click(
      within(alert).getByRole("button", {
        name: "Try again to load the device pool",
      }),
    );
    expect(await pool.findByText("build-box")).toBeTruthy();
    expect(pool.queryByRole("alert")).toBeNull();
  });

  test("names the queue and device pool retries when both requests fail", async () => {
    const queue = queueFailingBeforeSnapshot(false);
    const transport: Transport = {
      ...queue.transport,
      unary: async (method, ...rest) => {
        if (method.name === "GetCapacity") {
          throw new ConnectError("capacity failed", Code.Internal);
        }
        return queue.transport.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    const poolAlert = await pool.findByRole("alert");
    expect(poolAlert.textContent).toContain("Could not load the device pool.");
    await act(async () => queue.release(QueueGate.Failure));
    expect(
      await screen.findByText("Could not load the live queue."),
    ).toBeTruthy();
    expect(
      within(poolAlert).getByRole("button", {
        name: "Try again to load the device pool",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Try again to load the live queue" }),
    ).toBeTruthy();
  });

  test("shows the key replacement guidance once a capacity rejection invalidates the link", async () => {
    const mock = createMockTransport();
    const calls = { capacity: 0, link: 0 };
    let invalid = false;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetCapacity") {
          calls.capacity++;
          invalid = true;
          throw new ConnectError(
            "OwnSand rejected the API key used for this capacity request.",
            Code.FailedPrecondition,
          );
        }
        const response = await mock.unary(method, ...rest);
        if (method.name === "GetOwnSandLink") {
          calls.link++;
          const message = response.message as { link?: { state: number } };
          if (invalid && message.link !== undefined) {
            message.link = { ...message.link, state: OwnSandLinkState.INVALID };
          }
        }
        return response;
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    expect(await pool.findByText(/replace the OwnSand API key/)).toBeTruthy();
    expect(
      pool
        .getByRole("link", { name: "Go to integrations" })
        .getAttribute("href"),
    ).toBe(`/orgs/${MOCK_IDS.acme}/integrations`);
    expect(pool.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(pool.queryByRole("alert")).toBeNull();
    expect(calls.link).toBeGreaterThanOrEqual(2);
    await settle(60);
    expect(calls.capacity).toBe(1);
  });

  test("keeps the capacity retry when a transient failure leaves the link active", async () => {
    const mock = createMockTransport();
    let capacityCalls = 0;
    let linkCalls = 0;
    const transport: Transport = {
      ...mock,
      unary: async (method, ...rest) => {
        if (method.name === "GetOwnSandLink") linkCalls++;
        if (method.name === "GetCapacity") {
          capacityCalls++;
          throw new ConnectError("Capacity unavailable", Code.Unknown);
        }
        return mock.unary(method, ...rest);
      },
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
    const pool = within(
      await screen.findByRole("region", { name: "Device pool" }),
    );
    const alert = await pool.findByRole("alert");
    expect(
      within(alert).getByRole("button", {
        name: "Try again to load the device pool",
      }),
    ).toBeTruthy();
    await settle(60);
    expect(linkCalls).toBe(1);
    expect(capacityCalls).toBe(1);
  });

  test("shows waiting requests in queue order and the device pool", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}`);
    const table = await screen.findByRole("table", {
      name: "Waiting requests",
    });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => r.children[2]!.textContent)).toEqual([
      "GitHub job",
      "Dev session",
    ]);
    expect(await screen.findByText("build-box")).toBeTruthy();
    expect(
      screen
        .getByRole("link", { name: "Manage devices in OwnSand" })
        .getAttribute("href"),
    ).toBe(
      `https://console.delino.io/orgs/${MOCK_IDS.ownsandAcme}/ownsand/devices`,
    );
  });

  test("reconnects when the WatchQueue stream ends", async () => {
    let endFirstStream!: () => void;
    const firstStreamEnd = new Promise<void>((resolve) => {
      endFirstStream = resolve;
    });
    let streams = 0;
    const queue = createRouterTransport((router) => {
      router.service(WorkService, {
        async *watchQueue(
          _request,
          { signal },
        ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
          const first = ++streams === 1;
          yield {
            event: {
              case: "request",
              value: {
                requestId: first ? "first-queue" : "second-queue",
                state: RequestState.QUEUED,
              },
            },
          };
          yield { event: { case: "snapshotComplete", value: {} } };
          if (first) {
            await firstStreamEnd;
            return;
          }
          // Keep the replacement stream open until the console unmounts.
          if (!signal.aborted) {
            await new Promise<void>((resolve) => {
              signal.addEventListener("abort", () => resolve(), { once: true });
            });
          }
        },
      });
    });
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      stream: (method, ...rest) =>
        (method.name === "WatchQueue" ? queue : mock).stream(method, ...rest),
    };
    renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });

    try {
      const table = await screen.findByRole("table", {
        name: "Waiting requests",
      });
      expect(
        within(table).getByRole("cell", { name: "first-queue" }),
      ).toBeTruthy();
      expect(streams).toBe(1);
    } finally {
      endFirstStream();
    }

    await waitFor(
      () => {
        const table = screen.getByRole("table", { name: "Waiting requests" });
        expect(
          within(table).getByRole("cell", { name: "second-queue" }),
        ).toBeTruthy();
        expect(
          within(table).queryByRole("cell", { name: "first-queue" }),
        ).toBeNull();
        expect(
          screen.getByRole("status", { name: "Queue updates" }).textContent,
        ).toBe("Live");
        expect(streams).toBe(2);
      },
      { timeout: 3000 },
    );
  });

  test.each([false, true])(
    "recovers from a terminal error before the first snapshot (partial data: %s)",
    async (withPartialData) => {
      const queue = queueFailingBeforeSnapshot(withPartialData);
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });

      const status = within(
        await screen.findByRole("status", { name: "Queue updates" }),
      );
      const queueLoading = { name: "Loading the queue" };
      const runnersLoading = { name: "Loading the runners" };
      expect(status.getByText("Connecting")).toBeTruthy();
      expect(screen.getByRole("status", queueLoading)).toBeTruthy();
      expect(screen.getByRole("status", runnersLoading)).toBeTruthy();
      expect(
        screen.queryByRole("region", { name: "Waiting requests table" }),
      ).toBeNull();

      // The first stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Failure));
      const disconnected = await status.findByText("Disconnected");
      expect(disconnected.getAttribute("data-variant")).toBe("neutral");
      const errorMessage = "Could not load the live queue.";
      expect(screen.getByText(errorMessage)).toBeTruthy();
      const retry = screen.getByRole("button", {
        name: "Try again to load the live queue",
      });
      expect(screen.queryByRole("status", queueLoading)).toBeNull();
      expect(screen.queryByRole("status", runnersLoading)).toBeNull();
      expect(
        screen.queryByRole("region", { name: "Waiting requests table" }),
      ).toBeNull();
      expect(screen.queryByText("No request is waiting")).toBeNull();
      expect(screen.queryByText("Warm", { selector: "dt" })).toBeNull();
      expect(queue.streams).toBe(1);

      await click(retry);
      expect(queue.streams).toBe(2);
      expect(status.getByText("Connecting")).toBeTruthy();
      expect(screen.getByRole("status", queueLoading)).toBeTruthy();
      expect(screen.getByRole("status", runnersLoading)).toBeTruthy();
      expect(screen.queryByText(errorMessage)).toBeNull();

      // The replacement stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Replacement));
      expect(status.getByText("Live").getAttribute("data-variant")).toBe(
        "success",
      );
      expect(screen.getByText("No request is waiting")).toBeTruthy();
      expect(
        screen.getByText("Warm", { selector: "dt" }).nextElementSibling
          ?.textContent,
      ).toBe("0");
    },
  );

  test("shows failing initial connection attempts and retries until the first snapshot", async () => {
    rs.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    let streams = 0;
    const router = createRouterTransport((routes) => {
      routes.service(WorkService, {
        async *watchQueue(
          _request,
          { signal },
        ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
          streams++;
          if (streams <= 4) {
            throw new ConnectError("unavailable", Code.Unavailable);
          }
          yield { event: { case: "snapshotComplete", value: {} } };
          if (!signal.aborted) {
            await new Promise<void>((resolve) => {
              signal.addEventListener("abort", () => resolve(), { once: true });
            });
          }
        },
      });
    });
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      stream: (method, ...rest) =>
        (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
    };
    try {
      renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
      const status = within(
        await screen.findByRole("status", { name: "Queue updates" }),
      );
      expect(status.getByText("Connecting")).toBeTruthy();
      expect(
        screen.getByRole("status", { name: "Loading the queue" }),
      ).toBeTruthy();

      await act(async () => {
        await rs.advanceTimersByTimeAsync(1000);
      });
      expect(streams).toBe(2);
      expect(status.getByText("Reconnecting")).toBeTruthy();
      expect(
        screen.getByText(
          "1 connection attempt failed. Retrying automatically…",
        ),
      ).toBeTruthy();
      expect(
        screen.getByRole("status", { name: "Loading the queue" }),
      ).toBeTruthy();

      await act(async () => {
        await rs.advanceTimersByTimeAsync(2000);
      });
      expect(streams).toBe(3);
      expect(
        screen.getByText(
          "2 connection attempts failed. Retrying automatically…",
        ),
      ).toBeTruthy();

      await act(async () => {
        await rs.advanceTimersByTimeAsync(4000);
      });
      expect(streams).toBe(4);
      expect(status.getByText("Reconnecting")).toBeTruthy();
      expect(
        screen.getByText(
          "3 connection attempts failed. Retrying automatically…",
        ),
      ).toBeTruthy();

      await act(async () => {
        await rs.advanceTimersByTimeAsync(8000);
      });
      expect(streams).toBe(5);
      expect(status.getByText("Live").getAttribute("data-variant")).toBe(
        "success",
      );
      expect(screen.queryByText(/connection attempt/)).toBeNull();
      expect(screen.getByText("No request is waiting")).toBeTruthy();
    } finally {
      cleanup();
      rs.useRealTimers();
    }
  });

  test.each([false, true])(
    "keeps the last snapshot after a terminal stream error (after an automatic reconnect: %s)",
    async (afterReconnect) => {
      const queue = queueFailingAfterSnapshot(afterReconnect);
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });

      const status = within(
        await screen.findByRole("status", { name: "Queue updates" }),
      );
      const warmCount = () =>
        screen.getByText("Warm", { selector: "dt" }).nextElementSibling
          ?.textContent;
      const live = await status.findByText("Live");
      expect(live.getAttribute("data-variant")).toBe("success");
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");

      // The first stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Failure));
      const disconnected = await status.findByText(
        "Disconnected",
        {},
        { timeout: 3000 },
      );
      expect(disconnected.getAttribute("data-variant")).toBe("neutral");
      expect(screen.getByText("Could not load the live queue.")).toBeTruthy();
      const retry = screen.getByRole("button", {
        name: "Try again to load the live queue",
      });
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");
      expect(queue.streams).toBe(afterReconnect ? 2 : 1);

      await click(retry);
      expect(status.getByText("Reconnecting")).toBeTruthy();
      expect(
        screen.queryByRole("button", {
          name: "Try again to load the live queue",
        }),
      ).toBeNull();
      expect(screen.getByText("queued")).toBeTruthy();
      expect(warmCount()).toBe("1");
      expect(queue.streams).toBe(afterReconnect ? 3 : 2);

      // The replacement stream is still held until this release.
      expect(queue.ended).toBe(queue.streams - 1);
      await act(async () => queue.release(QueueGate.Replacement));
      expect(status.getByText("Live").getAttribute("data-variant")).toBe(
        "success",
      );
      expect(screen.getByText("No request is waiting")).toBeTruthy();
      expect(warmCount()).toBe("0");
    },
  );

  test.each([
    [
      "first stream before a snapshot",
      () => queueFailingBeforeSnapshot(false),
      QueueGate.Failure,
    ],
    [
      "replacement stream before a snapshot",
      () => queueFailingBeforeSnapshot(false),
      QueueGate.Replacement,
    ],
    [
      "first stream after a snapshot",
      () => queueFailingAfterSnapshot(false),
      QueueGate.Failure,
    ],
    [
      "replacement stream after a snapshot",
      () => queueFailingAfterSnapshot(false),
      QueueGate.Replacement,
    ],
  ] as const)(
    "ends the held %s when the console unmounts before its release",
    async (_stream, createQueue, gate) => {
      const queue = createQueue();
      renderConsole(`/orgs/${MOCK_IDS.acme}`, {
        transport: queue.transport,
      });
      await waitFor(() => expect(queue.held).toEqual([QueueGate.Failure]));
      if (gate === QueueGate.Replacement) {
        await act(async () => queue.release(QueueGate.Failure));
        await click(
          await screen.findByRole(
            "button",
            { name: "Try again to load the live queue" },
            { timeout: 3000 },
          ),
        );
        await waitFor(() => expect(queue.held.at(-1)).toBe(gate));
      }
      expect(queue.ended).toBe(queue.streams - 1);

      // The file's `afterEach` hook unmounts the console in the same way
      // when a test fails before it releases a stream.
      cleanup();
      await waitFor(() => expect(queue.ended).toBe(queue.streams));
    },
  );
});

describe("setup guidance", () => {
  const globexPath = `/orgs/${MOCK_IDS.globex}`;
  const acmePath = `/orgs/${MOCK_IDS.acme}`;
  const northwindPath = `/orgs/${MOCK_IDS.northwind}`;

  async function linkOwnSandAction(route: string) {
    if (route === "") {
      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      return within(checklist).getByRole("link", { name: "Link OwnSand" });
    }
    await screen.findByText(/Next step: link OwnSand\./);
    return screen.getByRole("link", { name: "Link OwnSand" });
  }

  test.each(["", "/runners"])(
    "offers Link OwnSand on %s when a work-source query fails",
    async (route) => {
      renderConsole(globexPath + route, {
        transport: failingTransport(
          "ListGitHubInstallations",
          Code.Unavailable,
        ),
      });
      const action = await linkOwnSandAction(route);
      expect(action.getAttribute("href")).toBe(`${globexPath}/integrations`);
      if (route === "") {
        const checklist = screen.getByRole("region", {
          name: "Set up SandRun",
        });
        expect(
          within(checklist).queryByText("Connect GitHub for Actions"),
        ).toBeNull();
      }
    },
  );

  test.each(["", "/runners"])(
    "offers Link OwnSand on %s while profiles are pending",
    async (route) => {
      const { transport, calls } = gatedTransport("ListRunnerProfiles");
      renderConsole(globexPath + route, { transport });
      try {
        const action = await linkOwnSandAction(route);
        expect(action.getAttribute("href")).toBe(`${globexPath}/integrations`);
        expect(calls).toContainEqual(
          expect.objectContaining({
            input: expect.objectContaining({
              organizationId: MOCK_IDS.globex,
            }),
          }),
        );
      } finally {
        await act(() => {
          for (const call of calls) call.settle();
        });
      }
    },
  );

  test.each(["", "/runners"])(
    "uses the existing fallback on %s when the link lookup fails",
    async (route) => {
      const transport = failingTransport("GetOwnSandLink", Code.Unavailable);
      const client = renderConsole(globexPath + route, { transport });
      const linkOptions = createQueryOptions(
        OwnSandLinkService.method.getOwnSandLink,
        { organizationId: MOCK_IDS.globex },
        { transport },
      );
      await waitFor(() =>
        expect(client.getQueryState(linkOptions.queryKey)?.status).toBe(
          "error",
        ),
      );
      expect(
        screen.queryByRole("region", { name: "Set up SandRun" }),
      ).toBeNull();
      if (route === "/runners") {
        expect(
          await screen.findByText(/Runners start to handle waiting requests/),
        ).toBeTruthy();
        expect(screen.queryByRole("link", { name: "Link OwnSand" })).toBeNull();
      }
    },
  );

  test("asks members to contact an admin when profile creation is next", async () => {
    const transport = linkedSetupTransport(createMockTransport(), [
      "ListRunnerProfiles",
    ]);
    renderConsole(northwindPath, { transport });
    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = await within(checklist).findByRole("link", {
      name: "Create a runner profile",
    });

    await click(action);

    expect(
      await screen.findByText("Ask an admin to create a runner profile."),
    ).toBeTruthy();
    expect(screen.queryByText(/Next step: create a runner profile/)).toBeNull();
    expect(
      screen.queryByRole("link", { name: "Create a runner profile" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Create runner profile" }),
    ).toBeNull();
  });

  test.each([
    [
      OwnSandLinkState.INVALID,
      false,
      "Replace OwnSand API key",
      "integrations",
    ],
    [OwnSandLinkState.INVALID, true, "Replace OwnSand API key", "integrations"],
    [
      OwnSandLinkState.ACTIVE,
      false,
      "Connect GitHub for Actions",
      "integrations",
    ],
    [OwnSandLinkState.ACTIVE, true, "Create a runner profile", "profiles"],
  ] as const)(
    "shows the next action with link state %s and GitHub connected: %s",
    async (linkState, hasGitHub, actionName, destination) => {
      const emptyLists: Parameters<typeof linkedSetupTransport>[1] = [
        "ListRunnerProfiles",
      ];
      if (!hasGitHub) emptyLists.push("ListGitHubInstallations");
      const transport = linkedSetupTransport(
        createMockTransport(),
        emptyLists,
        linkState,
      );
      const client = renderConsole(acmePath, { transport });
      const profileListKey = [
        ...createConnectQueryKey({
          schema: RunnerProfileService.method.listRunnerProfiles,
          input: { organizationId: MOCK_IDS.acme },
          transport,
          cardinality: "finite",
        }),
        "all-pages",
      ];
      await waitFor(() =>
        expect(client.getQueryState(profileListKey)?.status).toBe("success"),
      );

      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      const ownSandStep = within(checklist)
        .getByText("Link OwnSand")
        .closest("li");
      expect(ownSandStep?.getAttribute("data-done")).toBe(
        String(linkState === OwnSandLinkState.ACTIVE),
      );
      const href = `${acmePath}/${destination}`;
      const action = within(checklist).getByRole("link", { name: actionName });
      expect(action.getAttribute("href")).toBe(href);

      await click(screen.getByRole("link", { name: "Runners" }));
      expect(await screen.findByText("No runners match")).toBeTruthy();
      const emptyAction = await screen.findByRole("link", { name: actionName });
      expect(emptyAction.getAttribute("href")).toBe(href);
    },
  );

  test.each([
    { firstState: GitHubInstallationState.SUSPENDED },
    { continuation: GitHubInstallationState.DELETED },
  ])("offers Integrations for inactive installations (%j)", async (options) => {
    const transport = setupWithGitHubInstallations(
      createMockTransport(),
      options,
    );
    renderConsole(acmePath, { transport });
    const actionName = "Connect GitHub for Actions";
    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", { name: actionName });
    expect(action.closest("li")?.getAttribute("data-done")).toBe("false");
    expect(action.getAttribute("href")).toBe(`${acmePath}/integrations`);

    await click(screen.getByRole("link", { name: "Runners" }));
    expect(await screen.findByText("No runners match")).toBeTruthy();
    const emptyAction = await screen.findByRole("link", { name: actionName });
    expect(emptyAction.getAttribute("href")).toBe(`${acmePath}/integrations`);
  });

  test("offers a runner profile when an active installation is on a later page", async () => {
    const transport = setupWithGitHubInstallations(createMockTransport(), {
      continuation: GitHubInstallationState.ACTIVE,
    });
    renderConsole(acmePath, { transport });
    const action = await screen.findByRole("link", {
      name: "Create a runner profile",
    });
    expect(action.getAttribute("href")).toBe(`${acmePath}/profiles`);
  });

  test("hides setup when the GitHub continuation fails", async () => {
    const transport = setupWithGitHubInstallations(createMockTransport(), {
      continuation: "fail",
    });
    const client = renderConsole(acmePath, { transport });
    const methodKey = createConnectQueryKey({
      schema: GitHubService.method.listGitHubInstallations,
      cardinality: undefined,
    });
    await waitFor(() => {
      const query = client
        .getQueryCache()
        .find({ queryKey: methodKey, exact: false });
      expect(query?.state.status).toBe("error");
      expect(query?.state.data).toBeUndefined();
    });

    expect(screen.queryByRole("region", { name: "Set up SandRun" })).toBeNull();
    await click(screen.getByRole("link", { name: "Runners" }));
    expect(
      await screen.findByText(/Runners start to handle waiting requests/),
    ).toBeTruthy();
  });

  /** Fails one method from the moment a test calls `fail`. */
  function failingAfterLoad(base: Transport, methodName: string) {
    let code: Code | undefined;
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (code !== undefined && method.name === methodName) {
          throw new ConnectError("Refresh failed", code);
        }
        return base.unary(method, ...args);
      },
    };
    return {
      transport,
      fail(next: Code | undefined) {
        code = next;
      },
    };
  }

  const createProfile = "Create a runner profile";

  test.each([
    {
      failed: "ListRunnerProfiles",
      options: { firstState: GitHubInstallationState.ACTIVE },
      step: createProfile,
    },
    {
      failed: "ListGitHubInstallations",
      options: { firstState: GitHubInstallationState.ACTIVE },
      step: createProfile,
    },
  ])(
    "hides $step after a terminal $failed refresh and restores it after recovery",
    async ({ failed, options, step }) => {
      const { transport, fail } = failingAfterLoad(
        setupWithGitHubInstallations(createMockTransport(), options),
        failed,
      );
      const client = renderConsole(acmePath, { transport });
      const checklist = await screen.findByRole("region", {
        name: "Set up SandRun",
      });
      expect(within(checklist).getByRole("link", { name: step })).toBeTruthy();

      fail(Code.PermissionDenied);
      await refetch(client);
      await waitFor(() =>
        expect(
          screen.queryByRole("region", { name: "Set up SandRun" }),
        ).toBeNull(),
      );
      await click(screen.getByRole("link", { name: "Runners" }));
      expect(
        await screen.findByText(/Runners start to handle waiting requests/),
      ).toBeTruthy();
      expect(screen.queryByRole("link", { name: step })).toBeNull();

      fail(undefined);
      await refetch(client);
      expect(await screen.findByRole("link", { name: step })).toBeTruthy();
    },
  );

  test.each([
    {
      failed: "ListRunnerProfiles",
      options: { firstState: GitHubInstallationState.ACTIVE },
    },
    {
      failed: "ListGitHubInstallations",
      options: { firstState: GitHubInstallationState.ACTIVE },
    },
  ])(
    "keeps $failed guidance after a transient refresh error",
    async ({ failed, options }) => {
      const { transport, fail } = failingAfterLoad(
        setupWithGitHubInstallations(createMockTransport(), options),
        failed,
      );
      const client = renderConsole(acmePath, { transport });
      await screen.findByRole("region", { name: "Set up SandRun" });

      fail(Code.Unavailable);
      await refetch(client);

      const checklist = screen.getByRole("region", { name: "Set up SandRun" });
      expect(
        within(checklist).getByRole("link", { name: createProfile }),
      ).toBeTruthy();
      await click(screen.getByRole("link", { name: "Runners" }));
      expect(await screen.findByText("No runners match")).toBeTruthy();
      expect(
        (await screen.findByRole("link", { name: createProfile })).getAttribute(
          "href",
        ),
      ).toBe(`${acmePath}/profiles`);
    },
  );

  test("offers a work source when GitHub is disconnected and profiles fail", async () => {
    const mock = linkedSetupTransport(createMockTransport(), [
      "ListGitHubInstallations",
    ]);
    renderConsole(acmePath, {
      transport: failingTransport("ListRunnerProfiles", Code.Unavailable, mock),
    });

    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", {
      name: "Connect GitHub for Actions",
    });
    expect(action.getAttribute("href")).toBe(`${acmePath}/integrations`);
    expect(within(checklist).queryByText(createProfile)).toBeNull();
  });

  test("hides the unknown profile step after a terminal refresh failure", async () => {
    const { transport, fail } = failingAfterLoad(
      setupWithGitHubInstallations(createMockTransport(), {}),
      "ListRunnerProfiles",
    );
    const client = renderConsole(acmePath, { transport });
    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    expect(within(checklist).getByText(createProfile)).toBeTruthy();

    fail(Code.PermissionDenied);
    await refetch(client);
    await waitFor(() =>
      expect(within(checklist).queryByText(createProfile)).toBeNull(),
    );
    expect(
      within(checklist).getByRole("link", {
        name: "Connect GitHub for Actions",
      }),
    ).toBeTruthy();

    fail(undefined);
    await refetch(client);
    expect(await within(checklist).findByText(createProfile)).toBeTruthy();
  });

  test("hides the unknown profile step in the mounted checklist", async () => {
    const mock = linkedSetupTransport(createMockTransport(), [
      "ListGitHubInstallations",
    ]);
    const mount = {
      organizationPath: "/orgs/studio",
      organizationId: MOCK_IDS.acme,
    };
    renderConsole(`${mount.organizationPath}/sandrun`, {
      transport: failingTransport("ListRunnerProfiles", Code.Unavailable, mock),
      mount,
    });

    const checklist = await screen.findByRole("region", {
      name: "Set up SandRun",
    });
    const action = within(checklist).getByRole("link", {
      name: "Connect GitHub for Actions",
    });
    expect(action.getAttribute("href")).toBe(
      `${mount.organizationPath}/sandrun/integrations`,
    );
    expect(within(checklist).queryByText(createProfile)).toBeNull();
  });

  test("clears setup after a successful runner profile retry", async () => {
    const base = linkedSetupTransport(createMockTransport(), [
      "ListGitHubInstallations",
    ]);
    let failProfiles = true;
    const transport: Transport = {
      ...base,
      async unary(method, ...args) {
        if (failProfiles && method.name === "ListRunnerProfiles") {
          throw new ConnectError("Profile read failed", Code.Unavailable);
        }
        return base.unary(method, ...args);
      },
    };
    renderConsole(acmePath, { transport });

    expect(
      await screen.findByText(/Could not load runner profiles/),
    ).toBeTruthy();
    expect(screen.getByRole("region", { name: "Set up SandRun" })).toBeTruthy();

    failProfiles = false;
    await click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() =>
      expect(
        screen.queryByRole("region", { name: "Set up SandRun" }),
      ).toBeNull(),
    );
  });
});

describe("complete list refresh with a repeated token", () => {
  test.each([{ route: "members", method: MemberService.method.listMembers }])(
    "keeps the cached $route after a refresh cycle",
    async ({ route, method }) => {
      const organizationId = MOCK_IDS.acme;
      const pageTokens: string[] = [];
      let rowPrefix = "Cached";
      let repeatToken = false;
      const page = (pageToken: string) => {
        pageTokens.push(pageToken);
        return {
          name: `${rowPrefix} row ${pageToken || "first"}`,
          nextPageToken:
            pageToken === ""
              ? "a"
              : pageToken === "a"
                ? "b"
                : repeatToken
                  ? "a"
                  : "",
        };
      };
      const mock = createMockTransport();
      const fixture = createRouterTransport((router) => {
        router.service(MemberService, {
          listMembers({ pageToken }) {
            const { name, nextPageToken } = page(pageToken);
            return {
              members: [{ displayName: name, userId: pageToken || "first" }],
              nextPageToken,
            };
          },
        });
      });
      const transport: Transport = {
        ...mock,
        unary: (rpc, ...args) =>
          (rpc.name === method.name ? fixture : mock).unary(rpc, ...args),
      };
      const client = renderConsole(`/orgs/${organizationId}/${route}`, {
        transport,
      });
      await screen.findByText(/^Cached row b\b/);
      expect(pageTokens).toEqual(["", "a", "b"]);

      rowPrefix = "Fresh";
      repeatToken = true;
      await act(async () =>
        client.invalidateQueries({
          queryKey: createConnectQueryKey({
            schema: method.parent,
            cardinality: "infinite",
            transport,
          }),
        }),
      );
      expect(await screen.findByText(/The last refresh failed/)).toBeTruthy();
      expect(screen.getByText(/^Cached row first\b/)).toBeTruthy();
      expect(screen.getByText(/^Cached row b\b/)).toBeTruthy();
      expect(screen.queryAllByText(/^Fresh row/)).toHaveLength(0);
      expect(pageTokens).toEqual(["", "a", "b", "", "a", "b"]);

      repeatToken = false;
      await click(screen.getByRole("button", { name: "Try again" }));
      expect(await screen.findByText(/^Fresh row b\b/)).toBeTruthy();
      expect(screen.queryByText(/The last refresh failed/)).toBeNull();
      expect(pageTokens).toEqual(["", "a", "b", "", "a", "b", "", "a", "b"]);
    },
  );
});

describe("member names in Audit and Dev Sessions", () => {
  const laterMemberId = "member-201";
  const ownerIds = [laterMemberId, MOCK_USER, "unnamed", "departed"];
  const tables = [
    { section: "audit", name: "Audit events", column: 2 },
    { section: "dev-sessions", name: "Dev sessions", column: 1 },
  ];

  function nameFixture({ failContinuation = false } = {}) {
    let continueRoster!: () => void;
    const continuation = new Promise<void>((resolve) => {
      continueRoster = resolve;
    });
    const lists: ListMembersRequest[] = [];
    const mock = createMockTransport();
    const fixture = createRouterTransport((router) => {
      router.service(MemberService, {
        async listMembers(req) {
          lists.push(req);
          if (req.organizationId === MOCK_IDS.northwind) {
            return {
              members: [
                { userId: laterMemberId, displayName: "Northwind Name" },
              ],
            };
          }
          if (req.pageToken === "p2") {
            await continuation;
            if (failContinuation) {
              throw new ConnectError(
                "Roster continuation failed",
                Code.Internal,
              );
            }
            return {
              members: [{ userId: laterMemberId, displayName: "Later Member" }],
            };
          }
          return {
            members: [
              { userId: MOCK_USER, displayName: "First Member" },
              { userId: "unnamed" },
              ...Array.from({ length: 198 }, (_, i) => ({
                userId: `filler-${i}`,
              })),
            ],
            nextPageToken: "p2",
          };
        },
      });
      router.service(AuditService, {
        listAuditEvents: () => ({
          events: [...ownerIds, ""].map((userId, i) => ({
            auditEventId: `event-${i}`,
            actorUserId: userId,
            subjectUserId: userId,
            actorApiKeyId: i === 0 ? MOCK_IDS.apiKey : "",
          })),
        }),
      });
      router.service(DevSessionService, {
        listDevSessions: () => ({
          devSessions: ownerIds.map((ownerUserId, i) => ({
            devSessionId: `session-${i}`,
            ownerUserId,
          })),
        }),
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        return ["ListMembers", "ListAuditEvents", "ListDevSessions"].includes(
          method.name,
        )
          ? fixture.unary(method, ...args)
          : mock.unary(method, ...args);
      },
    };
    return { transport, lists, continueRoster };
  }

  function columnText(table: HTMLElement, column: number) {
    return within(table)
      .getAllByRole("row")
      .slice(1)
      .map((row) => within(row).getAllByRole("cell")[column]!.textContent);
  }

  test.each(tables)(
    "updates names as roster pages arrive in $name",
    async ({ section, name, column }) => {
      const { transport, lists, continueRoster } = nameFixture();
      renderConsole(`/orgs/${MOCK_IDS.acme}/${section}`, { transport });

      const table = await screen.findByRole("table", { name });
      await waitFor(() => {
        expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]);
        expect(columnText(table, column)[0]).toContain(laterMemberId);
        expect(columnText(table, column)[1]).toContain("First Member");
      });
      expect(
        lists.map(({ organizationId, pageSize }) => [organizationId, pageSize]),
      ).toEqual([
        [MOCK_IDS.acme, MAX_PAGE_SIZE],
        [MOCK_IDS.acme, MAX_PAGE_SIZE],
      ]);

      continueRoster();
      await waitFor(() =>
        expect(columnText(table, column)[0]).toContain("Later Member"),
      );
      if (section === "audit") {
        expect(columnText(table, column)).toEqual([
          expect.stringContaining("Later Member with API key "),
          "First Member",
          "unnamed",
          "departed",
          "SandRun",
        ]);
        expect(columnText(table, 4)).toEqual([
          "Later Member",
          "First Member",
          "unnamed",
          "departed",
          "—",
        ]);
      } else {
        expect(columnText(table, column)).toEqual([
          "Later Member",
          "First Member (you)",
          "unnamed",
          "departed",
        ]);
      }
      expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]);
    },
  );

  test.each(tables)(
    "keeps rows and scopes names after a failed continuation in $name",
    async ({ section, name, column }) => {
      const { transport, lists, continueRoster } = nameFixture({
        failContinuation: true,
      });
      const client = renderConsole(`/orgs/${MOCK_IDS.acme}/${section}`, {
        transport,
      });
      const table = await screen.findByRole("table", { name });
      await waitFor(() =>
        expect(lists.map(({ pageToken }) => pageToken)).toEqual(["", "p2"]),
      );
      continueRoster();
      await waitFor(() =>
        expect(
          client
            .getQueryCache()
            .getAll()
            .some(
              (query) =>
                query.state.error instanceof ConnectError &&
                query.state.error.rawMessage === "Roster continuation failed",
            ),
        ).toBe(true),
      );

      expect(columnText(table, column).slice(0, 4)).toEqual([
        expect.stringContaining(laterMemberId),
        expect.stringContaining("First Member"),
        "unnamed",
        "departed",
      ]);

      await click(screen.getByRole("combobox", { name: "Organization" }));
      await click(
        await screen.findByRole("option", { name: /Northwind Labs/ }),
      );
      const northwindTable = await screen.findByRole("table", { name });
      await waitFor(() => {
        expect(columnText(northwindTable, column)[0]).toContain(
          "Northwind Name",
        );
      });
      expect(northwindTable.textContent).not.toContain("First Member");
      expect(
        lists.map(({ organizationId, pageToken }) => [
          organizationId,
          pageToken,
        ]),
      ).toEqual([
        [MOCK_IDS.acme, ""],
        [MOCK_IDS.acme, "p2"],
        [MOCK_IDS.northwind, ""],
      ]);
    },
  );
});

describe("table scroll regions without data", () => {
  test.each([
    [
      "",
      "GetCapacity",
      "Loading the device pool",
      "Devices table",
      "Try again to load the device pool",
    ],
    [
      "/audit",
      "ListAuditEvents",
      "Loading audit events",
      "Audit events table",
      "Try again",
    ],
  ])(
    "omits the region while %s loads or fails",
    async (path, method, loading, name, retryName) => {
      const { transport, calls } = gatedTransport(method);
      renderConsole(`/orgs/${MOCK_IDS.acme}${path}`, { transport });

      await waitFor(() => expect(calls).toHaveLength(1));
      expect(screen.getByRole("status", { name: loading })).toBeTruthy();
      expect(screen.queryByRole("region", { name })).toBeNull();

      await act(async () =>
        calls[0]!.settle(new ConnectError("Unavailable", Code.Unavailable)),
      );
      expect(
        await screen.findByRole("button", { name: retryName }),
      ).toBeTruthy();
      expect(screen.queryByRole("region", { name })).toBeNull();
    },
  );
});
