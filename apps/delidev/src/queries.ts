// SPDX-License-Identifier: Apache-2.0
import {
  QueryClient,
  type QueryKey,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useCallback, useEffect, useRef } from "react";
import { call, CommandError, type CommandFailure, failureOf } from "./ipc.ts";
import type { Connection, ServiceData, ServiceInfo } from "./types.ts";

export function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        // The user starts another attempt. A silent one would use the rate
        // limit of the service.
        retry: false,
        staleTime: 60_000,
        // The Rust shell answers without a network connection from its cache.
        networkMode: "always",
      },
      mutations: { networkMode: "always" },
    },
  });
}

/** The state of a list or a detail that a screen shows. */
export interface ServiceView<T> {
  /** The last successful data, or `undefined` when there is none. */
  data: T | undefined;
  /** The time of `data`. */
  fetchedAtMs: number | null;
  /** The failure of the last request. `data` is older then. */
  failure: CommandFailure | null;
  loading: boolean;
  fetching: boolean;
  refresh: () => void;
}

export interface ServicePages<T> extends ServiceView<T[]> {
  /** Loads the next page, or is absent on the last one. */
  loadMore?: () => void;
  loadingMore: boolean;
}

const connectionsKey: QueryKey = ["connections"];

/** The key prefix of everything that the app read with a connection. */
export function serviceKey(connectionId: string): QueryKey {
  return ["service", connectionId];
}

export function useConnections() {
  return useQuery({
    queryKey: connectionsKey,
    queryFn: () => call<Connection[]>("connections_list"),
  });
}

export function useServices() {
  return useQuery({
    queryKey: ["services"],
    queryFn: () => call<ServiceInfo[]>("services_list"),
    staleTime: Number.POSITIVE_INFINITY,
  });
}

/** Reads the connections again after a change, and drops old service data. */
export function useConnectionsChanged() {
  const client = useQueryClient();
  return useCallback(
    async (connectionId?: string) => {
      if (connectionId) {
        client.removeQueries({ queryKey: serviceKey(connectionId) });
      }
      await client.invalidateQueries({ queryKey: connectionsKey });
      await client.invalidateQueries({ queryKey: ["notifications"] });
    },
    [client],
  );
}

/** Reads everything of a connection again, for example after a change. */
export function useServiceChanged(connectionId: string) {
  const client = useQueryClient();
  return useCallback(
    () => client.invalidateQueries({ queryKey: serviceKey(connectionId) }),
    [client, connectionId],
  );
}

/** Reads service data and rejects only when there is no data at all. */
export async function readService<T>(
  command: string,
  args: Record<string, unknown>,
): Promise<ServiceData<T> & { data: T }> {
  const result = await call<ServiceData<T>>(command, args);
  if (result.data === null) {
    throw new CommandError(result.failure ?? { code: "internal" });
  }
  return { ...result, data: result.data };
}

export function useServiceData<T>(
  connectionId: string,
  command: string,
  args: Record<string, unknown> = {},
  enabled = true,
): ServiceView<T> {
  const query = useQuery({
    queryKey: [...serviceKey(connectionId), command, args],
    queryFn: () => readService<T>(command, { connectionId, ...args }),
    enabled,
  });
  return {
    data: query.data?.data,
    fetchedAtMs: query.data?.fetchedAtMs ?? null,
    failure: query.error
      ? failureOf(query.error)
      : (query.data?.failure ?? null),
    loading: query.isLoading,
    fetching: query.isFetching,
    refresh: () => void query.refetch(),
  };
}

/** How a command names its pages. */
export interface Paging<P, T> {
  /** The argument that selects a page. */
  argument: "cursor" | "page" | "pageToken";
  items: (page: P) => T[];
  next: (page: P) => string | number | null;
}

export function useServicePages<P, T>(
  connectionId: string,
  command: string,
  args: Record<string, unknown>,
  paging: Paging<P, T>,
  enabled = true,
): ServicePages<T> {
  const query = useInfiniteQuery({
    queryKey: [...serviceKey(connectionId), command, "pages", args],
    queryFn: ({ pageParam }) =>
      readService<P>(command, {
        connectionId,
        ...args,
        ...(pageParam === null ? {} : { [paging.argument]: pageParam }),
      }),
    initialPageParam: null as string | number | null,
    getNextPageParam: (last) => paging.next(last.data),
    enabled,
  });
  const pages = query.data?.pages;
  const failed = pages?.find((page) => page.failure !== null);
  return {
    data: pages?.flatMap((page) => paging.items(page.data)),
    fetchedAtMs: (failed ?? pages?.[0])?.fetchedAtMs ?? null,
    failure: query.error ? failureOf(query.error) : (failed?.failure ?? null),
    loading: query.isLoading,
    fetching: query.isFetching,
    refresh: () => void query.refetch(),
    loadMore: query.hasNextPage ? () => void query.fetchNextPage() : undefined,
    loadingMore: query.isFetchingNextPage,
  };
}

/** `Page<T>` of the Cloudflare and PostHog commands. */
export function numberedPages<T>(): Paging<
  { items: T[]; nextPage: number | null },
  T
> {
  return {
    argument: "page",
    items: (page) => page.items,
    next: (page) => page.nextPage,
  };
}

/**
 * Loads further pages until the item of the route is there. A link can name an
 * item of a later page. Returns `true` while the item can still appear.
 */
export function usePageSearch(
  view: ServicePages<unknown>,
  missing: boolean,
): boolean {
  const { loadMore, fetching, failure } = view;
  const searching = missing && loadMore !== undefined && failure === null;
  useEffect(() => {
    if (searching && !fetching) loadMore?.();
  });
  return view.loading || searching;
}

/**
 * Forgets the service data of a credential that a sync replaced, as the Rust
 * shell does. The data can belong to another account.
 */
export function useCredentialChanges(connections: Connection[] | undefined) {
  const client = useQueryClient();
  const previous = useRef(new Map<string, string | null>());
  useEffect(() => {
    if (!connections) return;
    for (const { id, credentialRevision } of connections) {
      const old = previous.current.get(id);
      if (old !== undefined && old !== credentialRevision) {
        void client.resetQueries({ queryKey: serviceKey(id) });
      }
    }
    previous.current = new Map(
      connections.map(({ id, credentialRevision }) => [id, credentialRevision]),
    );
  }, [client, connections]);
}
