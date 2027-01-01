// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { describe, expect, rs, test } from "@rstest/core";
import {
  RequestEndReason,
  RequestState,
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type DevSession,
  DevSessionSchema,
  DevSessionService,
  type ListDevSessionsResponse,
  ListDevSessionsResponseSchema,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  InfiniteQueryObserver,
  QueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import {
  cachedDevSessionEnded,
  canceledDevSession,
  deletedRunnerDevSession,
  endCachedDevSession,
  syncListedDevSessions,
  updateCachedDevSession,
} from "./dev-session-cache.ts";

const ORG = "0193b000-0000-7000-8000-000000000001";
const OTHER_ORG = "0193b000-0000-7000-8000-000000000002";
const transport = createRouterTransport(() => undefined);

function session(id: string, state = RequestState.RUNNING) {
  return create(DevSessionSchema, { devSessionId: id, state });
}

function page(...sessions: DevSession[]) {
  return create(ListDevSessionsResponseSchema, { devSessions: sessions });
}

function seed(
  queryClient: QueryClient,
  organizationId: string,
  input: { includeEnded: boolean; ownedByCaller?: boolean },
  ...pages: ListDevSessionsResponse[]
) {
  const queryKey = createConnectQueryKey({
    schema: DevSessionService.method.listDevSessions,
    input: {
      organizationId,
      includeEnded: input.includeEnded,
      owner:
        input.ownedByCaller === true
          ? { case: "ownedByCaller", value: true }
          : { case: undefined },
    },
    transport,
    cardinality: "infinite",
  });
  queryClient.setQueryData<InfiniteData<ListDevSessionsResponse>>(queryKey, {
    pages,
    pageParams: pages.map(() => ""),
  });
  return queryKey;
}

function read(queryClient: QueryClient, queryKey: readonly unknown[]) {
  return queryClient
    .getQueryData<InfiniteData<ListDevSessionsResponse>>(queryKey)
    ?.pages.flatMap((p) => p.devSessions)
    .map((s) => [s.devSessionId, s.state, s.endReason]);
}

describe("dev session cache after a work mutation", () => {
  const ended = {
    devSessionId: "a",
    state: RequestState.CANCELED,
    endReason: RequestEndReason.CANCELED_BY_USER,
    endedAt: timestampFromMs(1_000),
  };

  test("drops the session from lists without ended work and marks it in lists with ended work", async () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b")),
      page(session("c")),
    );
    const mine = seed(
      queryClient,
      ORG,
      { includeEnded: false, ownedByCaller: true },
      page(session("a")),
    );
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("b"), session("a")),
    );
    const historyMine = seed(
      queryClient,
      ORG,
      { includeEnded: true, ownedByCaller: true },
      page(session("a")),
    );
    const otherOrganization = seed(
      queryClient,
      OTHER_ORG,
      { includeEnded: true },
      page(session("a")),
    );

    await endCachedDevSession(queryClient, transport, ORG, ended);

    expect(read(queryClient, active)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ["c", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, mine)).toEqual([]);
    expect(read(queryClient, history)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ["a", RequestState.CANCELED, RequestEndReason.CANCELED_BY_USER],
    ]);
    expect(read(queryClient, historyMine)).toEqual([
      ["a", RequestState.CANCELED, RequestEndReason.CANCELED_BY_USER],
    ]);
    expect(read(queryClient, otherOrganization)).toEqual([
      ["a", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("keeps a session that already ended and lists without the session", async () => {
    const queryClient = new QueryClient();
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a", RequestState.EXPIRED), session("b")),
    );
    const untouched = page(session("b"));
    const unrelated = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      untouched,
    );
    const before = queryClient.getQueryData(unrelated);

    await endCachedDevSession(queryClient, transport, ORG, ended);

    expect(read(queryClient, history)).toEqual([
      ["a", RequestState.EXPIRED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(queryClient.getQueryData(unrelated)).toBe(before);
  });

  test("changes nothing when the mutation ended no dev session", async () => {
    const queryClient = new QueryClient();
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a")),
    );
    const before = queryClient.getQueryData(history);

    await endCachedDevSession(queryClient, transport, ORG, undefined);

    expect(queryClient.getQueryData(history)).toBe(before);
  });
});

describe("dev session cache after a pause or resume response", () => {
  const pausedAt = timestampFromMs(2_000);

  function paused(id: string) {
    return create(DevSessionSchema, {
      devSessionId: id,
      state: RequestState.PAUSED,
      pausedAt,
    });
  }

  async function recordPagesRead(
    queryClient: QueryClient,
    queryKey: readonly unknown[],
    pages: readonly (readonly DevSession[])[],
  ) {
    await queryClient.fetchInfiniteQuery({
      queryKey,
      queryFn: async (context) => {
        const requestStartedAt = Date.now();
        const index =
          context.pageParam === "" ? 0 : Number(context.pageParam) - 1;
        return syncListedDevSessions(
          queryClient,
          transport,
          ORG,
          context.queryKey,
          page(...(pages[index] ?? [])),
          requestStartedAt,
        );
      },
      initialPageParam: "",
      getNextPageParam: (
        _last: ListDevSessionsResponse,
        _all: ListDevSessionsResponse[],
        lastParam: unknown,
      ) => {
        const index = lastParam === "" ? 0 : Number(lastParam) - 1;
        return index + 1 < pages.length ? String(index + 2) : undefined;
      },
      staleTime: 0,
    });
  }

  async function recordRead(
    queryClient: QueryClient,
    queryKey: readonly unknown[],
    ...sessions: DevSession[]
  ) {
    await recordPagesRead(queryClient, queryKey, [sessions]);
  }

  test("keeps a completed pause and its time while the list refresh fails", async () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(paused("a"), session("b")),
    );
    const actionStartedAt = Date.now() - 1;
    await recordRead(queryClient, active, paused("a"), session("b"));
    await failRefresh(queryClient, active, Code.Internal);
    const before = listState(queryClient, active);

    await updateCachedDevSession(
      queryClient,
      transport,
      ORG,
      session("a", RequestState.PAUSING),
      actionStartedAt,
    );

    const after = listState(queryClient, active);
    expect(after.status).toBe("error");
    expect(after.error).toBe(before.error);
    expect(after.data).toBe(before.data);
    expect(after.dataUpdatedAt).toBe(before.dataUpdatedAt);
    const cached =
      queryClient.getQueryData<InfiniteData<ListDevSessionsResponse>>(active)
        ?.pages[0]?.devSessions[0];
    expect(cached?.state).toBe(RequestState.PAUSED);
    expect(cached?.pausedAt).toEqual(pausedAt);
  });

  test("keeps a completed resume while the list refresh fails", async () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b", RequestState.RUNNING)),
    );
    const actionStartedAt = Date.now() - 1;
    await recordRead(queryClient, active, session("a"), session("b"));
    await failRefresh(queryClient, active, Code.Internal);
    const before = listState(queryClient, active);

    for (const state of [RequestState.RESUME_QUEUED, RequestState.RESUMING]) {
      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", state),
        actionStartedAt,
      );
    }

    const after = listState(queryClient, active);
    expect(after.status).toBe("error");
    expect(after.error).toBe(before.error);
    expect(after.data).toBe(before.data);
    expect(after.dataUpdatedAt).toBe(before.dataUpdatedAt);
    expect(read(queryClient, active)).toEqual([
      ["a", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("keeps a cached state that already passed the response state", async () => {
    for (const [cachedState, updatedState] of [
      [RequestState.PAUSED, RequestState.PAUSING],
      [RequestState.RESUME_QUEUED, RequestState.PAUSING],
      [RequestState.RESUMING, RequestState.PAUSING],
      [RequestState.RESUME_QUEUED, RequestState.PAUSED],
      [RequestState.RESUMING, RequestState.PAUSED],
      [RequestState.RESUMING, RequestState.RESUME_QUEUED],
      [RequestState.RUNNING, RequestState.RESUME_QUEUED],
      [RequestState.RUNNING, RequestState.RESUMING],
    ]) {
      const queryClient = new QueryClient();
      const active = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a", cachedState)),
      );
      const actionStartedAt = Date.now() - 1;
      await recordRead(queryClient, active, session("a", cachedState));

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", updatedState),
        actionStartedAt,
      );

      expect(read(queryClient, active)).toEqual([
        ["a", cachedState, RequestEndReason.UNSPECIFIED],
      ]);
    }
  });

  test("applies a response that moves past the cached state", async () => {
    for (const [cachedState, updatedState] of [
      [RequestState.RUNNING, RequestState.PAUSING],
      [RequestState.PAUSING, RequestState.PAUSED],
      [RequestState.PAUSED, RequestState.RESUME_QUEUED],
      [RequestState.RESUME_QUEUED, RequestState.RESUMING],
      [RequestState.RESUMING, RequestState.RUNNING],
    ]) {
      const queryClient = new QueryClient();
      const active = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a", cachedState)),
      );
      await recordRead(queryClient, active, session("a", cachedState));
      const actionStartedAt = Date.now();

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", updatedState),
        actionStartedAt,
      );

      expect(read(queryClient, active)).toEqual([
        ["a", updatedState, RequestEndReason.UNSPECIFIED],
      ]);
    }
  });

  test("applies a fresh response over a cached state from an earlier transition cycle", async () => {
    for (const [cachedState, updatedState] of [
      [RequestState.RUNNING, RequestState.RESUME_QUEUED],
      [RequestState.RUNNING, RequestState.RESUMING],
      [RequestState.PAUSED, RequestState.PAUSING],
      [RequestState.RESUME_QUEUED, RequestState.PAUSING],
      [RequestState.RESUMING, RequestState.PAUSING],
      [RequestState.RESUME_QUEUED, RequestState.PAUSED],
      [RequestState.RESUMING, RequestState.PAUSED],
      [RequestState.RESUMING, RequestState.RESUME_QUEUED],
    ]) {
      const queryClient = new QueryClient();
      const active = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a", cachedState)),
      );
      await recordRead(queryClient, active, session("a", cachedState));
      const actionStartedAt = Date.now();

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", updatedState),
        actionStartedAt,
      );

      expect(read(queryClient, active)).toEqual([
        ["a", updatedState, RequestEndReason.UNSPECIFIED],
      ]);
    }
  });

  test("applies a resume response to a stale filter that still shows Running", async () => {
    const queryClient = new QueryClient();
    const everyone = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b", RequestState.PAUSED)),
    );
    const mine = seed(
      queryClient,
      ORG,
      { includeEnded: false, ownedByCaller: true },
      page(session("a", RequestState.PAUSED)),
    );
    await recordRead(
      queryClient,
      everyone,
      session("a"),
      session("b", RequestState.PAUSED),
    );
    await recordRead(queryClient, mine, session("a", RequestState.PAUSED));
    const actionStartedAt = Date.now();

    await updateCachedDevSession(
      queryClient,
      transport,
      ORG,
      session("a", RequestState.RESUME_QUEUED),
      actionStartedAt,
    );

    expect(read(queryClient, everyone)).toEqual([
      ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.PAUSED, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, mine)).toEqual([
      ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("keeps a fresh resume response after another session ends in cached lists", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    try {
      rs.setSystemTime(1_000);
      const queryClient = new QueryClient();
      const everyone = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a"), session("b")),
      );
      const mine = seed(
        queryClient,
        ORG,
        { includeEnded: false, ownedByCaller: true },
        page(session("a", RequestState.PAUSED), session("b")),
      );
      await recordRead(queryClient, everyone, session("a"), session("b"));
      await recordRead(
        queryClient,
        mine,
        session("a", RequestState.PAUSED),
        session("b"),
      );
      const actionStartedAt = Date.now();
      rs.setSystemTime(2_000);

      await endCachedDevSession(queryClient, transport, ORG, {
        devSessionId: "b",
        state: RequestState.CANCELED,
        endReason: RequestEndReason.CANCELED_BY_USER,
        endedAt: timestampFromMs(1_500),
      });
      expect(queryClient.getQueryState(everyone)?.dataUpdatedAt).toBe(2_000);

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", RequestState.RESUME_QUEUED),
        actionStartedAt,
      );

      expect(read(queryClient, everyone)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
      expect(read(queryClient, mine)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
    } finally {
      rs.useRealTimers();
    }
  });

  test("ignores freshness from a canceled multi-page refetch", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    try {
      rs.setSystemTime(1_000);
      const queryClient = new QueryClient();
      const everyone = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a")),
        page(session("c")),
      );
      const mine = seed(
        queryClient,
        ORG,
        { includeEnded: false, ownedByCaller: true },
        page(session("a", RequestState.PAUSED)),
      );
      await recordPagesRead(queryClient, everyone, [
        [session("a")],
        [session("c")],
      ]);
      await recordRead(queryClient, mine, session("a", RequestState.PAUSED));
      const actionStartedAt = Date.now();
      rs.setSystemTime(2_000);

      let releaseSecondPage!: () => void;
      const secondPageGate = new Promise<void>((resolve) => {
        releaseSecondPage = resolve;
      });
      let signalSecondPage!: () => void;
      const secondPageStarted = new Promise<void>((resolve) => {
        signalSecondPage = resolve;
      });
      let pageCalls = 0;
      const refetch = queryClient
        .fetchInfiniteQuery({
          queryKey: everyone,
          queryFn: async (context) => {
            const requestStartedAt = Date.now();
            pageCalls++;
            if (pageCalls === 1) {
              return syncListedDevSessions(
                queryClient,
                transport,
                ORG,
                context.queryKey,
                page(session("a", RequestState.RESUMING)),
                requestStartedAt,
              );
            }
            signalSecondPage();
            await secondPageGate;
            return syncListedDevSessions(
              queryClient,
              transport,
              ORG,
              context.queryKey,
              page(session("c")),
              requestStartedAt,
            );
          },
          initialPageParam: "",
          getNextPageParam: (
            _last: ListDevSessionsResponse,
            _all: ListDevSessionsResponse[],
            lastParam: unknown,
          ) => (lastParam === "" ? "2" : undefined),
          staleTime: 0,
          retry: false,
        })
        .catch(() => undefined);

      await secondPageStarted;
      expect(pageCalls).toBe(2);

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", RequestState.RESUME_QUEUED),
        actionStartedAt,
      );

      expect(read(queryClient, everyone)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
        ["c", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ]);

      releaseSecondPage();
      await refetch;
    } finally {
      rs.useRealTimers();
    }
  });

  test("keeps retained page freshness when a continuation fetch loads", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    try {
      rs.setSystemTime(1_000);
      const queryClient = new QueryClient();
      const everyone = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a")),
      );
      const mine = seed(
        queryClient,
        ORG,
        { includeEnded: false, ownedByCaller: true },
        page(session("a", RequestState.PAUSED)),
      );
      await recordRead(queryClient, everyone, session("a"));
      await recordRead(queryClient, mine, session("a", RequestState.PAUSED));
      const actionStartedAt = Date.now();
      rs.setSystemTime(2_000);

      const observer = new InfiniteQueryObserver<
        ListDevSessionsResponse,
        Error
      >(queryClient, {
        queryKey: everyone,
        queryFn: async (context) => {
          const requestStartedAt = Date.now();
          const pageIndex =
            context.pageParam === "" ? 0 : Number(context.pageParam) - 1;
          const pages = [[session("a")], [session("c")]];
          return syncListedDevSessions(
            queryClient,
            transport,
            ORG,
            context.queryKey,
            page(...(pages[pageIndex] ?? [])),
            requestStartedAt,
          );
        },
        initialPageParam: "",
        getNextPageParam: (
          _last: ListDevSessionsResponse,
          _all: ListDevSessionsResponse[],
          lastParam: unknown,
        ) => (lastParam === "" ? "2" : undefined),
        staleTime: Infinity,
      });
      const unsubscribe = observer.subscribe(() => undefined);
      await observer.fetchNextPage();
      unsubscribe();

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", RequestState.RESUME_QUEUED),
        actionStartedAt,
      );

      expect(read(queryClient, everyone)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
        ["c", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ]);
      expect(read(queryClient, mine)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
    } finally {
      rs.useRealTimers();
    }
  });

  test("keeps each page observation time when a multi-page refetch spans an action", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    try {
      rs.setSystemTime(1_000);
      const queryClient = new QueryClient();
      const everyone = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a", RequestState.PAUSED)),
        page(session("c")),
      );
      const mine = seed(
        queryClient,
        ORG,
        { includeEnded: false, ownedByCaller: true },
        page(session("a", RequestState.PAUSED)),
      );
      await recordPagesRead(queryClient, everyone, [
        [session("a", RequestState.PAUSED)],
        [session("c")],
      ]);
      await recordRead(queryClient, mine, session("a", RequestState.PAUSED));

      rs.setSystemTime(2_000);
      let releaseSecondPage!: () => void;
      const secondPageGate = new Promise<void>((resolve) => {
        releaseSecondPage = resolve;
      });
      let signalSecondPage!: () => void;
      const secondPageStarted = new Promise<void>((resolve) => {
        signalSecondPage = resolve;
      });
      const refetch = queryClient
        .fetchInfiniteQuery({
          queryKey: everyone,
          queryFn: async (context) => {
            const requestStartedAt = Date.now();
            if (context.pageParam === "") {
              return syncListedDevSessions(
                queryClient,
                transport,
                ORG,
                context.queryKey,
                page(session("a", RequestState.RUNNING)),
                requestStartedAt,
              );
            }
            signalSecondPage();
            await secondPageGate;
            return syncListedDevSessions(
              queryClient,
              transport,
              ORG,
              context.queryKey,
              page(session("c")),
              requestStartedAt,
            );
          },
          initialPageParam: "",
          getNextPageParam: (
            _last: ListDevSessionsResponse,
            _all: ListDevSessionsResponse[],
            lastParam: unknown,
          ) => (lastParam === "" ? "2" : undefined),
          staleTime: 0,
          retry: false,
        })
        .catch(() => undefined);

      await secondPageStarted;
      rs.setSystemTime(3_000);
      const actionStartedAt = Date.now();
      rs.setSystemTime(4_000);
      releaseSecondPage();
      await refetch;

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", RequestState.RESUME_QUEUED),
        actionStartedAt,
      );

      expect(read(queryClient, everyone)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
        ["c", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ]);
      expect(read(queryClient, mine)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
    } finally {
      rs.useRealTimers();
    }
  });

  test("bounds a delayed list response by its request start", async () => {
    rs.useFakeTimers({ toFake: ["Date"] });
    try {
      rs.setSystemTime(1_000);
      const queryClient = new QueryClient();
      const everyone = seed(
        queryClient,
        ORG,
        { includeEnded: false },
        page(session("a", RequestState.PAUSED)),
      );
      const mine = seed(
        queryClient,
        ORG,
        { includeEnded: false, ownedByCaller: true },
        page(session("a", RequestState.PAUSED)),
      );
      await recordRead(
        queryClient,
        everyone,
        session("a", RequestState.PAUSED),
      );
      await recordRead(queryClient, mine, session("a", RequestState.PAUSED));

      rs.setSystemTime(2_000);
      let releaseResponse!: () => void;
      const responseGate = new Promise<void>((resolve) => {
        releaseResponse = resolve;
      });
      let signalRequestStarted!: () => void;
      const requestStarted = new Promise<void>((resolve) => {
        signalRequestStarted = resolve;
      });
      const delayed = queryClient
        .fetchInfiniteQuery({
          queryKey: everyone,
          queryFn: async (context) => {
            const requestStartedAt = Date.now();
            signalRequestStarted();
            await responseGate;
            return syncListedDevSessions(
              queryClient,
              transport,
              ORG,
              context.queryKey,
              page(session("a", RequestState.RUNNING)),
              requestStartedAt,
            );
          },
          initialPageParam: "",
          getNextPageParam: (
            _last: ListDevSessionsResponse,
            _all: ListDevSessionsResponse[],
            _lastParam: unknown,
          ) => undefined,
          staleTime: 0,
          retry: false,
        })
        .catch(() => undefined);

      await requestStarted;
      rs.setSystemTime(3_000);
      const actionStartedAt = Date.now();
      rs.setSystemTime(4_000);
      releaseResponse();
      await delayed;

      await updateCachedDevSession(
        queryClient,
        transport,
        ORG,
        session("a", RequestState.RESUME_QUEUED),
        actionStartedAt,
      );

      expect(read(queryClient, everyone)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
      expect(read(queryClient, mine)).toEqual([
        ["a", RequestState.RESUME_QUEUED, RequestEndReason.UNSPECIFIED],
      ]);
    } finally {
      rs.useRealTimers();
    }
  });
});

describe("dev session cache from list reads", () => {
  function listKey(input: { includeEnded: boolean; ownedByCaller?: boolean }) {
    return createConnectQueryKey({
      schema: DevSessionService.method.listDevSessions,
      input: {
        organizationId: ORG,
        includeEnded: input.includeEnded,
        owner:
          input.ownedByCaller === true
            ? { case: "ownedByCaller", value: true }
            : { case: undefined },
      },
      transport,
      cardinality: "infinite",
    });
  }

  test("applies ended sessions from a list page to every cached filter", () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b")),
    );
    const mine = seed(
      queryClient,
      ORG,
      { includeEnded: false, ownedByCaller: true },
      page(session("a")),
    );
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a"), session("b")),
    );
    const otherOrganization = seed(
      queryClient,
      OTHER_ORG,
      { includeEnded: true },
      page(session("a")),
    );
    const source = listKey({ includeEnded: true, ownedByCaller: true });
    const returned = syncListedDevSessions(
      queryClient,
      transport,
      ORG,
      source,
      page(session("a", RequestState.EXPIRED), session("b")),
      Date.now(),
    );

    expect(returned.devSessions.map((s) => [s.devSessionId, s.state])).toEqual([
      ["a", RequestState.EXPIRED],
      ["b", RequestState.RUNNING],
    ]);
    expect(read(queryClient, active)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, mine)).toEqual([]);
    expect(read(queryClient, history)).toEqual([
      ["a", RequestState.EXPIRED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, otherOrganization)).toEqual([
      ["a", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(cachedDevSessionEnded(queryClient, transport, ORG, "a")).toBe(true);
    expect(cachedDevSessionEnded(queryClient, transport, ORG, "b")).toBe(false);
  });

  test("keeps a session known ended terminal or omitted in a stale list page", () => {
    const queryClient = new QueryClient();
    seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a", RequestState.EXPIRED), session("b")),
    );
    const active = listKey({ includeEnded: false });
    const activePage = syncListedDevSessions(
      queryClient,
      transport,
      ORG,
      active,
      page(session("a"), session("b")),
      Date.now(),
    );
    expect(
      activePage.devSessions.map((s) => [s.devSessionId, s.state]),
    ).toEqual([["b", RequestState.RUNNING]]);

    const history = listKey({ includeEnded: true });
    const historyPage = syncListedDevSessions(
      queryClient,
      transport,
      ORG,
      history,
      page(session("a"), session("b")),
      Date.now(),
    );
    expect(
      historyPage.devSessions.map((s) => [s.devSessionId, s.state]),
    ).toEqual([
      ["a", RequestState.EXPIRED],
      ["b", RequestState.RUNNING],
    ]);
  });
});

/** Leaves the list in the error state of a failed refresh that kept its rows. */
async function failRefresh(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
  code: Code,
) {
  await queryClient
    .fetchInfiniteQuery({
      queryKey,
      queryFn: () => Promise.reject(new ConnectError("Fixture failure.", code)),
      initialPageParam: "",
      staleTime: 0,
      retry: false,
    })
    .catch(() => undefined);
}

function listState(queryClient: QueryClient, queryKey: readonly unknown[]) {
  const state = queryClient.getQueryState(queryKey);
  return {
    status: state?.status,
    error: state?.error,
    dataUpdatedAt: state?.dataUpdatedAt,
    errorUpdatedAt: state?.errorUpdatedAt,
    data: state?.data,
  };
}

describe("dev session cache lists that hold no matching active row", () => {
  const ended = {
    devSessionId: "a",
    state: RequestState.CANCELED,
    endReason: RequestEndReason.CANCELED_BY_USER,
    endedAt: timestampFromMs(1_000),
  };

  test("keeps the data, error and timestamp of an unrelated filter while the matching filter changes", async () => {
    const queryClient = new QueryClient();
    const matching = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a"), session("b")),
    );
    const unrelated = seed(
      queryClient,
      ORG,
      { includeEnded: false, ownedByCaller: true },
      page(session("b")),
    );
    await failRefresh(queryClient, unrelated, Code.Unavailable);
    const before = listState(queryClient, unrelated);
    expect(before.status).toBe("error");
    expect(before.error).toBeInstanceOf(ConnectError);
    // The test clock must be able to tell a rewrite from a kept timestamp.
    await new Promise((resolve) => setTimeout(resolve, 5));

    await endCachedDevSession(queryClient, transport, ORG, ended);

    const after = listState(queryClient, unrelated);
    expect(after.status).toBe("error");
    expect(after.error).toBe(before.error);
    expect(after.dataUpdatedAt).toBe(before.dataUpdatedAt);
    expect(after.errorUpdatedAt).toBe(before.errorUpdatedAt);
    expect(after.data).toBe(before.data);
    expect(read(queryClient, matching)).toEqual([
      ["a", RequestState.CANCELED, RequestEndReason.CANCELED_BY_USER],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("keeps the data, error and timestamp of a filter whose matching row is already terminal", async () => {
    const queryClient = new QueryClient();
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a", RequestState.EXPIRED), session("b")),
    );
    await failRefresh(queryClient, history, Code.PermissionDenied);
    const before = listState(queryClient, history);
    expect(before.status).toBe("error");
    await new Promise((resolve) => setTimeout(resolve, 5));

    await endCachedDevSession(queryClient, transport, ORG, ended);

    const after = listState(queryClient, history);
    expect(after.status).toBe("error");
    expect(after.error).toBe(before.error);
    expect(after.dataUpdatedAt).toBe(before.dataUpdatedAt);
    expect(after.data).toBe(before.data);
    expect(read(queryClient, history)).toEqual([
      ["a", RequestState.EXPIRED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("leaves the error of an unrelated filter in place while a replacement read is held", async () => {
    const queryClient = new QueryClient();
    const unrelated = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("b")),
    );
    await failRefresh(queryClient, unrelated, Code.Unavailable);
    const before = listState(queryClient, unrelated);
    await new Promise((resolve) => setTimeout(resolve, 5));

    await endCachedDevSession(queryClient, transport, ORG, ended);
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const replacement = queryClient.fetchInfiniteQuery({
      queryKey: unrelated,
      queryFn: async () => {
        await gate;
        return page(session("b"), session("c"));
      },
      initialPageParam: "",
      staleTime: 0,
      retry: false,
    });

    const held = queryClient.getQueryState(unrelated);
    expect(held?.fetchStatus).toBe("fetching");
    expect(held?.status).toBe("error");
    expect(held?.error).toBe(before.error);
    expect(held?.dataUpdatedAt).toBe(before.dataUpdatedAt);
    expect(read(queryClient, unrelated)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);

    release();
    await replacement;
    const settled = queryClient.getQueryState(unrelated);
    expect(settled?.status).toBe("success");
    expect(settled?.error).toBeNull();
    expect(read(queryClient, unrelated)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
      ["c", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });
});

describe("dev session end of a work mutation response", () => {
  const endedAt = timestampFromMs(2_000);

  test("reads the terminal result of a canceled dev session request", () => {
    expect(
      canceledDevSession({
        requestId: "a",
        kind: WorkloadKind.DEV_SESSION,
        state: RequestState.CANCELED,
        endReason: RequestEndReason.CANCELED_BY_USER,
        endedAt,
      }),
    ).toEqual({
      devSessionId: "a",
      state: RequestState.CANCELED,
      endReason: RequestEndReason.CANCELED_BY_USER,
      endedAt,
    });
  });

  test("ignores a request that is not a terminal dev session request", () => {
    const request = {
      requestId: "a",
      kind: WorkloadKind.DEV_SESSION,
      state: RequestState.QUEUED,
      endReason: RequestEndReason.UNSPECIFIED,
    };
    expect(canceledDevSession(undefined)).toBeUndefined();
    expect(canceledDevSession(request)).toBeUndefined();
    expect(
      canceledDevSession({
        ...request,
        kind: WorkloadKind.GITHUB_JOB,
        state: RequestState.CANCELED,
      }),
    ).toBeUndefined();
  });

  test("reads the session end of a deleted dev session runner", () => {
    for (const state of [RunnerState.DELETING, RunnerState.DELETED]) {
      for (const endReason of [
        undefined,
        RunnerEndReason.UNSPECIFIED,
        RunnerEndReason.DELETED_BY_USER,
      ]) {
        expect(
          deletedRunnerDevSession({
            requestId: "a",
            kind: WorkloadKind.DEV_SESSION,
            state,
            endReason,
            endedAt,
          }),
        ).toEqual({
          devSessionId: "a",
          state: RequestState.ENDED,
          endReason: RequestEndReason.SESSION_DELETED,
          endedAt,
        });
      }
    }
  });

  test("ends the session without inventing SESSION_DELETED when the runner ended for another reason", () => {
    for (const state of [RunnerState.DELETING, RunnerState.DELETED]) {
      expect(
        deletedRunnerDevSession({
          requestId: "a",
          kind: WorkloadKind.DEV_SESSION,
          state,
          endReason: RunnerEndReason.SANDBOX_ENDED,
          endedAt,
        }),
      ).toEqual({
        devSessionId: "a",
        state: RequestState.ENDED,
        endReason: RequestEndReason.UNSPECIFIED,
        endedAt,
      });
    }
  });

  test("ends the session of a FAILED runner that the control plane returns for a runner that ended on its own", () => {
    for (const endReason of [
      RunnerEndReason.SANDBOX_ENDED,
      RunnerEndReason.UNSPECIFIED,
      undefined,
    ]) {
      expect(
        deletedRunnerDevSession({
          requestId: "a",
          kind: WorkloadKind.DEV_SESSION,
          state: RunnerState.FAILED,
          endReason,
          endedAt,
        }),
      ).toEqual({
        devSessionId: "a",
        state: RequestState.ENDED,
        endReason: RequestEndReason.UNSPECIFIED,
        endedAt,
      });
    }
  });

  test("ignores a runner that serves no dev session or is not deleted", () => {
    const runner = {
      requestId: "a",
      kind: WorkloadKind.DEV_SESSION,
      state: RunnerState.DELETED,
    };
    expect(deletedRunnerDevSession(undefined)).toBeUndefined();
    expect(
      deletedRunnerDevSession({ ...runner, state: RunnerState.BUSY }),
    ).toBeUndefined();
    expect(
      deletedRunnerDevSession({ ...runner, requestId: "" }),
    ).toBeUndefined();
    expect(
      deletedRunnerDevSession({ ...runner, kind: WorkloadKind.GITHUB_JOB }),
    ).toBeUndefined();
  });
});

describe("dev session of a runner that had already ended", () => {
  const endedAt = timestampFromMs(3_000);
  const TTL_EXPIRED = {
    state: RequestState.EXPIRED,
    endReason: RequestEndReason.SESSION_TTL_EXPIRED,
  };

  function ttlSession(id: string) {
    return create(DevSessionSchema, { devSessionId: id, ...TTL_EXPIRED });
  }

  function deletedRunner(
    state: RunnerState,
    endReason: RunnerEndReason | undefined,
  ) {
    return deletedRunnerDevSession({
      requestId: "a",
      kind: WorkloadKind.DEV_SESSION,
      state,
      endReason,
      endedAt,
    });
  }

  test("shows no active state and no SESSION_DELETED while the Dev Sessions read is held or failed, then the authoritative reason", async () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b")),
    );
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a"), session("b")),
    );

    // The Runners row was stale: the delete response reports DELETED with
    // SANDBOX_ENDED because the session had already ended on its own.
    await endCachedDevSession(
      queryClient,
      transport,
      ORG,
      deletedRunner(RunnerState.DELETED, RunnerEndReason.SANDBOX_ENDED),
    );

    expect(read(queryClient, active)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, history)).toEqual([
      ["a", RequestState.ENDED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);

    // A failed read keeps that result on screen.
    await failRefresh(queryClient, history, Code.Unavailable);
    expect(read(queryClient, history)?.[0]).toEqual([
      "a",
      RequestState.ENDED,
      RequestEndReason.UNSPECIFIED,
    ]);

    // The authoritative read replaces it with the reason of the API.
    await queryClient.fetchInfiniteQuery({
      queryKey: history,
      queryFn: async () => page(ttlSession("a"), session("b")),
      initialPageParam: "",
      staleTime: 0,
    });
    expect(read(queryClient, history)).toEqual([
      ["a", TTL_EXPIRED.state, RequestEndReason.SESSION_TTL_EXPIRED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
  });

  test("shows no active state and no Delete action for a FAILED runner while the Dev Sessions read is held or failed", async () => {
    const queryClient = new QueryClient();
    const active = seed(
      queryClient,
      ORG,
      { includeEnded: false },
      page(session("a"), session("b")),
    );
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(session("a"), session("b")),
    );

    await endCachedDevSession(
      queryClient,
      transport,
      ORG,
      deletedRunner(RunnerState.FAILED, RunnerEndReason.SANDBOX_ENDED),
    );

    expect(read(queryClient, active)).toEqual([
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    expect(read(queryClient, history)).toEqual([
      ["a", RequestState.ENDED, RequestEndReason.UNSPECIFIED],
      ["b", RequestState.RUNNING, RequestEndReason.UNSPECIFIED],
    ]);
    await failRefresh(queryClient, history, Code.Unavailable);
    expect(read(queryClient, history)?.[0]).toEqual([
      "a",
      RequestState.ENDED,
      RequestEndReason.UNSPECIFIED,
    ]);
  });

  test("keeps the TTL expiry of a session whose history the cache already holds", async () => {
    const queryClient = new QueryClient();
    const history = seed(
      queryClient,
      ORG,
      { includeEnded: true },
      page(ttlSession("a")),
    );
    const before = queryClient.getQueryData(history);

    await endCachedDevSession(
      queryClient,
      transport,
      ORG,
      deletedRunner(RunnerState.DELETED, RunnerEndReason.SANDBOX_ENDED),
    );

    expect(queryClient.getQueryData(history)).toBe(before);
    expect(read(queryClient, history)).toEqual([
      ["a", TTL_EXPIRED.state, RequestEndReason.SESSION_TTL_EXPIRED],
    ]);
  });

  test.each([RunnerState.DELETING, RunnerState.DELETED])(
    "marks the session of a user deletion that returns %s as SESSION_DELETED",
    async (state) => {
      const queryClient = new QueryClient();
      const history = seed(
        queryClient,
        ORG,
        { includeEnded: true },
        page(session("a")),
      );

      await endCachedDevSession(
        queryClient,
        transport,
        ORG,
        deletedRunner(state, RunnerEndReason.DELETED_BY_USER),
      );

      expect(read(queryClient, history)).toEqual([
        ["a", RequestState.ENDED, RequestEndReason.SESSION_DELETED],
      ]);
    },
  );
});
