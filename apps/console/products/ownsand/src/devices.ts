// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { DeviceState } from "@delino/ownsand-protos/v1/common_pb";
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
  useQueryClient,
} from "@tanstack/react-query";
import { useLayoutEffect, useMemo } from "react";
import { isTerminalError, showsFullError } from "./components/ui.tsx";
import {
  boundaryOf,
  cancelUncachedList,
  FOLLOW_ALL_PAGES_OPTIONS,
  markContinuationRejections,
  updateCachedPages,
  useFollowAllPages,
} from "./pagination.ts";
import { uniqueRows } from "../../../src/shared/pagination.ts";

/**
 * Removes a device that the console has confirmed as removed from the cached
 * device inventory pages. The table, the Sandboxes device filter and the
 * Create a sandbox picker share this cache, so they stop offering the device
 * even while their next read is pending or fails. A detail or list read that
 * does not hold the device keeps the cache as it is.
 */
export function removeDeviceFromInventory(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  deviceId: string,
): void {
  updateCachedPages<InfiniteData<ListDevicesResponse>>(
    queryClient,
    deviceListOptions(transport, organizationId).queryKey,
    (data) => {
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
  removeDeviceFromInventory(queryClient, transport, organizationId, deviceId);
}

/**
 * Applies a REMOVED tombstone that a device detail read observed to the shared
 * device inventory before the console renders the next placement options.
 * Another administrator's removal does not return from this console's
 * RemoveDevice call, so the detail read is its first confirmation.
 */
export function useReconcileRemovedDevice(
  organizationId: string,
  device: Device | undefined,
): void {
  const queryClient = useQueryClient();
  const transport = useTransport();
  const removed = device?.state === DeviceState.REMOVED;
  const deviceId = device?.deviceId;
  useLayoutEffect(() => {
    if (!removed || deviceId === undefined || deviceId === "") return;
    removeDeviceFromInventory(queryClient, transport, organizationId, deviceId);
  }, [deviceId, organizationId, queryClient, removed, transport]);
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

/**
 * Cancels pending uncached `ListDevices` first-page reads for the organization.
 * Call it before invalidating `DeviceService` after a write or removal:
 * invalidation reuses a pending read without cached data.
 */
export function cancelUncachedDeviceList(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
): Promise<void> {
  return cancelUncachedList(
    queryClient,
    deviceListOptions(transport, organizationId).queryKey,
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
 * Whether the cached device reads report `deviceId` as REMOVED, either as a
 * detail tombstone or as an inventory row. A confirmed tombstone rules out a
 * new placement even while a partial inventory omits the device.
 */
export function isDeviceRemovedInCache(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  deviceId: string,
): boolean {
  const detail = queryClient.getQueryData<GetDeviceResponse>(
    createConnectQueryKey({
      schema: DeviceService.method.getDevice,
      input: { organizationId, deviceId },
      transport,
      cardinality: "finite",
    }),
  );
  if (
    detail?.device?.deviceId === deviceId &&
    detail.device.state === DeviceState.REMOVED
  ) {
    return true;
  }
  const state = queryClient.getQueryState<InfiniteData<ListDevicesResponse>>(
    deviceListOptions(transport, organizationId).queryKey,
  );
  return (
    state?.data?.pages.some((page) =>
      page.devices.some(
        (device) =>
          device.deviceId === deviceId && device.state === DeviceState.REMOVED,
      ),
    ) ?? false
  );
}

/**
 * Whether the cached device inventory shows that `deviceId` cannot take a new
 * placement now. A submit handler calls it for the live cache, because the
 * closure of the last render can miss an inventory update that landed in the
 * same batch as the user's click. The inventory blocks a placement when:
 * - the cached detail read or an inventory row reports the device REMOVED, or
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
  if (
    isDeviceRemovedInCache(queryClient, transport, organizationId, deviceId)
  ) {
    return true;
  }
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
