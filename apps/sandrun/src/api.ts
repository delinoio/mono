// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary, DescService } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { createConnectTransport } from "@connectrpc/connect-web";
import {
  type AgentIntegration,
  AgentIntegrationService,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { QueryClient, useInfiniteQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";

/** Page size of the console's lists. */
export const PAGE_SIZE = 50;

/** The largest page that the control plane returns. */
export const MAX_PAGE_SIZE = 200;

const EMPTY_INTEGRATIONS: readonly AgentIntegration[] = [];

export const agentIntegrationListCycleError = new Error(
  "Repeated agent integration continuation token",
);

function repeatsIntegrationToken(
  token: string | undefined,
  pageParams: readonly unknown[],
): boolean {
  return !!token && pageParams.includes(token);
}

type AgentIntegrationPages = {
  pages: readonly { nextPageToken: string }[];
  pageParams: readonly unknown[];
};

function hasIntegrationTokenCycle(
  data: AgentIntegrationPages | undefined,
): boolean {
  return (
    data !== undefined &&
    repeatsIntegrationToken(data.pages.at(-1)?.nextPageToken, data.pageParams)
  );
}

// Keep the continuation error until the user retries or a mutation
// invalidates the query. Automatic refetch would restart at the first page.
function refetchUnlessContinuationFailed(query: {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
    data: AgentIntegrationPages | undefined;
  };
}): boolean {
  const { status, fetchMeta, data } = query.state;
  return (
    !hasIntegrationTokenCycle(data) &&
    (status !== "error" || fetchMeta?.fetchMore?.direction !== "forward")
  );
}

/** Loads all integration pages into one query per organization. */
export function useAgentIntegrations(organizationId: string) {
  const transport = useTransport();
  const listOptions = createInfiniteQueryOptions(
    AgentIntegrationService.method.listAgentIntegrations,
    { organizationId, pageSize: MAX_PAGE_SIZE, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (last, _pages, _lastPageParam, pageParams) =>
        repeatsIntegrationToken(last.nextPageToken, pageParams)
          ? undefined
          : last.nextPageToken || undefined,
    },
  );
  const {
    data,
    error,
    fetchNextPage,
    hasNextPage,
    isFetching,
    isFetchNextPageError,
    isPending,
    refetch,
  } = useInfiniteQuery({
    ...listOptions,
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
  });
  useEffect(() => {
    if (hasNextPage && !isFetching && !error) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [data, error, fetchNextPage, hasNextPage, isFetching]);

  const hasTokenCycle = hasIntegrationTokenCycle(data);
  const refresh = () => refetch({ cancelRefetch: false });
  return {
    queryKey: listOptions.queryKey,
    integrations: useMemo(() => {
      if (data === undefined) return EMPTY_INTEGRATIONS;
      const byId = new Map<string, AgentIntegration>();
      for (const page of data.pages) {
        for (const integration of page.integrations) {
          byId.set(integration.agentIntegrationId, integration);
        }
      }
      return [...byId.values()];
    }, [data]),
    hasNextPage,
    hasTokenCycle,
    isLoadingMore: (hasNextPage && !error) || (hasTokenCycle && isFetching),
    query: {
      data,
      error: error ?? (hasTokenCycle ? agentIntegrationListCycleError : null),
      isFetching,
      isFetchNextPageError: isFetchNextPageError || (hasTokenCycle && !error),
      isPending,
      refetch: refresh,
      retryNextPage: () => {
        if (hasTokenCycle) void refresh();
        else void fetchNextPage({ cancelRefetch: false });
      },
    },
  };
}

/**
 * The Connect transport of the console: binary Connect protocol to the
 * absolute API origin, with the Logto access token of the signed-in user.
 * It refuses to send the token to any other origin.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
): Transport {
  const auth: Interceptor = (next) => async (req) => {
    if (new URL(req.url).origin !== origin) {
      throw new ConnectError(
        "refusing to send a token to another origin",
        Code.PermissionDenied,
      );
    }
    const token = await getAccessToken();
    if (token === undefined) {
      throw new ConnectError("not signed in", Code.Unauthenticated);
    }
    req.header.set("Authorization", `Bearer ${token}`);
    return next(req);
  };
  return createConnectTransport({
    baseUrl: origin,
    useBinaryFormat: true,
    interceptors: [auth],
  });
}

/** The React Query client: retries only transient read failures. */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 10_000,
        retry: (failures, error) =>
          failures < 2 &&
          error instanceof ConnectError &&
          error.code === Code.Unavailable,
      },
      mutations: { retry: false },
    },
  });
}

/** Invalidates every cached query of the given services. */
export function invalidateServices(
  queryClient: QueryClient,
  ...services: DescService[]
): Promise<void> {
  return Promise.all(
    services.map((schema) =>
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({ schema, cardinality: undefined }),
      }),
    ),
  ).then(() => undefined);
}

/** Restarts the first work-source reads after a successful setup mutation. */
export async function refreshWorkSource(
  queryClient: QueryClient,
  schema: DescMethodUnary,
  organizationId: string | undefined,
): Promise<void> {
  if (organizationId !== undefined) {
    // Invalidation reuses an in-flight fetch when there is no cached data.
    // Cancel that fetch first because it may return the list from before setup.
    await queryClient.cancelQueries({
      queryKey: createConnectQueryKey({
        schema,
        input: { organizationId },
        cardinality: undefined,
      }),
      fetchStatus: "fetching",
      predicate: (query) => query.state.data === undefined,
    });
  }
  await invalidateServices(queryClient, schema.parent);
}

/** Clears every filter and loaded page of an organization's list. */
export function resetOrganizationInfiniteList(
  queryClient: QueryClient,
  schema: DescMethodUnary,
  organizationId: string,
  transport: Transport,
): Promise<void> {
  return queryClient.resetQueries({
    queryKey: createConnectQueryKey({
      schema,
      input: { organizationId },
      transport,
      cardinality: "infinite",
    }),
  });
}

/** Clears every filter and loaded page of an organization's work lists. */
export async function resetOrganizationWorkLists(
  queryClient: QueryClient,
  organizationId: string,
  transport: Transport,
): Promise<void> {
  await resetWorkLists(queryClient, transport, organizationId);
}

/** Clears cached work pages after a mutation ends work in an organization. */
export async function resetWorkLists(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  const methods: readonly DescMethodUnary[] = [
    WorkService.method.listRequests,
    WorkService.method.listRunners,
    DevSessionService.method.listDevSessions,
  ];
  await Promise.all(
    methods.map((schema) =>
      resetOrganizationInfiniteList(
        queryClient,
        schema,
        organizationId,
        transport,
      ),
    ),
  );
}
