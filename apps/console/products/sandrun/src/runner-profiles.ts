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

/** The confirmed result of a runner profile write for the cached list. */
export type RunnerProfileCacheChange =
  { readonly written: RunnerProfile } | { readonly deletedId: string };

/**
 * Restarts the runner profile lists of one organization and transport that may
 * have started before a profile mutation completed. Lists of other
 * organizations and transports keep their cache and their in-flight reads.
 *
 * `change.written` is the profile that the API returned for an update: the
 * cached list shows it before the refetch starts, so the profile keeps the new
 * values while that refetch is pending or fails. `change.deletedId` is the
 * profile that a confirmed deletion removed: the cached list drops it before
 * the refetch starts, so its card and management actions leave the page while
 * that refetch is pending or fails. A deletion of a profile that the list does
 * not hold keeps the list's data, error and timestamp.
 */
export async function refreshRunnerProfiles(
  queryClient: QueryClient,
  transport: Transport,
  organizationId: string,
  change?: RunnerProfileCacheChange,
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
  if (change !== undefined) {
    // A cancelled read restores the data from before that read started, so the
    // patch goes in afterward. A list that was never loaded has no entry to
    // patch, and the refetch reads the current profiles itself.
    const key = runnerProfilesQueryKey(organizationId, transport);
    if ("written" in change) {
      const written = change.written;
      queryClient.setQueryData<RunnerProfile[]>(key, (profiles) =>
        profiles?.map((profile) =>
          profile.runnerProfileId === written.runnerProfileId
            ? written
            : profile,
        ),
      );
    } else {
      const deletedId = change.deletedId;
      queryClient.setQueryData<RunnerProfile[]>(key, (profiles) =>
        // A write with unchanged data would still turn an error state into
        // success and advance `dataUpdatedAt` in a list without the profile.
        profiles?.some((profile) => profile.runnerProfileId === deletedId)
          ? profiles.filter((profile) => profile.runnerProfileId !== deletedId)
          : undefined,
      );
    }
  }
  await queryClient.invalidateQueries({ queryKey });
}
