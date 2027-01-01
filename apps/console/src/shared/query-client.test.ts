// SPDX-License-Identifier: Apache-2.0
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { describe, expect, test } from "@rstest/core";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { captureQueryFailure, invalidateServices } from "./query-client.ts";

const ORG = "0193b000-0000-7000-8000-000000000001";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((finish) => {
    resolve = finish;
  });
  return { promise, resolve };
}

async function settle(ms = 20) {
  await new Promise((resolve) => setTimeout(resolve, ms));
}

/** Observes a Requests list read like a mounted Requests page. */
function observeRequests(
  queryClient: QueryClient,
  read: (call: number) => Promise<string>,
) {
  let calls = 0;
  const observer = new QueryObserver<string, Error>(queryClient, {
    queryKey: createConnectQueryKey({
      schema: WorkService.method.listRequests,
      input: { organizationId: ORG },
      cardinality: "finite",
    }),
    queryFn: () => read((calls += 1)),
  });
  // An observer keeps the query active, like a mounted list.
  observer.subscribe(() => undefined);
  return { observer, calls: () => calls };
}

describe("captureQueryFailure", () => {
  test("copies the error state and fetch metadata needed for restoration", () => {
    const queryClient = new QueryClient();
    const query = queryClient.getQueryCache().build(queryClient, {
      queryKey: ["failed-continuation"],
      queryFn: async () => "value",
    });
    const error = new Error("continuation failed");
    const fetchMeta = { fetchMore: { direction: "forward" as const } };
    query.setState({
      status: "error",
      error,
      errorUpdatedAt: 123,
      errorUpdateCount: 2,
      fetchFailureCount: 2,
      fetchFailureReason: error,
      fetchMeta,
    });

    expect(captureQueryFailure(query)).toEqual({
      status: "error",
      error,
      errorUpdatedAt: 123,
      errorUpdateCount: 2,
      fetchFailureCount: 2,
      fetchFailureReason: error,
      fetchMeta,
    });
    queryClient.clear();
  });
});

describe("invalidateServices", () => {
  test("restarts a first read that started before the write", async () => {
    const queryClient = new QueryClient();
    const stale = deferred<string>();
    const requests = observeRequests(queryClient, (call) =>
      call === 1 ? stale.promise : Promise.resolve("after-write"),
    );
    await settle();
    expect(requests.calls()).toBe(1);

    // The write completes while the first read has no cached data yet.
    await invalidateServices(queryClient, DevSessionService, WorkService);
    await settle();
    expect(requests.calls()).toBe(2);
    expect(requests.observer.getCurrentResult().data).toBe("after-write");

    // The old response arrives late and must not replace the newer state.
    stale.resolve("before-write");
    await settle();
    expect(requests.observer.getCurrentResult().data).toBe("after-write");
    queryClient.clear();
  });

  test("refetches a read that already holds data once", async () => {
    const queryClient = new QueryClient();
    const requests = observeRequests(queryClient, (call) =>
      Promise.resolve(`read-${call}`),
    );
    await settle();
    expect(requests.observer.getCurrentResult().data).toBe("read-1");

    await invalidateServices(queryClient, WorkService);
    await settle();
    expect(requests.calls()).toBe(2);
    expect(requests.observer.getCurrentResult().data).toBe("read-2");
    queryClient.clear();
  });

  test("keeps a pending read of a service that is not invalidated", async () => {
    const queryClient = new QueryClient();
    const held = deferred<string>();
    const requests = observeRequests(queryClient, () => held.promise);
    await settle();

    await invalidateServices(queryClient, DevSessionService);
    await settle();
    expect(requests.calls()).toBe(1);

    held.resolve("list");
    await settle();
    expect(requests.observer.getCurrentResult().data).toBe("list");
    queryClient.clear();
  });
});
