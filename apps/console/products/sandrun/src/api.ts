// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createQueryOptions,
} from "@connectrpc/connect-query";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import type { Query, QueryClient } from "@tanstack/react-query";
import {
  captureQueryFailure,
  createQueryClient,
  invalidateServices,
  QUERY_STALE_TIME_MS,
} from "../../../src/shared/query-client.ts";

export { createQueryClient, invalidateServices, QUERY_STALE_TIME_MS };

/** Page size of the console's lists. */
export const PAGE_SIZE = 50;

/** The largest page that the control plane returns. */
export const MAX_PAGE_SIZE = 200;

/** Whether an Audit query's last "Show more" failed and the query is idle. */
function hasFailedAuditContinuation(query: Query): boolean {
  return (
    query.state.status === "error" &&
    query.state.fetchStatus === "idle" &&
    query.state.data !== undefined &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}

/** Whether the last loaded Audit page offers another page. */
function auditHasNextPage(data: unknown): boolean {
  const pages = (
    data as { pages?: readonly { nextPageToken?: string }[] } | undefined
  )?.pages;
  return (
    pages !== undefined &&
    pages.length > 0 &&
    (pages[pages.length - 1]?.nextPageToken ?? "") !== ""
  );
}

/**
 * Reloads the loaded Audit pages of a query whose last "Show more" failed,
 * then puts the failure back: the reload starts at the first page, so it
 * succeeds with the new event and without the page that failed. The retry
 * then requests the next page token of the reloaded pages. A reload that
 * fails keeps its own error, and a list whose reloaded last page has no next
 * token is complete, so neither gets the old failure.
 *
 * Remove this when TanStack Query keeps a forward-page error through a
 * refetch of the loaded pages.
 */
async function reloadAuditKeepingFailedContinuation(
  query: Query,
): Promise<void> {
  const failure = captureQueryFailure(query);
  query.invalidate();
  await query.fetch().catch(() => undefined);
  if (
    query.state.status === "success" &&
    query.state.fetchStatus === "idle" &&
    auditHasNextPage(query.state.data)
  ) {
    query.setState(failure);
  }
}

/**
 * Refreshes the Audit pages of one organization after a write that the control
 * plane records as an audit event. It first cancels a first Audit read that is
 * still pending with no cached data: invalidation reuses that fetch, which may
 * return the events from before the write and cache them as current. A query
 * whose last "Show more" failed reloads its loaded pages from the first page
 * and keeps its failed continuation retry, so the new event appears at the top
 * and the retry loads the older page for the reloaded pages. Audit pages of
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
  const failed = queryClient
    .getQueryCache()
    .findAll({ queryKey })
    .filter(hasFailedAuditContinuation);
  await Promise.all([
    queryClient.invalidateQueries({
      queryKey,
      predicate: (query) => !failed.includes(query),
    }),
    ...failed.map(reloadAuditKeepingFailedContinuation),
  ]);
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
 * Re-reads the device capacity of one organization after its live runner set
 * changes. `GetCapacity` reports device allocation and delegated runners from
 * a snapshot, so an open Overview must read it again to show new usage.
 */
export async function invalidateOrganizationCapacity(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  const { queryKey } = createQueryOptions(
    WorkService.method.getCapacity,
    { organizationId },
    { transport },
  );
  // Invalidation reuses an in-flight first read when there is no cached data.
  // Cancel that read because it may hold the state from before the runner change.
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
