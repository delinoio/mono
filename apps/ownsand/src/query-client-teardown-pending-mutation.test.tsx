// SPDX-License-Identifier: Apache-2.0
// A mutation request that is still in flight at disposal settles afterwards.
// Its callbacks must not write into the client that the tracker has forgotten.
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  MutationCache,
  MutationObserver,
  QueryClient,
} from "@tanstack/react-query";
import { QueryClientTracker } from "./query-client-teardown.ts";

/**
 * A client whose mutation cache and mutation callbacks all write a query cache
 * entry, as a page's `onSuccess` does with `setQueryData`.
 */
function createWritingClient() {
  const calls: string[] = [];
  const write = (name: string) => {
    calls.push(name);
    client.setQueryData([name], name);
  };
  const client: QueryClient = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
    mutationCache: new MutationCache({
      onMutate: () => write("cache onMutate"),
      onSuccess: () => write("cache onSuccess"),
      onError: () => write("cache onError"),
      onSettled: () => write("cache onSettled"),
    }),
  });
  return { client, calls, write };
}

/**
 * Starts a held mutation as `useMutation` does, then detaches its observer as
 * an unmount does. The returned `done` settles with the request.
 */
function startHeldMutation(fixture: ReturnType<typeof createWritingClient>) {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const request = new Promise<string>((res, rej) => {
    resolve = () => res("saved");
    reject = rej;
  });
  const observer = new MutationObserver(fixture.client, {
    mutationFn: () => request,
    onMutate: () => fixture.write("onMutate"),
    onSuccess: () => fixture.write("onSuccess"),
    onError: () => fixture.write("onError"),
    onSettled: () => fixture.write("onSettled"),
  });
  const unsubscribe = observer.subscribe(() => {});
  const done = observer.mutate();
  unsubscribe();
  return { done, resolve, reject };
}

/** Lets the mutation reach its request, past both `onMutate` callbacks. */
async function reachRequest(calls: string[]) {
  while (!calls.includes("onMutate")) await Promise.resolve();
}

function expectEmpty(client: QueryClient) {
  expect(client.getQueryCache().getAll()).toHaveLength(0);
  expect(client.getMutationCache().getAll()).toHaveLength(0);
  expect(rs.getTimerCount()).toBe(0);
}

// Count the GC timers instead of waiting 300 seconds. Promises stay real.
beforeEach(() => {
  rs.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
});

afterEach(() => {
  rs.useRealTimers();
});

describe("QueryClientTracker with a pending mutation", () => {
  test("stays empty when the request succeeds after disposal", async () => {
    const tracker = new QueryClientTracker();
    const fixture = createWritingClient();
    tracker.track(fixture.client);
    const held = startHeldMutation(fixture);
    await reachRequest(fixture.calls);
    const before = [...fixture.calls];

    await tracker.dispose();
    held.resolve();
    await expect(held.done).resolves.toBe("saved");

    expect(fixture.calls).toEqual(before);
    expectEmpty(fixture.client);
  });

  test("stays empty when the request fails after disposal", async () => {
    const tracker = new QueryClientTracker();
    const fixture = createWritingClient();
    tracker.track(fixture.client);
    const held = startHeldMutation(fixture);
    await reachRequest(fixture.calls);
    const before = [...fixture.calls];

    await tracker.dispose();
    held.reject(new Error("offline"));
    await expect(held.done).rejects.toThrow("offline");

    expect(fixture.calls).toEqual(before);
    expectEmpty(fixture.client);
  });

  test("stays empty when the mutation has not called its own onMutate yet", async () => {
    const tracker = new QueryClientTracker();
    const fixture = createWritingClient();
    tracker.track(fixture.client);
    const held = startHeldMutation(fixture);
    // Only the cache callback has run: the mutation still awaits it.
    expect(fixture.calls).toEqual(["cache onMutate"]);

    await tracker.dispose();
    held.resolve();
    await expect(held.done).resolves.toBe("saved");

    expect(fixture.calls).toEqual(["cache onMutate"]);
    expectEmpty(fixture.client);
  });

  test("runs the callbacks of a mutation that settles before disposal", async () => {
    const tracker = new QueryClientTracker();
    const fixture = createWritingClient();
    tracker.track(fixture.client);
    const held = startHeldMutation(fixture);

    held.resolve();
    await held.done;

    expect(fixture.client.getQueryData(["onSuccess"])).toBe("onSuccess");
    expect(fixture.calls).toEqual([
      "cache onMutate",
      "onMutate",
      "cache onSuccess",
      "onSuccess",
      "cache onSettled",
      "onSettled",
    ]);
    expect(rs.getTimerCount()).toBeGreaterThan(0);

    await tracker.dispose();

    expectEmpty(fixture.client);
  });
});
