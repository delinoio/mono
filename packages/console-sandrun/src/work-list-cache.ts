// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import {
  type ListRunnersResponse,
  type Runner,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import type { InfiniteData, QueryClient } from "@tanstack/react-query";
import { TERMINAL_RUNNER_STATES } from "./format.ts";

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
  // A read that started before the mutation can finish with the old state
  // after the update below. Cancel it; invalidation restarts the active lists.
  await queryClient.cancelQueries({ queryKey, fetchStatus: "fetching" });
  const match = (runner: Runner) =>
    runner.runnerId === updated.runnerId &&
    !TERMINAL_RUNNER_STATES.has(runner.state);
  for (const query of queryClient.getQueryCache().findAll({ queryKey })) {
    queryClient.setQueryData<InfiniteData<ListRunnersResponse>>(
      query.queryKey,
      // Returning `undefined` skips the write. A write with unchanged data
      // would still turn an error state into success and advance
      // `dataUpdatedAt` in a list that holds no matching row.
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
