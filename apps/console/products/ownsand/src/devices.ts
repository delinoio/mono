// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type Device,
  DeviceService,
  type GetDeviceResponse,
  GetDeviceResponseSchema,
  type ListDevicesResponse,
} from "@delino/ownsand-protos/v1/device_pb";
import {
  type InfiniteData,
  type QueryClient,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { useMemo } from "react";
import { isTerminalError, showsFullError } from "./components/ui.tsx";
import {
  boundaryOf,
  FOLLOW_ALL_PAGES_OPTIONS,
  markContinuationRejections,
  useFollowAllPages,
} from "./pagination.ts";
import { uniqueRows } from "../../../src/shared/pagination.ts";

/**
 * Applies the device that RemoveDevice confirms to the cached device detail
 * and active inventory before the background refresh. A failed read then keeps
 * the removed tombstone on the detail page and the device out of the list.
 */
export function applyConfirmedDeviceRemoval(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  deviceId: string,
  device: Device,
): void {
  const detailKey = createConnectQueryKey({
    schema: DeviceService.method.getDevice,
    input: { organizationId, deviceId },
    transport,
    cardinality: "finite",
  });
  queryClient.setQueryData<GetDeviceResponse>(
    detailKey,
    create(GetDeviceResponseSchema, { device }),
  );
  queryClient.setQueryData<InfiniteData<ListDevicesResponse>>(
    deviceListOptions(transport, organizationId).queryKey,
    (data) => {
      if (data === undefined) return undefined;
      let changed = false;
      const pages = data.pages.map((page) => {
        if (!page.devices.some((row) => row.deviceId === deviceId)) {
          return page;
        }
        changed = true;
        return {
          ...page,
          devices: page.devices.filter((row) => row.deviceId !== deviceId),
        };
      });
      return changed ? { ...data, pages } : data;
    },
  );
}

/**
 * The query options of one organization's device inventory. The table, the
 * pickers and the removal refresh share them, so they share one query key.
 */
export function deviceListOptions(
  transport: Transport,
  organizationId: string,
) {
  const options = createInfiniteQueryOptions(
    DeviceService.method.listDevices,
    { organizationId, pageSize: 200, pageToken: "" },
    { transport, ...FOLLOW_ALL_PAGES_OPTIONS },
  );
  return {
    ...options,
    queryFn: markContinuationRejections(
      options.queryFn,
      options.initialPageParam,
    ),
  };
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
        data?.pages,
        (page) => page.devices,
        (device) => device.deviceId,
      ),
    [data],
  );
  const isComplete =
    query.isSuccess && query.fetchStatus === "idle" && !pages.isIncomplete;
  // Only a complete read, an absent inventory or a terminal read error can
  // establish that an unlisted device is gone. A pending, partial or
  // transiently failed read can still list it.
  const absenceEstablished = data === undefined || !pages.isIncomplete;
  return { devices, boundary, pages, isComplete, absenceEstablished };
}

/**
 * Whether the cached device inventory shows that `deviceId` cannot take a new
 * placement now. A submit handler calls it for the live cache, because the
 * closure of the last render can miss an inventory update that landed in the
 * same batch as the user's click. The inventory blocks a placement when:
 * - the list has no data, or its last refresh failed with a terminal error
 *   (the pickers hide the rows then, see `useDevices`), or
 * - a complete read (no continuation token left) does not list the device.
 * A partial read or a transient refresh error cannot show absence, so they
 * leave the device selectable, as the picker does.
 */
export function isDeviceUnavailableInCache(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  deviceId: string,
): boolean {
  const state = queryClient.getQueryState<InfiniteData<ListDevicesResponse>>(
    deviceListOptions(transport, organizationId).queryKey,
  );
  const pages = state?.data?.pages;
  if (!pages || pages.length === 0 || isTerminalError(state?.error)) {
    return true;
  }
  const complete = pages[pages.length - 1]!.nextPageToken === "";
  return (
    complete &&
    !pages.some((page) => page.devices.some((d) => d.deviceId === deviceId))
  );
}
