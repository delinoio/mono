// SPDX-License-Identifier: Apache-2.0
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type Request,
  RequestSchema,
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rstest,
  test,
} from "@rstest/core";
import { act, cleanup, screen, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { compareQueueOrder } from "./queue.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

function timestampAt(nanos: bigint) {
  return {
    seconds: nanos / 1_000_000_000n,
    nanos: Number(nanos % 1_000_000_000n),
  };
}

beforeEach(beforeEachConsoleTest);
afterEach(async () => {
  await afterEachConsoleTest();
  rstest.restoreAllMocks();
});

function installMatchMedia(mobile: boolean) {
  let matchesMobile = mobile;
  const listeners = new Set<(event: MediaQueryListEvent) => void>();
  rstest.spyOn(window, "matchMedia").mockImplementation((query) => {
    const target = query === MOBILE_TABLE_QUERY;
    return {
      get matches() {
        return target ? matchesMobile : false;
      },
      media: query,
      onchange: null,
      addEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (target && typeof listener === "function") {
          listeners.add(listener as (event: MediaQueryListEvent) => void);
        }
      },
      removeEventListener: (
        _type: string,
        listener: EventListenerOrEventListenerObject,
      ) => {
        if (target && typeof listener === "function") {
          listeners.delete(listener as (event: MediaQueryListEvent) => void);
        }
      },
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    } as MediaQueryList;
  });
  return {
    setMobile(next: boolean) {
      matchesMobile = next;
      const event = {
        matches: next,
        media: MOBILE_TABLE_QUERY,
      } as MediaQueryListEvent;
      for (const listener of listeners) listener(event);
    },
  };
}

/**
 * A mock transport whose live queue snapshot and request list share the three
 * queued requests. The mock still serves the organization, runner profiles,
 * OwnSand link and device pool.
 */
function queueTransport(requests: readonly Request[]): Transport {
  const ordered = [...requests].sort(compareQueueOrder);
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      listRequests: () => ({ requests: ordered }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        for (const request of ordered) {
          yield { event: { case: "request", value: request } };
        }
        yield { event: { case: "snapshotComplete", value: {} } };
        if (!signal.aborted) {
          // The TypeScript lib target predates Promise.withResolvers.
          await new Promise<void>((resolve) => {
            signal.addEventListener("abort", () => resolve(), { once: true });
          });
        }
      },
    });
  });
  const mock = createMockTransport();
  return {
    ...mock,
    unary: (method, ...rest) =>
      (method.name === "ListRequests" ? router : mock).unary(method, ...rest),
    stream: (method, ...rest) =>
      (method.name === "WatchQueue" ? router : mock).stream(method, ...rest),
  };
}

function queuedRequest(queuedAtMs: number): Request {
  return create(RequestSchema, {
    requestId: "0193b000-0000-7000-8000-0000000000c1",
    organizationId: MOCK_IDS.acme,
    sourceKey: "Slow first response",
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    state: RequestState.QUEUED,
    priority: Priority.NORMAL,
    queuedAt: timestampFromMs(queuedAtMs),
  });
}

/**
 * A mock transport whose Requests list or Overview queue snapshot captures the
 * queue timestamp at read time, then waits for `gate` before responding.
 */
function heldQueueTransport(
  kind: "list" | "queue",
  onRead: () => void,
  gate: Promise<void>,
  onFetch: () => void,
): Transport {
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      async listRequests() {
        onFetch();
        const request = queuedRequest(Date.now() - 1_000);
        onRead();
        await gate;
        return { requests: [request] };
      },
      async *watchQueue(
        _request,
        { signal },
      ): AsyncGenerator<MessageInitShape<typeof WatchQueueResponseSchema>> {
        onFetch();
        const request = queuedRequest(Date.now() - 1_000);
        onRead();
        await gate;
        yield { event: { case: "request", value: request } };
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
  return {
    ...mock,
    unary: (method, ...rest) =>
      (kind === "list" && method.name === "ListRequests" ? router : mock).unary(
        method,
        ...rest,
      ),
    stream: (method, ...rest) =>
      (kind === "queue" && method.name === "WatchQueue" ? router : mock).stream(
        method,
        ...rest,
      ),
  };
}

function columnValues(table: HTMLElement, header: string) {
  const column = [...table.querySelectorAll("thead th")].findIndex(
    (cell) => cell.textContent === header,
  );
  expect(column).toBeGreaterThanOrEqual(0);
  return [...table.querySelectorAll("tbody tr")].map(
    (row) => row.children[column]?.textContent ?? null,
  );
}

function cardFieldValues(list: HTMLElement, label: string) {
  return within(list)
    .getAllByRole("listitem")
    .map((item) => {
      const term = within(item)
        .getAllByRole("term")
        .find((element) => element.textContent === label);
      expect(term).toBeTruthy();
      return term!.nextElementSibling?.textContent ?? null;
    });
}

async function readOverviewWaits(mobile: boolean) {
  if (mobile) {
    const list = await screen.findByRole("list", {
      name: "Waiting requests",
    });
    return cardFieldValues(list, "Waiting");
  }
  const table = await screen.findByRole("table", { name: "Waiting requests" });
  return columnValues(table, "Waiting");
}

async function readRequestsWaits(mobile: boolean) {
  if (mobile) {
    const list = await screen.findByRole("list", { name: "Requests" });
    return cardFieldValues(list, "Queue wait");
  }
  const table = await screen.findByRole("table", { name: "Requests" });
  return columnValues(table, "Queue wait");
}

describe("queue wait on Overview and Requests", () => {
  test.each([false, true])(
    "shows an unknown queue wait as a dash on both pages (mobile cards: %s)",
    async (mobile) => {
      if (mobile) installMatchMedia(true);
      const now = Date.now();
      rstest.spyOn(Date, "now").mockReturnValue(now);
      const requests = [
        create(RequestSchema, {
          requestId: "0193b000-0000-7000-8000-0000000000a1",
          sourceKey: "Missing queue timestamp",
          runnerProfileId: MOCK_IDS.linuxProfile,
          kind: WorkloadKind.GITHUB_JOB,
          state: RequestState.QUEUED,
          priority: Priority.NORMAL,
        }),
        create(RequestSchema, {
          requestId: "0193b000-0000-7000-8000-0000000000a2",
          sourceKey: "Waiting 87 seconds",
          runnerProfileId: MOCK_IDS.linuxProfile,
          kind: WorkloadKind.GITHUB_JOB,
          state: RequestState.QUEUED,
          priority: Priority.NORMAL,
          queuedAt: timestampFromMs(now - 87_000),
        }),
        create(RequestSchema, {
          requestId: "0193b000-0000-7000-8000-0000000000a3",
          sourceKey: "High priority",
          runnerProfileId: MOCK_IDS.linuxProfile,
          kind: WorkloadKind.GITHUB_JOB,
          state: RequestState.QUEUED,
          priority: Priority.HIGH,
          queuedAt: timestampFromMs(now - 30_000),
        }),
      ];
      const transport = queueTransport(requests);

      renderConsole(`/orgs/${MOCK_IDS.acme}`, { transport });
      const overviewWaits = await readOverviewWaits(mobile);
      expect(overviewWaits).toEqual(["30 s", "—", "1 min"]);

      cleanup();
      renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
      const requestsWaits = await readRequestsWaits(mobile);
      expect(requestsWaits).toEqual(overviewWaits);
    },
  );

  test.each([false, true])(
    "shows equal queue waits for equal intervals at different sub-millisecond alignments (mobile cards: %s)",
    async (mobile) => {
      if (mobile) installMatchMedia(true);
      const now = 1_700_000_000_000;
      rstest.spyOn(Date, "now").mockReturnValue(now);
      const baseNanos = BigInt(now) * 1_000_000n;
      const pairs = [
        { secondOffset: 0, durationNanos: 499_600_000n },
        { secondOffset: 1, durationNanos: 59_499_600_000n },
        { secondOffset: 2, durationNanos: 59_500_000_000n },
      ];
      let sequence = 0;
      const requests = pairs.flatMap(({ secondOffset, durationNanos }) =>
        [0n, 800_000n].map((offsetNanos) => {
          sequence += 1;
          const queuedNanos =
            baseNanos + BigInt(secondOffset) * 1_000_000_000n + offsetNanos;
          return create(RequestSchema, {
            requestId: `0193b000-0000-7000-8000-00000000${sequence.toString(16).padStart(4, "0")}`,
            organizationId: MOCK_IDS.acme,
            sourceKey: `wait-${sequence}`,
            runnerProfileId: MOCK_IDS.linuxProfile,
            kind: WorkloadKind.GITHUB_JOB,
            state: RequestState.RUNNING,
            priority: Priority.NORMAL,
            queuedAt: timestampAt(queuedNanos),
            startedAt: timestampAt(queuedNanos + durationNanos),
          });
        }),
      );
      const transport = queueTransport(requests);

      renderConsole(`/orgs/${MOCK_IDS.acme}/requests`, { transport });
      const waits = await readRequestsWaits(mobile);
      expect(waits).toEqual(["0 s", "0 s", "59 s", "59 s", "1 min", "1 min"]);
    },
  );

  test.each(["Requests", "Overview"] as const)(
    "includes the first response delay in the first queue wait on %s",
    async (page) => {
      rstest.useFakeTimers({
        toFake: ["Date", "setInterval", "clearInterval"],
      });
      try {
        rstest.setSystemTime(1_700_000_000_000);
        const media = installMatchMedia(false);
        let release!: () => void;
        const gate = new Promise<void>((resolve) => {
          release = resolve;
        });
        let read!: () => void;
        const readStarted = new Promise<void>((resolve) => {
          read = resolve;
        });
        let fetches = 0;
        const transport = heldQueueTransport(
          page === "Requests" ? "list" : "queue",
          read,
          gate,
          () => {
            fetches += 1;
          },
        );
        const path =
          page === "Requests"
            ? `/orgs/${MOCK_IDS.acme}/requests`
            : `/orgs/${MOCK_IDS.acme}`;
        const readWaits =
          page === "Requests" ? readRequestsWaits : readOverviewWaits;

        renderConsole(path, { transport });
        await readStarted;
        await act(async () => {
          rstest.advanceTimersByTime(10_000);
        });
        await act(async () => {
          release();
          await gate;
        });
        expect(await readWaits(false)).toEqual(["11 s"]);

        await act(async () => {
          media.setMobile(true);
        });
        expect(await readWaits(true)).toEqual(["11 s"]);

        await act(async () => {
          rstest.advanceTimersByTime(5_000);
        });
        expect(await readWaits(true)).toEqual(["16 s"]);
        expect(fetches).toBe(1);
      } finally {
        cleanup();
        rstest.useRealTimers();
      }
    },
  );
});
