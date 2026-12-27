// SPDX-License-Identifier: Apache-2.0
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { type QueryClient, useQuery } from "@tanstack/react-query";
import { collect, paginate } from "sandrun-sdk";
import { MAX_PAGE_SIZE } from "./api.ts";

const listOrganizations = OrganizationService.method.listOrganizations;

/**
 * Shares a complete list and includes it in OrganizationService invalidation.
 * A caller that must not act on a cached list passes `refetchOnMount` as
 * `"always"` and checks `isFetchedAfterMount` before it uses the data.
 */
export function useOrganizations(enabled = true, refetchOnMount?: "always") {
  const transport = useTransport();
  return useQuery({
    queryKey: [
      ...createConnectQueryKey({
        schema: listOrganizations,
        cardinality: "finite",
        transport,
      }),
      "all-pages",
    ],
    enabled,
    refetchOnMount,
    queryFn: ({ signal }) =>
      collect(
        paginate(
          listOrganizations.input,
          (request, options) =>
            callUnaryMethod(transport, listOrganizations, request, options),
          { pageSize: MAX_PAGE_SIZE },
          (page) => page.organizations,
          { signal },
        ),
      ),
  });
}

/** Restarts a load that may have begun before the user created or joined an organization. */
export async function refreshOrganizations(queryClient: QueryClient) {
  const queryKey = createConnectQueryKey({
    schema: listOrganizations,
    cardinality: undefined,
  });
  await queryClient.cancelQueries({ queryKey });
  await queryClient.invalidateQueries({ queryKey });
}
