// SPDX-License-Identifier: Apache-2.0
import { createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { describe, expect, test } from "@rstest/core";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { InfiniteQueryObserver, QueryClient } from "@tanstack/react-query";
import {
  invalidateOrganizationDevSessions,
  refreshAuditEventsAfterWrite,
  refreshWorkSource,
} from "./api.ts";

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

describe("invalidateOrganizationDevSessions", () => {
  const devSessionMethod = DevSessionService.method.listDevSessions;
  const devSessionKey = (organizationId: string) =>
    createConnectQueryKey({
      schema: devSessionMethod,
      input: { organizationId },
      transport,
      cardinality: "infinite",
    });

  function observeDevSessions(
    queryClient: QueryClient,
    organizationId: string,
    read: (call: number) => Promise<string>,
  ) {
    let calls = 0;
    const observer = new InfiniteQueryObserver<string, Error>(queryClient, {
      queryKey: devSessionKey(organizationId),
      queryFn: () => read((calls += 1)),
      initialPageParam: 0,
      getNextPageParam: () => undefined,
    });
    // An observer keeps the query active, like a mounted Dev Sessions list.
    observer.subscribe(() => undefined);
    return { observer, calls: () => calls };
  }

  test("replaces a pending first read that carries the pre-rename name", async () => {
    const queryClient = new QueryClient();
    const heldFirst = deferred<string>();
    const orgA = observeDevSessions(queryClient, ORG_A, (call) =>
      call === 1 ? heldFirst.promise : Promise.resolve("new-name"),
    );
    const heldOther = deferred<string>();
    const orgB = observeDevSessions(
      queryClient,
      ORG_B,
      () => heldOther.promise,
    );
    await settle();
    expect(orgA.calls()).toBe(1);

    // The rename completes while the first Dev Sessions read is still pending.
    await invalidateOrganizationDevSessions(queryClient, ORG_A, transport);
    await settle();
    expect(orgA.calls()).toBe(2);
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["new-name"]);

    // The delayed response from before the rename must not repopulate the cache.
    heldFirst.resolve("old-name");
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["new-name"]);

    // The first read of another organization keeps its fetch.
    expect(orgB.calls()).toBe(1);
    expect(orgB.observer.getCurrentResult().fetchStatus).toBe("fetching");
    heldOther.resolve("other");
    await settle();
    expect(orgB.calls()).toBe(1);
    expect(orgB.observer.getCurrentResult().data?.pages).toEqual(["other"]);
    queryClient.clear();
  });

  test("refetches a cached list without cancelling it", async () => {
    const queryClient = new QueryClient();
    const orgA = observeDevSessions(queryClient, ORG_A, (call) =>
      Promise.resolve(`read-${call}`),
    );
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["read-1"]);
    await invalidateOrganizationDevSessions(queryClient, ORG_A, transport);
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["read-2"]);
    queryClient.clear();
  });
});

describe("refreshAuditEventsAfterWrite", () => {
  const auditKey = (organizationId: string) =>
    createConnectQueryKey({
      schema: AuditService.method.listAuditEvents,
      input: { organizationId },
      transport,
      cardinality: "infinite",
    });

  function observeAudit(
    queryClient: QueryClient,
    organizationId: string,
    read: (call: number) => Promise<string>,
  ) {
    let calls = 0;
    const observer = new InfiniteQueryObserver<string, Error>(queryClient, {
      queryKey: auditKey(organizationId),
      queryFn: () => read((calls += 1)),
      initialPageParam: 0,
      getNextPageParam: () => undefined,
    });
    // An observer keeps the query active, like a mounted Audit page.
    observer.subscribe(() => undefined);
    return { observer, calls: () => calls };
  }

  test("replaces a pending first read that predates the write", async () => {
    const queryClient = new QueryClient();
    const heldFirst = deferred<string>();
    const orgA = observeAudit(queryClient, ORG_A, (call) =>
      call === 1 ? heldFirst.promise : Promise.resolve("with-event"),
    );
    const heldOther = deferred<string>();
    const orgB = observeAudit(queryClient, ORG_B, () => heldOther.promise);
    await settle();
    expect(orgA.calls()).toBe(1);

    // The API key write completes while the first Audit read is pending.
    await refreshAuditEventsAfterWrite(queryClient, transport, ORG_A);
    await settle();
    expect(orgA.calls()).toBe(2);
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual([
      "with-event",
    ]);

    // The delayed response from before the write must not repopulate the cache.
    heldFirst.resolve("without-event");
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual([
      "with-event",
    ]);

    // The first read of another organization keeps its fetch.
    expect(orgB.calls()).toBe(1);
    expect(orgB.observer.getCurrentResult().fetchStatus).toBe("fetching");
    heldOther.resolve("other");
    await settle();
    expect(orgB.calls()).toBe(1);
    expect(orgB.observer.getCurrentResult().data?.pages).toEqual(["other"]);
    queryClient.clear();
  });

  test("refetches a cached Audit list without cancelling it", async () => {
    const queryClient = new QueryClient();
    const orgA = observeAudit(queryClient, ORG_A, (call) =>
      Promise.resolve(`read-${call}`),
    );
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["read-1"]);
    await refreshAuditEventsAfterWrite(queryClient, transport, ORG_A);
    await settle();
    expect(orgA.observer.getCurrentResult().data?.pages).toEqual(["read-2"]);
    queryClient.clear();
  });
});
