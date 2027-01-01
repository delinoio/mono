// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary, DescService } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { QueryClient, type Query, type QueryKey } from "@tanstack/react-query";

/** How long a cached read stays fresh in a product. */
export const QUERY_STALE_TIME_MS = 10_000;

/** The settled failure state that a query refetch or data write can clear. */
export type QueryFailure = Pick<
  Query["state"],
  | "status"
  | "error"
  | "errorUpdatedAt"
  | "errorUpdateCount"
  | "fetchFailureCount"
  | "fetchFailureReason"
  | "fetchMeta"
>;

/** Captures the error fields needed to restore a settled query failure. */
export function captureQueryFailure(query: {
  state: QueryFailure;
}): QueryFailure {
  const { state } = query;
  return {
    status: state.status,
    error: state.error,
    errorUpdatedAt: state.errorUpdatedAt,
    errorUpdateCount: state.errorUpdateCount,
    fetchFailureCount: state.fetchFailureCount,
    fetchFailureReason: state.fetchFailureReason,
    fetchMeta: state.fetchMeta,
  };
}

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

async function invalidateKey(
  queryClient: QueryClient,
  queryKey: QueryKey,
): Promise<void> {
  await queryClient.cancelQueries({
    queryKey,
    fetchStatus: "fetching",
    predicate: (query) => query.state.data === undefined,
  });
  await queryClient.invalidateQueries({ queryKey });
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
    services.map((schema) =>
      invalidateKey(
        queryClient,
        createConnectQueryKey({ schema, cardinality: undefined }),
      ),
    ),
  );
}

/**
 * Invalidates every cached query of the given methods with the same pending
 * first-read handling as invalidateServices. Use this instead of
 * invalidateServices when a write changes one list of a service and the other
 * lists of that service are unrelated.
 */
export async function invalidateMethods(
  queryClient: QueryClient,
  ...methods: DescMethodUnary[]
): Promise<void> {
  await Promise.all(
    methods.map((schema) =>
      invalidateKey(
        queryClient,
        createConnectQueryKey({ schema, cardinality: undefined }),
      ),
    ),
  );
}
