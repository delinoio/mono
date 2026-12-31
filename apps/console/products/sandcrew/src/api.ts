// SPDX-License-Identifier: Apache-2.0
import type {
  DescMessage,
  DescMethodUnary,
  DescService,
  MessageInitShape,
  MessageShape,
} from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import {
  QueryClient,
  type QueryKey,
  useQuery,
  type UseQueryResult,
} from "@tanstack/react-query";

export { createQueryClient } from "../../../src/shared/query-client.ts";
export { createApiTransport } from "../../../src/shared/transport.ts";
export { uuidV7 } from "../../../src/shared/uuid.ts";

/** The largest page that the control plane returns. */
export const MAX_PAGE_SIZE = 200;

/** The page size of the session list. */
export const SESSION_PAGE_SIZE = 50;

/**
 * Invalidates every cached query of the given services. A query that is
 * loading its first result is restarted: Query reuses a fetch that has no data
 * yet, so the plain invalidation would keep a read that began before the
 * change that prompted it, and that read can lack the change.
 */
export async function invalidateServices(
  queryClient: QueryClient,
  ...services: DescService[]
): Promise<void> {
  const queryKeys = services.map((schema) =>
    createConnectQueryKey({ schema, cardinality: undefined }),
  );
  await Promise.all(
    queryKeys.map((queryKey) =>
      queryClient.cancelQueries({
        queryKey,
        predicate: (query) =>
          query.state.data === undefined &&
          query.state.fetchStatus === "fetching",
      }),
    ),
  );
  await Promise.all(
    queryKeys.map((queryKey) => queryClient.invalidateQueries({ queryKey })),
  );
}

/** A page of a list response: its items and the continuation token. */
export interface Page<T> {
  items: readonly T[];
  nextPageToken: string;
}

/** The query key of a complete list. Service invalidation also matches it. */
export function allPagesKey<I extends DescMessage, O extends DescMessage>(
  method: DescMethodUnary<I, O>,
  input: MessageInitShape<I>,
  transport: Transport,
): QueryKey {
  return [
    ...createConnectQueryKey({
      schema: method,
      input,
      transport,
      cardinality: "finite",
    }),
    "all-pages",
  ] as unknown as QueryKey;
}

/**
 * Loads every page of a small list (credentials, secrets, profiles,
 * organizations, push subscriptions) into one query with the largest page
 * size, following each continuation token.
 */
export function useAllPages<I extends DescMessage, O extends DescMessage, T>(
  method: DescMethodUnary<I, O>,
  input: MessageInitShape<I>,
  page: (response: MessageShape<O>) => Page<T>,
  options: { enabled?: boolean } = {},
): UseQueryResult<T[]> {
  const transport = useTransport();
  return useQuery({
    queryKey: allPagesKey(method, input, transport),
    enabled: options.enabled ?? true,
    queryFn: async ({ signal }) => {
      const items: T[] = [];
      let pageToken = "";
      // A server that returns the same token again would loop forever, and
      // the rows read so far are only part of the list. Only an empty token
      // completes the list, so a repeated token fails the query instead.
      const seen = new Set<string>();
      for (;;) {
        const response = await callUnaryMethod(
          transport,
          method,
          {
            ...input,
            pageSize: MAX_PAGE_SIZE,
            pageToken,
          } as MessageInitShape<I>,
          { signal },
        );
        const { items: pageItems, nextPageToken } = page(response);
        items.push(...pageItems);
        if (nextPageToken === "") return items;
        if (seen.has(nextPageToken)) {
          throw new ConnectError(
            "the list continuation token repeated",
            Code.Internal,
          );
        }
        seen.add(nextPageToken);
        pageToken = nextPageToken;
      }
    },
  });
}
