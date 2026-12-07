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
  type ListAgentIntegrationsResponse,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import {
  type InfiniteData,
  QueryClient,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { TokenRefreshError } from "./auth.tsx";
import {
  refetchUnlessContinuationFailed,
  rejectRepeatedPageToken,
} from "./complete-list-pagination.ts";

/** Page size of the console's lists. */
export const PAGE_SIZE = 50;

/** The largest page that the control plane returns. */
export const MAX_PAGE_SIZE = 200;

const EMPTY_INTEGRATIONS: readonly AgentIntegration[] = [];

export const agentIntegrationListCycleError = new Error(
  "Repeated agent integration continuation token",
);

/**
 * Reports whether a cached agent integration list proves that the integration
 * no longer exists. Only a complete list can prove it: the last cached page
 * must have no continuation token. A partial list, an empty cache or a list
 * that stopped at a repeated token never proves absence.
 */
export function isAgentIntegrationAbsent(
  data: InfiniteData<ListAgentIntegrationsResponse> | undefined,
  agentIntegrationId: string,
): boolean {
  const last = data?.pages.at(-1);
  if (data === undefined || last === undefined || last.nextPageToken !== "") {
    return false;
  }
  return !data.pages.some((page) =>
    page.integrations.some(
      (integration) => integration.agentIntegrationId === agentIntegrationId,
    ),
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
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  );
  const {
    data,
    error,
    fetchNextPage,
    fetchStatus,
    hasNextPage,
    isFetching,
    isFetchNextPageError,
    isPending,
    refetch,
  } = useInfiniteQuery({
    ...listOptions,
    queryFn: rejectRepeatedPageToken(
      listOptions.queryFn,
      agentIntegrationListCycleError,
    ),
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
  });
  useEffect(() => {
    if (hasNextPage && !isFetching && !error) {
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [data, error, fetchNextPage, hasNextPage, isFetching]);

  const hasTokenCycle = error === agentIntegrationListCycleError;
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
      error,
      isFetching,
      fetchStatus,
      isFetchNextPageError,
      isPending,
      refetch: refresh,
      retryNextPage: () => void fetchNextPage({ cancelRefetch: false }),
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
    let token: string | undefined;
    try {
      token = await getAccessToken();
    } catch (error) {
      if (error instanceof TokenRefreshError) {
        // The session may still be valid, so report a transient failure that
        // the query retry policy retries and that keeps cached data.
        throw new ConnectError(
          "could not refresh the access token",
          Code.Unavailable,
          undefined,
          undefined,
          error,
        );
      }
      throw error;
    }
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

/** How long a cached read stays fresh in the console. */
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

/**
 * Marks the cached Audit pages of one organization as stale after a write
 * that the control plane records as an audit event. Audit pages of other
 * organizations keep their cache.
 */
export function invalidateAuditEvents(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  return queryClient.invalidateQueries({
    queryKey: createConnectQueryKey({
      schema: AuditService.method.listAuditEvents,
      input: { organizationId },
      transport,
      cardinality: "infinite",
    }),
  });
}

/**
 * Refreshes the Audit pages of one organization after an API key write. Unlike
 * `invalidateAuditEvents`, it first cancels a first Audit read that is still
 * pending with no cached data: invalidation reuses that fetch, which may return
 * the events from before the write and cache them as current. Audit pages of
 * other organizations and transports keep their cache and their fetches.
 */
export async function refreshAuditEventsAfterWrite(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  const queryKey = createConnectQueryKey({
    schema: AuditService.method.listAuditEvents,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  await queryClient.cancelQueries({
    queryKey,
    fetchStatus: "fetching",
    predicate: (query) => query.state.data === undefined,
  });
  await queryClient.invalidateQueries({ queryKey });
}

/**
 * Restarts the first work-source reads of the submitting organization after a
 * successful setup mutation. Queries of other organizations stay untouched.
 */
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
  if (organizationId === undefined) {
    await invalidateServices(queryClient, schema.parent);
    return;
  }
  // Invalidate only the submitting organization's queries. An active list of
  // another organization, such as an installations list with a pending "Show
  // more" request, must keep its fetch: invalidation cancels pending refetches
  // of queries that already hold data.
  await queryClient.invalidateQueries({
    queryKey: createConnectQueryKey({
      schema: schema.parent,
      cardinality: undefined,
    }),
    predicate: (query) =>
      queryKeyOrganizationId(query.queryKey) === organizationId,
  });
}

/** Reads the organization ID that a Connect query key carries in its input. */
function queryKeyOrganizationId(queryKey: readonly unknown[]): unknown {
  const props = queryKey[1];
  if (typeof props !== "object" || props === null || !("input" in props)) {
    return undefined;
  }
  const { input } = props;
  return typeof input === "object" &&
    input !== null &&
    "organizationId" in input
    ? input.organizationId
    : undefined;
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

/**
 * Marks every cached Dev Sessions list of an organization stale, keeping its
 * filters. Dev session rows carry the runner profile name that the control
 * plane resolved when it built the row, so a profile rename must refetch them.
 */
export async function invalidateOrganizationDevSessions(
  queryClient: QueryClient,
  organizationId: string,
  transport: Transport,
): Promise<void> {
  const queryKey = createConnectQueryKey({
    schema: DevSessionService.method.listDevSessions,
    input: { organizationId },
    transport,
    cardinality: "infinite",
  });
  // Invalidation reuses an in-flight fetch when there is no cached data. Cancel
  // that first read because it may return rows with the pre-rename profile name.
  await queryClient.cancelQueries({
    queryKey,
    fetchStatus: "fetching",
    predicate: (query) => query.state.data === undefined,
  });
  await queryClient.invalidateQueries({ queryKey });
}

/**
 * Marks the cached Audit pages of an organization stale after a successful
 * write that records an audit event. Only the issuing organization and
 * transport are affected, so other organizations and transports keep their
 * cache and the Audit page shows the new event when the user returns within
 * the stale time.
 */
export function invalidateOrganizationAudit(
  queryClient: QueryClient,
  organizationId: string,
  transport: Transport,
): Promise<void> {
  return queryClient.invalidateQueries({
    queryKey: createConnectQueryKey({
      schema: AuditService.method.listAuditEvents,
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
