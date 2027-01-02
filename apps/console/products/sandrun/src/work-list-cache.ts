// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { RequestState, RunnerState } from "@delino/sandrun-protos/v1/common_pb";
import type { DevSession } from "@delino/sandrun-protos/v1/dev_session_pb";
import {
  type ListRequestsResponse,
  type ListRunnersResponse,
  type Request,
  type Runner,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import { TERMINAL_REQUEST_STATES, TERMINAL_RUNNER_STATES } from "./format.ts";

/**
 * Applies a canceled request or the terminal result of a dev session to the
 * cached Requests lists of an organization, before the lists refetch, so the
 * row shows the new state and no Cancel action even when the replacement read
 * fails. A row that already ended stays as it is. Other rows, filters and
 * pages do not change, and a list that holds no matching row keeps its data,
 * error and timestamp.
 */
export async function updateCachedRequest(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  updated:
    | Request
    | Pick<DevSession, "devSessionId" | "state" | "endReason" | "endedAt">
    | undefined,
): Promise<void> {
  if (updated === undefined) return;
  const queryKey = createConnectQueryKey({
    schema: WorkService.method.listRequests,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  // A read that started before the mutation can finish with the old state
  // after the update below. Cancel it; invalidation restarts the active lists.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  const requestId =
    "devSessionId" in updated ? updated.devSessionId : updated.requestId;
  const match = (request: Request) =>
    request.requestId === requestId &&
    !TERMINAL_REQUEST_STATES.has(request.state);
  const apply = (request: Request) => {
    if (!match(request)) return request;
    if ("requestId" in updated) return updated;
    return {
      ...request,
      state: updated.state,
      endReason: updated.endReason,
      endedAt: updated.endedAt,
    };
  };
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    queryClient.setQueryData<InfiniteData<ListRequestsResponse>>(
      query.queryKey,
      // Returning `undefined` skips the write. A write with unchanged data
      // would still turn an error state into success and advance
      // `dataUpdatedAt` in a list that holds no matching row.
      (data) =>
        data?.pages.some((page) => page.requests.some(match))
          ? {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                requests: page.requests.map(apply),
              })),
            }
          : undefined,
    );
  }
}

/**
 * Applies a deleted runner or a deleted dev session to the cached
 * Runners lists of an organization, before the lists refetch, so the row shows
 * the deletion and no Delete action even when the replacement read fails. A
 * row that already ended stays as it is. Other rows, filters and pages do not
 * change, and a list that holds no matching row keeps its data, error and
 * timestamp.
 */
export async function updateCachedRunner(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  updated: Runner | DevSession | undefined,
): Promise<void> {
  if (updated === undefined) return;
  if ("devSessionId" in updated && updated.state !== RequestState.ENDED) return;
  const queryKey = createConnectQueryKey({
    schema: WorkService.method.listRunners,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  // See updateCachedRequest for the canceled reads and the skipped writes.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  const match = (runner: Runner) =>
    ("devSessionId" in updated && !updated.runnerId
      ? runner.requestId === updated.devSessionId
      : runner.runnerId === updated.runnerId) &&
    !TERMINAL_RUNNER_STATES.has(runner.state);
  const apply = (runner: Runner) => {
    if (!match(runner)) return runner;
    // Session deletion starts cleanup. Only the runner list can confirm
    // when cleanup finishes.
    return "devSessionId" in updated
      ? { ...runner, state: RunnerState.DELETING }
      : updated;
  };
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    queryClient.setQueryData<InfiniteData<ListRunnersResponse>>(
      query.queryKey,
      (data) =>
        data?.pages.some((page) => page.runners.some(match))
          ? {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                runners: page.runners.map(apply),
              })),
            }
          : undefined,
    );
  }
}
