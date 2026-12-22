// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { createQueryClient } from "../api.ts";
import { QueryClientTracker } from "./query-client-teardown.ts";

/** A client like the one that renderConsole creates. */
function createFixtureClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

/** Runs one mutation to completion, which leaves it in the cache with a GC timer. */
async function completeMutation(client: QueryClient) {
  await client
    .getMutationCache()
    .build(client, { mutationFn: async () => "done" })
    .execute(undefined);
}

/** Settles one query, which leaves it in the cache with a GC timer. */
async function settleQuery(client: QueryClient) {
  await client.fetchQuery({
    queryKey: ["settled"],
    queryFn: async () => "settled",
  });
}

/** A promise that the test settles later, as a held request does. */
function deferred() {
  let resolve!: (value: string) => void;
  const promise = new Promise<string>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

function expectEmpty(client: QueryClient) {
  expect(client.getQueryCache().getAll()).toHaveLength(0);
  expect(client.getMutationCache().getAll()).toHaveLength(0);
}

// The GC timers of the cache entries are the subject: count the timers
// instead of waiting 300 seconds. Promises stay real.
beforeEach(() => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
});

afterEach(() => {
  rs.useRealTimers();
});

describe("QueryClientTracker", () => {
  test("disposes of a created client with a completed mutation and a settled query", async () => {
    const tracker = new QueryClientTracker();
    const client = tracker.track(createFixtureClient());
    await completeMutation(client);
    await settleQuery(client);
    // Without disposal both entries keep a pending GC timer.
    expect(rs.getTimerCount()).toBe(2);
    expect(client.getMutationCache().getAll()).toHaveLength(1);
    expect(client.getQueryCache().getAll()).toHaveLength(1);

    await tracker.dispose();

    expectEmpty(client);
    expect(rs.getTimerCount()).toBe(0);
    expect(tracker.size).toBe(0);
  });

  test("disposes of an injected client", async () => {
    const tracker = new QueryClientTracker();
    // The test builds this client, as a test that passes `queryClient` does.
    const injected = createQueryClient();
    tracker.track(injected);
    await completeMutation(injected);
    await settleQuery(injected);
    expect(rs.getTimerCount()).toBe(2);

    await tracker.dispose();

    expectEmpty(injected);
    expect(rs.getTimerCount()).toBe(0);
  });

  test("disposes of every client that the test used", async () => {
    const tracker = new QueryClientTracker();
    const first = tracker.track(createFixtureClient());
    const second = tracker.track(createFixtureClient());
    await settleQuery(first);
    await completeMutation(second);
    expect(tracker.size).toBe(2);

    await tracker.dispose();

    expectEmpty(first);
    expectEmpty(second);
    expect(rs.getTimerCount()).toBe(0);
  });

  test("leaves no timer after a held query that consumes its signal", async () => {
    const tracker = new QueryClientTracker();
    const client = tracker.track(createFixtureClient());
    let aborted = false;
    void client.prefetchQuery({
      queryKey: ["held"],
      queryFn: ({ signal }) =>
        new Promise<string>((_resolve, reject) => {
          signal.addEventListener("abort", () => {
            aborted = true;
            reject(new Error("aborted"));
          });
        }),
    });
    expect(client.isFetching()).toBe(1);

    await tracker.dispose();

    expect(aborted).toBe(true);
    expectEmpty(client);
    expect(rs.getTimerCount()).toBe(0);
  });

  test("leaves no timer when a held query that ignores its signal settles after disposal", async () => {
    const tracker = new QueryClientTracker();
    const client = tracker.track(createFixtureClient());
    const held = deferred();
    void client.prefetchQuery({
      queryKey: ["held"],
      queryFn: () => held.promise,
    });
    expect(client.isFetching()).toBe(1);

    await tracker.dispose();
    // The request ignored the cancellation and settles late.
    held.resolve("late");
    await Promise.resolve();
    await Promise.resolve();

    expectEmpty(client);
    expect(rs.getTimerCount()).toBe(0);
  });

  test("keeps a client usable until disposal, so a manual unmount and remount can reuse it", async () => {
    const tracker = new QueryClientTracker();
    const client = createFixtureClient();
    tracker.track(client);
    await settleQuery(client);
    // A second render passes the same client again: tracking is idempotent
    // and nothing is disposed before the test ends.
    tracker.track(client);
    expect(tracker.size).toBe(1);
    expect(client.getQueryData(["settled"])).toBe("settled");

    await tracker.dispose();

    expect(client.getQueryData(["settled"])).toBeUndefined();
    expect(tracker.size).toBe(0);
  });

  test("forgets the clients after disposal so that the next test starts empty", async () => {
    const tracker = new QueryClientTracker();
    const client = tracker.track(createFixtureClient());
    await tracker.dispose();
    await settleQuery(client);

    // A second disposal does not touch a client of an earlier test.
    await tracker.dispose();

    expect(client.getQueryData(["settled"])).toBe("settled");
  });
});
