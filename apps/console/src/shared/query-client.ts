// SPDX-License-Identifier: Apache-2.0
import type { DescService } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient } from "@tanstack/react-query";

/** How long a cached read stays fresh in a product. */
export const QUERY_STALE_TIME_MS = 10_000;

/**
 * The React Query client: retries only transient read failures. Only a mock
 * build's e2e fixtures pass another `staleTimeMs`, to keep cache age out of
 * request-count assertions; the console always uses the default.
 */
export function createQueryClient(
  staleTimeMs: number = QUERY_STALE_TIME_MS,
): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: staleTimeMs,
        retry: (failures, error) =>
          failures < 2 &&
          error instanceof ConnectError &&
          error.code === Code.Unavailable,
      },
      mutations: { retry: false },
    },
  });
}

/**
 * Invalidates every cached query of the given services. It first cancels the
 * reads that are still pending with no cached data: invalidation reuses such a
 * fetch, so a first read that started before the write could return the state
 * from before it and cache that state as current. The invalidation then starts
 * a new read for each active query. Reads that already hold data are untouched
 * here because invalidation already cancels and restarts them.
 */
export async function invalidateServices(
  queryClient: QueryClient,
  ...services: DescService[]
): Promise<void> {
  await Promise.all(
    services.map(async (schema) => {
      const queryKey = createConnectQueryKey({
        schema,
        cardinality: undefined,
      });
      await queryClient.cancelQueries({
        queryKey,
        fetchStatus: "fetching",
        predicate: (query) => query.state.data === undefined,
      });
      await queryClient.invalidateQueries({ queryKey });
    }),
  );
}
