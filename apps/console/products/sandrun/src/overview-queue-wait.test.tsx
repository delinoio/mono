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
import { cleanup, screen, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import { compareQueueOrder } from "./queue.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
} from "./test-support.tsx";
import { MOBILE_TABLE_QUERY } from "./use-media-query.ts";

beforeEach(beforeEachConsoleTest);
afterEach(async () => {
  await afterEachConsoleTest();
  rstest.restoreAllMocks();
});

function installMatchMedia(mobile: boolean) {
  rstest.spyOn(window, "matchMedia").mockImplementation(
    (query) =>
      ({
        matches: query === MOBILE_TABLE_QUERY ? mobile : false,
        media: query,
        onchange: null,
        addEventListener: () => {},
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
      }) as MediaQueryList,
  );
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
});
