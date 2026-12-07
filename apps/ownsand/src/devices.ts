// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { DeviceService } from "@delino/ownsand-protos/v1/device_pb";
import { useInfiniteQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { showsFullError } from "./components/ui.tsx";
import {
  boundaryOf,
  FOLLOW_ALL_PAGES_OPTIONS,
  uniqueRows,
  useFollowAllPages,
} from "./pagination.ts";

/**
 * The query options of one organization's device inventory. The table, the
 * pickers and the removal refresh share them, so they share one query key.
 */
export function deviceListOptions(
  transport: Transport,
  organizationId: string,
) {
  return createInfiniteQueryOptions(
    DeviceService.method.listDevices,
    { organizationId, pageSize: 200, pageToken: "" },
    { transport, ...FOLLOW_ALL_PAGES_OPTIONS },
  );
}

/** Shares one cached device inventory per organization with the table and pickers. */
export function useDevices(organizationId: string) {
  const transport = useTransport();
  const query = useInfiniteQuery({
    ...deviceListOptions(transport, organizationId),
    ...FOLLOW_ALL_PAGES_OPTIONS,
  });
  const pages = useFollowAllPages(query);
  const boundary = boundaryOf(query, pages);
  const data = showsFullError(boundary) ? undefined : query.data;
  const devices = useMemo(
    () =>
      uniqueRows(
        data?.pages.map((page) => page.devices) ?? [],
        (device) => device.deviceId,
      ),
    [data],
  );
  const isComplete =
    query.isSuccess && query.fetchStatus === "idle" && !pages.isIncomplete;
  return { devices, boundary, pages, isComplete };
}
