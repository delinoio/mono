// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { describe, expect, test } from "@rstest/core";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import {
  refreshRunnerProfiles,
  runnerProfilesQueryKey,
} from "./runner-profiles.ts";

const ORG_A = "0193b000-0000-7000-8000-000000000001";
const ORG_B = "0193b000-0000-7000-8000-000000000002";
const transport = createRouterTransport(() => undefined);
const otherTransport = createRouterTransport(() => undefined);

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

/** Observes the all-pages list key like a mounted Profiles page. */
function observeList(
  queryClient: QueryClient,
  organizationId: string,
  read: (call: number, signal: AbortSignal) => Promise<string>,
  listTransport = transport,
) {
  let calls = 0;
  let aborted = false;
  const observer = new QueryObserver<string, Error>(queryClient, {
    queryKey: runnerProfilesQueryKey(organizationId, listTransport),
    queryFn: ({ signal }) => {
      signal.addEventListener("abort", () => {
        aborted = true;
      });
      return read((calls += 1), signal);
    },
  });
  // An observer keeps the query active, like a mounted list.
  observer.subscribe(() => undefined);
  return {
    observer,
    calls: () => calls,
    aborted: () => aborted,
  };
}

describe("refreshRunnerProfiles", () => {
  test("keeps an active list read of another organization", async () => {
    const queryClient = new QueryClient();
    const heldB = deferred<string>();
    const orgA = observeList(queryClient, ORG_A, () =>
      Promise.resolve("a-list"),
    );
    const orgB = observeList(queryClient, ORG_B, () => heldB.promise);
    await settle();
    expect(orgB.calls()).toBe(1);

    // A delayed profile write of organization A completes while B is loading.
    await refreshRunnerProfiles(queryClient, transport, ORG_A);
    await settle();
    expect(orgA.calls()).toBe(2);
    expect(orgB.calls()).toBe(1);
    expect(orgB.aborted()).toBe(false);

    heldB.resolve("b-list");
    await settle();
    expect(orgB.calls()).toBe(1);
    expect(orgB.aborted()).toBe(false);
    expect(orgB.observer.getCurrentResult().data).toBe("b-list");
    queryClient.clear();
  });

  test("keeps an active list read of the same organization on another transport", async () => {
    const queryClient = new QueryClient();
    const held = deferred<string>();
    const other = observeList(
      queryClient,
      ORG_A,
      () => held.promise,
      otherTransport,
    );
    await settle();
    await refreshRunnerProfiles(queryClient, transport, ORG_A);
    await settle();
    expect(other.calls()).toBe(1);
    expect(other.aborted()).toBe(false);
    held.resolve("list");
    await settle();
    expect(other.observer.getCurrentResult().data).toBe("list");
    queryClient.clear();
  });

  test("replaces a pre-write read of the affected organization", async () => {
    const queryClient = new QueryClient();
    const heldFirst = deferred<string>();
    const orgA = observeList(queryClient, ORG_A, (call) =>
      call === 1 ? heldFirst.promise : Promise.resolve("new-options"),
    );
    await settle();
    expect(orgA.calls()).toBe(1);

    // The write commits while the first list read is still pending.
    await refreshRunnerProfiles(queryClient, transport, ORG_A);
    await settle();
    expect(orgA.aborted()).toBe(true);
    expect(orgA.calls()).toBe(2);
    expect(orgA.observer.getCurrentResult().data).toBe("new-options");

    // The delayed response from before the write must not repopulate the cache.
    heldFirst.resolve("old-options");
    await settle();
    expect(orgA.observer.getCurrentResult().data).toBe("new-options");
    queryClient.clear();
  });

  test("refreshes the paged list that the setup checklist reads", async () => {
    const queryClient = new QueryClient();
    let calls = 0;
    const observer = new QueryObserver<string, Error>(queryClient, {
      queryKey: createConnectQueryKey({
        schema: RunnerProfileService.method.listRunnerProfiles,
        input: { organizationId: ORG_A, pageSize: 1 },
        cardinality: "finite",
        transport,
      }),
      queryFn: () => Promise.resolve(`read-${(calls += 1)}`),
    });
    observer.subscribe(() => undefined);
    await settle();
    expect(observer.getCurrentResult().data).toBe("read-1");

    await refreshRunnerProfiles(queryClient, transport, ORG_A);
    await settle();
    expect(observer.getCurrentResult().data).toBe("read-2");
    queryClient.clear();
  });
});
