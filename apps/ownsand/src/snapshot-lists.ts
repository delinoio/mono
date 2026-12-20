// SPDX-License-Identifier: Apache-2.0
import type { DescMessage } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  type ConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { useInfiniteQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { POLL_INTERVAL_MS, snapshotSettling } from "./api.ts";
import { isTerminalError, showsFullError } from "./components/ui.tsx";
import {
  FOLLOW_ALL_PAGES_OPTIONS,
  boundaryOf,
  hasRepeatedContinuation,
  lastRequestFailedOnLaterPage,
  uniqueRows,
  useFollowAllPages,
} from "./pagination.ts";

type ListSurface = "management" | "picker";

export const LIST_SURFACES: readonly ListSurface[] = ["management", "picker"];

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
  return { ...options, queryKey: listKey(options.queryKey, surface) };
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
      if (
        surface !== "management" ||
        isTerminalError(q.state.error) ||
        lastRequestFailedOnLaterPage(q) ||
        hasRepeatedContinuation(q.state.data)
      ) {
        return false;
      }
      const rows = uniqueRows(
        q.state.data?.pages.map((page) => page.snapshots) ?? [],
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
        data?.pages.map((page) => page.snapshots) ?? [],
        (snapshot) => snapshot.snapshotId,
      ),
    [data],
  );
  const isComplete =
    query.isSuccess && query.fetchStatus === "idle" && !pages.isIncomplete;
  return {
    rows,
    boundary,
    pages,
    isComplete,
    hasNextPage: query.hasNextPage,
    isRefreshPaused: query.fetchStatus === "paused",
    fetchNextPage: query.fetchNextPage,
  };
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
  return { ...options, queryKey: listKey(options.queryKey, surface) };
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
        data?.pages.map((page) => page.templates) ?? [],
        (template) => template.templateId,
      ),
    [data],
  );
  return {
    rows,
    boundary,
    pages,
    hasNextPage: query.hasNextPage,
    isRefreshPaused: query.fetchStatus === "paused",
    fetchNextPage: query.fetchNextPage,
  };
}
