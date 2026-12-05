// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { describe, expect, test } from "@rstest/core";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { InfiniteQueryObserver, QueryClient } from "@tanstack/react-query";
import { refreshWorkSource } from "./api.ts";

const ORG_A = "0193b000-0000-7000-8000-000000000001";
const ORG_B = "0193b000-0000-7000-8000-000000000002";
const transport = createRouterTransport(() => undefined);
const method = GitHubService.method.listGitHubInstallations;

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((finish) => {
    resolve = finish;
  });
  return { promise, resolve };
}

function listKey(organizationId: string) {
  return createConnectQueryKey({
    schema: method,
    input: { organizationId, pageSize: 1 },
    transport,
    cardinality: "infinite",
  });
}

function setup() {
  const queryClient = new QueryClient();
  const reads = { a: 0, b: 0 };
  const heldNextPage = deferred<void>();
  let nextPageSignal: AbortSignal | undefined;
  const observe = (
    organizationId: string,
    onRead: (page: number, signal: AbortSignal) => Promise<void> | void,
  ) => {
    const observer = new InfiniteQueryObserver<string[], Error>(queryClient, {
      queryKey: listKey(organizationId),
      queryFn: async ({ pageParam, signal }) => {
        const index = pageParam as number;
        await onRead(index, signal);
        return [`${organizationId}-page-${index}`];
      },
      initialPageParam: 0,
      getNextPageParam: (_last, pages) =>
        pages.length < 2 ? pages.length : undefined,
    });
    // An observer keeps the query active, like a mounted installations list.
    observer.subscribe(() => undefined);
    return observer;
  };
  const a = observe(ORG_A, () => {
    reads.a += 1;
  });
  const b = observe(ORG_B, async (page, signal) => {
    reads.b += 1;
    if (page === 1) {
      nextPageSignal = signal;
      await heldNextPage.promise;
    }
  });
  return {
    queryClient,
    reads,
    a,
    b,
    heldNextPage,
    nextPageSignal: () => nextPageSignal,
  };
}

async function settle(ms = 20) {
  await new Promise((resolve) => setTimeout(resolve, ms));
}

describe("refreshWorkSource", () => {
  test("keeps a pending next page of another organization and refreshes the submitting organization", async () => {
    const fixture = setup();
    await settle();
    expect(fixture.reads).toEqual({ a: 1, b: 1 });
    // The user loads page 2 of organization B.
    void fixture.b.fetchNextPage();
    await settle();
    expect(fixture.reads.b).toBe(2);

    // A delayed setup completion for organization A arrives meanwhile.
    await refreshWorkSource(fixture.queryClient, method, ORG_A);
    expect(fixture.reads.a).toBe(2);
    expect(fixture.nextPageSignal()?.aborted).toBe(false);

    fixture.heldNextPage.resolve();
    await settle();
    expect(fixture.reads.b).toBe(2);
    expect(fixture.b.getCurrentResult().data?.pages).toEqual([
      [`${ORG_B}-page-0`],
      [`${ORG_B}-page-1`],
    ]);
    fixture.queryClient.clear();
  });

  test("invalidates the whole service when no organization is given", async () => {
    const fixture = setup();
    await settle();
    await refreshWorkSource(fixture.queryClient, method, undefined);
    expect(fixture.reads).toEqual({ a: 2, b: 2 });
    fixture.queryClient.clear();
  });
});
