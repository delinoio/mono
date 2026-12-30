// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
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
 * Applies the request that a successful `CancelRequest` returned to the cached
 * Requests lists of an organization, before the lists refetch, so the row shows
 * the new state and no Cancel action even when the replacement read fails. A
 * row that already ended stays as it is. Other rows, filters and pages do not
 * change, and a list that holds no matching row keeps its data, error and
 * timestamp.
 */
export async function updateCachedRequest(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  updated: Request | undefined,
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
  const match = (request: Request) =>
    request.requestId === updated.requestId &&
    !TERMINAL_REQUEST_STATES.has(request.state);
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
                requests: page.requests.map((request) =>
                  match(request) ? updated : request,
                ),
              })),
            }
          : undefined,
    );
  }
}

/**
 * Applies the runner that a successful `DeleteRunner` returned to the cached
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
  updated: Runner | undefined,
): Promise<void> {
  if (updated === undefined) return;
  const queryKey = createConnectQueryKey({
    schema: WorkService.method.listRunners,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  // See updateCachedRequest for the canceled reads and the skipped writes.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  const match = (runner: Runner) =>
    runner.runnerId === updated.runnerId &&
    !TERMINAL_RUNNER_STATES.has(runner.state);
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    queryClient.setQueryData<InfiniteData<ListRunnersResponse>>(
      query.queryKey,
      (data) =>
        data?.pages.some((page) => page.runners.some(match))
          ? {
              ...data,
              pages: data.pages.map((page) => ({
                ...page,
                runners: page.runners.map((runner) =>
                  match(runner) ? updated : runner,
                ),
              })),
            }
          : undefined,
    );
  }
}
