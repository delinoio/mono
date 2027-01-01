// SPDX-License-Identifier: Apache-2.0
import type { DescMessage } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type ConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { SnapshotState } from "@delino/ownsand-protos/v1/common_pb";
import {
  type ListSnapshotsResponse,
  type Snapshot,
  SnapshotService,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import {
  type InfiniteData,
  type QueryClient,
  type QueryState,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { useMemo } from "react";
import { POLL_INTERVAL_MS, snapshotSettling } from "./api.ts";
import { isTerminalError, showsFullError } from "./components/ui.tsx";
import {
  FOLLOW_ALL_PAGES_OPTIONS,
  boundaryOf,
  cancelUncachedList,
  lastRequestFailedOnLaterPage,
  markContinuationRejections,
  rejectedContinuationOf,
  useFollowAllPages,
} from "./pagination.ts";
import {
  hasRepeatedContinuation,
  uniqueRows,
} from "../../../src/shared/pagination.ts";

type ListSurface = "management" | "picker";
type SnapshotListData = InfiniteData<ListSnapshotsResponse>;

export const LIST_SURFACES: readonly ListSurface[] = ["management", "picker"];

export type SnapshotListKind = "snapshots" | "templates";

export const ALL_SNAPSHOT_LISTS: readonly SnapshotListKind[] = [
  "snapshots",
  "templates",
];

// Keep the management page position independent of the picker's automatic
// continuation. Both keys still match SnapshotService invalidation.
function listKey<T extends DescMessage>(
  key: ConnectQueryKey<T>,
  surface: ListSurface,
): ConnectQueryKey<T> {
  const scope = { ...key[1], surface };
  return [key[0], scope] as ConnectQueryKey<T>;
}

export function snapshotListOptions(
  transport: Transport,
  organizationId: string,
  surface: ListSurface,
) {
  const options = createInfiniteQueryOptions(
    SnapshotService.method.listSnapshots,
    { organizationId, pageSize: 200, pageToken: "" },
    {
      transport,
      ...FOLLOW_ALL_PAGES_OPTIONS,
    },
  );
  return {
    ...options,
    queryKey: listKey(options.queryKey, surface),
    queryFn: markContinuationRejections(
      options.queryFn,
      options.initialPageParam,
    ),
  };
}

/**
 * Applies the snapshot that ExportSnapshot confirms to every loaded snapshot
 * list surface before the background refresh. A failed readback then keeps the
 * confirmed export state in the rows and starts the management poll while the
 * export settles.
 */
export function applyConfirmedSnapshotExport(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  snapshot: Snapshot,
): void {
  for (const surface of LIST_SURFACES) {
    queryClient.setQueryData<SnapshotListData>(
      snapshotListOptions(transport, organizationId, surface).queryKey,
      (data) => {
        if (data === undefined) return undefined;
        let changed = false;
        const pages = data.pages.map((page) => {
          if (
            !page.snapshots.some(
              ({ snapshotId }) => snapshotId === snapshot.snapshotId,
            )
          ) {
            return page;
          }
          changed = true;
          return {
            ...page,
            snapshots: page.snapshots.map((row) =>
              row.snapshotId === snapshot.snapshotId ? snapshot : row,
            ),
          };
        });
        return changed ? { ...data, pages } : data;
      },
    );
  }
}

export function useSnapshots(
  organizationId: string,
  surface: ListSurface,
  enabled = true,
) {
  const transport = useTransport();
  const query = useInfiniteQuery({
    ...snapshotListOptions(transport, organizationId, surface),
    ...FOLLOW_ALL_PAGES_OPTIONS,
    enabled,
    refetchInterval: (q) => {
      const laterPageFailed = lastRequestFailedOnLaterPage(q);
      if (
        surface !== "management" ||
        isTerminalError(q.state.error) ||
        laterPageFailed ||
        hasRepeatedContinuation(q.state.data) ||
        rejectedContinuationOf({
          data: q.state.data,
          dataUpdatedAt: q.state.dataUpdatedAt,
          error: q.state.error,
          isFetchNextPageError: laterPageFailed,
        }) !== null
      ) {
        return false;
      }
      const rows = uniqueRows(
        q.state.data?.pages,
        (page) => page.snapshots,
        (snapshot) => snapshot.snapshotId,
      );
      return rows.some(snapshotSettling) ? POLL_INTERVAL_MS : false;
    },
  });
  const pages = useFollowAllPages(
    query,
    enabled && surface === "picker" && !isTerminalError(query.error),
  );
  const boundary = boundaryOf(query, pages);
  const data = showsFullError(boundary) ? undefined : query.data;
  const rows = useMemo(
    () =>
      uniqueRows(
        data?.pages,
        (page) => page.snapshots,
        (snapshot) => snapshot.snapshotId,
      ),
    [data],
  );
  return {
    rows,
    boundary,
    pages,
    isComplete: isCompleteSourceList(query),
    hasNextPage: query.hasNextPage,
    isRefreshPaused: query.fetchStatus === "paused",
    fetchNextPage: query.fetchNextPage,
  };
}

function isCompleteSourceList(
  query:
    | Pick<
        QueryState<InfiniteData<{ nextPageToken: string }>>,
        "status" | "fetchStatus" | "data"
      >
    | undefined,
): boolean {
  // A last page with a token, new or repeated, leaves the list incomplete.
  return (
    query?.status === "success" &&
    query.fetchStatus === "idle" &&
    query.data?.pages.at(-1)?.nextPageToken === ""
  );
}

export function cacheRulesOutSnapshotDeletion(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  snapshotId: string,
): boolean {
  const query = queryClient.getQueryState<SnapshotListData>(
    snapshotListOptions(transport, organizationId, "management").queryKey,
  );
  return (
    isTerminalError(query?.error) ||
    (isCompleteSourceList(query) &&
      !query?.data?.pages.some((page) =>
        page.snapshots.some((snapshot) => snapshot.snapshotId === snapshotId),
      ))
  );
}

/**
 * Whether the cached management list rules out `snapshotId` as a template
 * source. The cache changes before React renders the change, so a submit
 * handler asks here instead of relying on the last render. A cached row decides
 * by its state. A missing row decides only after a successful read of every
 * page with no refresh in flight.
 */
export function cacheRulesOutTemplateSource(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  snapshotId: string,
): boolean {
  const query = queryClient.getQueryState<SnapshotListData>(
    snapshotListOptions(transport, organizationId, "management").queryKey,
  );
  const pages = query?.data?.pages ?? [];
  const row = uniqueRows(
    pages,
    (page) => page.snapshots,
    (snapshot) => snapshot.snapshotId,
  ).find((snapshot) => snapshot.snapshotId === snapshotId);
  if (row) return row.state !== SnapshotState.READY;
  return isCompleteSourceList(query);
}

export function templateListOptions(
  transport: Transport,
  organizationId: string,
  surface: ListSurface,
) {
  const options = createInfiniteQueryOptions(
    SnapshotService.method.listTemplates,
    { organizationId, pageSize: 200, pageToken: "" },
    {
      transport,
      ...FOLLOW_ALL_PAGES_OPTIONS,
    },
  );
  return {
    ...options,
    queryKey: listKey(options.queryKey, surface),
    queryFn: markContinuationRejections(
      options.queryFn,
      options.initialPageParam,
    ),
  };
}

/**
 * Cancels pending uncached first-page reads of the affected snapshot or
 * template lists for the submitted organization and both surfaces. Call it
 * before invalidating `SnapshotService` after a write: invalidation reuses a
 * pending read without cached data, so its older result would replace the
 * fresh list.
 */
export function cancelUncachedSnapshotLists(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  lists: readonly SnapshotListKind[],
): Promise<void> {
  return Promise.all(
    lists.flatMap((list) => {
      const options =
        list === "snapshots" ? snapshotListOptions : templateListOptions;
      return LIST_SURFACES.map((surface) =>
        cancelUncachedList(
          queryClient,
          options(transport, organizationId, surface).queryKey,
        ),
      );
    }),
  ).then(() => undefined);
}

export function useTemplates(
  organizationId: string,
  surface: ListSurface,
  enabled = true,
) {
  const transport = useTransport();
  const query = useInfiniteQuery({
    ...templateListOptions(transport, organizationId, surface),
    ...FOLLOW_ALL_PAGES_OPTIONS,
    enabled,
  });
  const pages = useFollowAllPages(
    query,
    enabled && surface === "picker" && !isTerminalError(query.error),
  );
  const boundary = boundaryOf(query, pages);
  const data = showsFullError(boundary) ? undefined : query.data;
  const rows = useMemo(
    () =>
      uniqueRows(
        data?.pages,
        (page) => page.templates,
        (template) => template.templateId,
      ),
    [data],
  );
  return {
    rows,
    boundary,
    pages,
    isComplete: isCompleteSourceList(query),
    hasNextPage: query.hasNextPage,
    isRefreshPaused: query.fetchStatus === "paused",
    fetchNextPage: query.fetchNextPage,
  };
}
