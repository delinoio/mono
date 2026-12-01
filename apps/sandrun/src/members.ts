// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import {
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import {
  type Member,
  MemberService,
} from "@delino/sandrun-protos/v1/member_pb";
import { useInfiniteQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { MAX_PAGE_SIZE } from "./api.ts";
import {
  refetchUnlessContinuationFailed,
  rejectRepeatedPageToken,
} from "./complete-list-pagination.ts";

const memberRosterCycleError = new ConnectError(
  "member roster repeated a page token",
  Code.Internal,
);

/** The shared roster for one organization. */
export function useMembers(organizationId: string) {
  const transport = useTransport();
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

  const members = useMemo(() => {
    const byUserId = new Map<string, Member>();
    for (const page of data?.pages ?? []) {
      for (const member of page.members) byUserId.set(member.userId, member);
    }
    return [...byUserId.values()];
  }, [data]);

  return {
    members,
    hasData: data !== undefined,
    query,
  };
}

export function displayName(member: Member): string {
  return member.displayName || member.userId;
}

export function memberIdentity(member: Member): string {
  const name = displayName(member);
  return name === member.userId ? name : `${name} (${member.userId})`;
}
