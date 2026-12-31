// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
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
