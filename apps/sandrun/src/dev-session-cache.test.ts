// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { describe, expect, test } from "@rstest/core";
import {
  RequestEndReason,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionSchema,
  DevSessionService,
  type ListDevSessionsResponse,
  ListDevSessionsResponseSchema,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { QueryClient, type InfiniteData } from "@tanstack/react-query";
import {
  canceledDevSession,
  deletedRunnerDevSession,
  endCachedDevSession,
} from "./dev-session-cache.ts";

const ORG = "0193b000-0000-7000-8000-000000000001";
const OTHER_ORG = "0193b000-0000-7000-8000-000000000002";
const transport = createRouterTransport(() => undefined);

function session(id: string, state = RequestState.RUNNING) {
  return create(DevSessionSchema, { devSessionId: id, state });
}

function page(...sessions: ReturnType<typeof session>[]) {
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
      expect(
        deletedRunnerDevSession({
          requestId: "a",
          kind: WorkloadKind.DEV_SESSION,
          state,
          endedAt,
        }),
      ).toEqual({
        devSessionId: "a",
        state: RequestState.ENDED,
        endReason: RequestEndReason.SESSION_DELETED,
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
      deletedRunnerDevSession({ ...runner, kind: WorkloadKind.AGENT_SESSION }),
    ).toBeUndefined();
  });
});
