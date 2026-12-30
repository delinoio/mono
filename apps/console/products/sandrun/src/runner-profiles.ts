// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type RunnerProfile,
  RunnerProfileService,
} from "@delino/sandrun-protos/v1/runner_profile_pb";
import { type QueryClient, useQuery } from "@tanstack/react-query";
import { collect, paginate } from "sandrun-sdk";
import { MAX_PAGE_SIZE } from "./api.ts";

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

/**
 * Restarts the runner profile lists of one organization and transport that may
 * have started before a profile mutation completed. Lists of other
 * organizations and transports keep their cache and their in-flight reads.
 *
 * `written` is the profile that the API returned for the write. The cached
 * list shows it before the refetch starts, so the profile keeps the new values
 * while that refetch is pending or fails.
 */
export async function refreshRunnerProfiles(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  written?: RunnerProfile,
) {
  // The key prefix also matches the all-pages list of `useRunnerProfiles`.
  const queryKey = createConnectQueryKey({
    schema: listRunnerProfiles,
    input: { organizationId },
    cardinality: "finite",
    transport,
  });
  // Invalidation reuses an in-flight fetch, which may return the list from
  // before the write. Cancel that fetch first so the refetch starts afterward.
  await queryClient.cancelQueries({ queryKey });
  if (written !== undefined) {
    // A cancelled read restores the data from before that read started, so the
    // patch goes in afterward. A list that was never loaded has no entry to
    // patch, and the refetch reads the profile itself.
    queryClient.setQueryData<RunnerProfile[]>(
      runnerProfilesQueryKey(organizationId, transport),
      (profiles) =>
        profiles?.map((profile) =>
          profile.runnerProfileId === written.runnerProfileId
            ? written
            : profile,
        ),
    );
  }
  await queryClient.invalidateQueries({ queryKey });
}
