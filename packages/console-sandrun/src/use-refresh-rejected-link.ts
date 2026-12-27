// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { invalidateServices } from "./api.ts";

/**
 * Re-reads the OwnSand link after a capacity read finds a rejected API key.
 *
 * `GetCapacity` fails with `failed_precondition` when OwnSand rejects the API
 * key, and the service then persists the link as invalid. Without a new link
 * read, the page keeps the cached active link and shows no key replacement
 * guidance. Other failures leave the link untouched.
 */
export function useRefreshRejectedLink(
  organizationId: string,
  capacity: { error: unknown; errorUpdatedAt: number },
) {
  const queryClient = useQueryClient();
  const rejected =
    capacity.error instanceof ConnectError &&
    capacity.error.code === Code.FailedPrecondition;
  const { errorUpdatedAt } = capacity;
  useEffect(() => {
    if (!rejected) return;
    void (async () => {
      // Invalidation reuses an in-flight fetch when there is no cached data.
      // Cancel that first link read because it may return the state from
      // before the rejection.
      await queryClient.cancelQueries({
        queryKey: createConnectQueryKey({
          schema: OwnSandLinkService.method.getOwnSandLink,
          input: { organizationId },
          cardinality: "finite",
        }),
        fetchStatus: "fetching",
        predicate: (query) => query.state.data === undefined,
      });
      await invalidateServices(queryClient, OwnSandLinkService);
    })();
  }, [rejected, errorUpdatedAt, organizationId, queryClient]);
}
