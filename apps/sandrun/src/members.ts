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
import { type InfiniteData, useInfiniteQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { MAX_PAGE_SIZE } from "./api.ts";

const pageTokensByFetch = new WeakMap<AbortSignal, Set<string>>();

function refetchUnlessLaterPageFailed(query: {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
  };
}): boolean {
  // Keep a failed continuation available for manual retry when the user
  // switches views, focuses the window or reconnects.
  return !(
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}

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
    async queryFn(context) {
      const { client, pageParam, queryKey, signal } = context;
      let pageTokens = pageTokensByFetch.get(signal);
      if (pageTokens === undefined) {
        // React Query shares one signal across the pages of a fetch. A
        // continuation starts with the cached prefix. A refresh starts over.
        const cached = pageParam
          ? client.getQueryData<InfiniteData<ListMembersResponse, string>>(
              queryKey,
            )
          : undefined;
        pageTokens = new Set(cached?.pageParams);
        pageTokensByFetch.set(signal, pageTokens);
      }
      const page = await options.queryFn(context);
      if (pageParam) pageTokens.add(pageParam);
      if (page.nextPageToken && pageTokens.has(page.nextPageToken)) {
        throw new ConnectError(
          "member roster repeated a page token",
          Code.Internal,
        );
      }
      return page;
    },
    refetchOnMount: refetchUnlessLaterPageFailed,
    refetchOnWindowFocus: refetchUnlessLaterPageFailed,
    refetchOnReconnect: refetchUnlessLaterPageFailed,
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
