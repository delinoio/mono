// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type ListMembersResponse,
  type Member,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import {
  type InfiniteData,
  type QueryClient,
  type QueryKey,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useRouter } from "./router.tsx";
import { MAX_PAGE_SIZE } from "./api.ts";
import {
  refetchUnlessContinuationFailed,
  rejectRepeatedPageToken,
} from "./complete-list-pagination.ts";
import { usableQueryData } from "./components/ui.tsx";

const memberRosterCycleError = new ConnectError(
  "member roster repeated a page token",
  Code.Internal,
);

/** The shared roster for one organization. */
export function useMembers(organizationId: string) {
  const transport = useTransport();
  const { mount } = useRouter();
  const options = createInfiniteQueryOptions(
    MemberService.method.listMembers,
    { organizationId, pageSize: MAX_PAGE_SIZE, pageToken: "" },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  );
  const query = useInfiniteQuery({
    ...options,
    enabled: !mount,
    queryFn: rejectRepeatedPageToken(options.queryFn, memberRosterCycleError),
    refetchOnMount: refetchUnlessContinuationFailed,
    refetchOnWindowFocus: refetchUnlessContinuationFailed,
    refetchOnReconnect: refetchUnlessContinuationFailed,
  });
  const { data, fetchNextPage, hasNextPage, isError, isFetching } = query;

  // Include data because a fast page can arrive before React renders the
  // fetching state.
  useEffect(() => {
    if (hasNextPage && !isFetching && !isError) {
      // Observers of the same roster can join the request already in flight.
      void fetchNextPage({ cancelRefetch: false });
    }
  }, [data, fetchNextPage, hasNextPage, isError, isFetching]);

  const members = useMemo(() => flattenMembers(data), [data]);

  return {
    members,
    hasData: data !== undefined,
    query,
    queryKey: options.queryKey,
  };
}

/** Lists each loaded user once, in the order of their first page. */
function flattenMembers(data: InfiniteData<ListMembersResponse> | undefined) {
  const byUserId = new Map<string, Member>();
  for (const page of data?.pages ?? []) {
    for (const member of page.members) byUserId.set(member.userId, member);
  }
  return [...byUserId.values()];
}

/**
 * Reads the roster that the query cache holds now, which can be newer than
 * the roster the current render shows. A confirmation callback uses it to
 * check its target again just before it sends a request. Returns `undefined`
 * when the cache has no usable roster: nothing is cached, or the cached error
 * replaces the roster with the full error notice.
 */
export function currentRoster(queryClient: QueryClient, queryKey: QueryKey) {
  const state =
    queryClient.getQueryState<InfiniteData<ListMembersResponse>>(queryKey);
  const data = usableQueryData(state);
  if (data === undefined) return undefined;
  return { members: flattenMembers(data) };
}

export function displayName(member: Member): string {
  return member.displayName || member.userId;
}

export function memberIdentity(member: Member): string {
  const name = displayName(member);
  return name === member.userId ? name : `${name} (${member.userId})`;
}
