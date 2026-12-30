// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary, DescService } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { QueryClient } from "@tanstack/react-query";
import { createAccessTokenInterceptor } from "delino-auth/connect";

/** Page size of the console's lists. */
export const PAGE_SIZE = 50;

/** The largest page that the control plane returns. */
export const MAX_PAGE_SIZE = 200;

/**
 * The Connect transport of the console: binary Connect protocol to the
 * absolute API origin, with the Logto access token of the signed-in user.
 * It refuses to send the token to any other origin.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
): Transport {
  const auth = createAccessTokenInterceptor(origin, getAccessToken);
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

/**
 * Refreshes the Audit pages of one organization after a write that the control
 * plane records as an audit event. It first cancels a first Audit read that is
 * still pending with no cached data: invalidation reuses that fetch, which may
 * return the events from before the write and cache them as current. Audit
 * pages of other organizations and transports keep their cache and their
 * fetches.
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
