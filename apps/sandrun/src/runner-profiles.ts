// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { type QueryClient, useQuery } from "@tanstack/react-query";
import { collect, paginate } from "sandrun-sdk";
import { invalidateServices, MAX_PAGE_SIZE } from "./api.ts";

const listRunnerProfiles = RunnerProfileService.method.listRunnerProfiles;

export function runnerProfilesQueryKey(
  organizationId: string,
  transport: Transport,
) {
  return [
    ...createConnectQueryKey({
      schema: listRunnerProfiles,
      input: { organizationId },
      cardinality: "finite",
      transport,
    }),
    "all-pages",
  ];
}

/** Shares the complete runner profile list for an organization. */
export function useRunnerProfiles(organizationId: string) {
  const transport = useTransport();
  return useQuery({
    queryKey: runnerProfilesQueryKey(organizationId, transport),
    queryFn: ({ signal }) =>
      collect(
        paginate(
          listRunnerProfiles.input,
          (request, options) =>
            callUnaryMethod(transport, listRunnerProfiles, request, options),
          { organizationId, pageSize: MAX_PAGE_SIZE },
          (page) => page.profiles,
          { signal },
        ),
      ),
  });
}

/** Restarts lists that may have started before a profile mutation completed. */
export async function refreshRunnerProfiles(queryClient: QueryClient) {
  await queryClient.cancelQueries({
    queryKey: createConnectQueryKey({
      schema: listRunnerProfiles,
      cardinality: undefined,
    }),
  });
  await invalidateServices(queryClient, RunnerProfileService);
}
