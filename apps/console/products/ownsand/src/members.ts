// SPDX-License-Identifier: Apache-2.0
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  useTransport,
} from "@connectrpc/connect-query";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import type { Member } from "@delino/ownsand-protos/v1/member_pb";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { useMemo } from "react";
import { type BoundaryQuery, isTerminalError } from "./components/ui.tsx";
import {
  type FollowedPages,
  FOLLOW_ALL_PAGES_OPTIONS,
  markContinuationRejections,
  useFollowAllPages,
} from "./pagination.ts";
import { uniqueRows } from "../../../src/shared/pagination.ts";

/** The members of one organization, as the members page and the settings show them. */
export interface MembersResult extends FollowedPages {
  /** Every member that the loaded pages hold, in the server's order. */
  members: Member[];
  /** Whether the first page is still loading. */
  isPending: boolean;
  /** Whether at least the first page is loaded, also after a failed refetch. */
  isLoaded: boolean;
  /** Whether a request of the entry is running now. */
  isFetching: boolean;
  /** Reads a member from the current cache for an action. */
  getCurrentMember: (userId: string) => Member | undefined;
  /** Reads every page again from the first one. */
  refetch: () => Promise<unknown>;
}

/**
 * Reads every page of `ListMembers` of an organization into one cached list.
 *
 * The control plane caps a page at 200 members and returns a continuation
 * token while a page is full, so the hook follows the token until the
 * response has none. The members page and the ownership transfer of the
 * settings page both call it, so they share one React Query entry and one
 * set of requests; the entry is an infinite query of the `MemberService`, so
 * `invalidateServices(MemberService)` refetches it from the first page. A
 * failed later-page request stops the loop. See `useFollowAllPages` for
 * how transient and terminal errors affect the list.
 */
export function useMembers(organizationId: string): MembersResult {
  const queryClient = useQueryClient();
  const transport = useTransport();
  const input = { organizationId, pageSize: 200, pageToken: "" };
  const schema = MemberService.method.listMembers;
  const options = createInfiniteQueryOptions(schema, input, {
    ...FOLLOW_ALL_PAGES_OPTIONS,
    transport,
  });
  const query = useInfiniteQuery({
    ...options,
    ...FOLLOW_ALL_PAGES_OPTIONS,
    queryFn: markContinuationRejections(
      options.queryFn,
      options.initialPageParam,
    ),
  });
  const pages = useFollowAllPages(query);
  const { data } = query;

  // A membership change between two page requests can repeat a member on the
  // boundary; keep one row for each.
  const members = useMemo(
    () =>
      uniqueRows(
        data?.pages,
        (page) => page.members,
        (m) => m.userId,
      ),
    [data],
  );

  return {
    members,
    isPending: query.isPending,
    isLoaded: data !== undefined,
    isFetching: query.isFetching,
    ...pages,
    getCurrentMember: (userId) => {
      // An action can run after the cache changes and before React updates the UI.
      const state = queryClient.getQueryState(
        createConnectQueryKey({
          schema,
          input,
          transport,
          cardinality: "infinite",
          pageParamKey: FOLLOW_ALL_PAGES_OPTIONS.pageParamKey,
        }),
      );
      if (isTerminalError(state?.error)) return undefined;
      const cachedPages = state?.data?.pages;
      if (cachedPages === undefined) return undefined;
      // As in uniqueRows, the last occurrence wins across and within pages.
      for (
        let pageIndex = cachedPages.length - 1;
        pageIndex >= 0;
        pageIndex--
      ) {
        const { members } = cachedPages[pageIndex]!;
        for (let rowIndex = members.length - 1; rowIndex >= 0; rowIndex--) {
          const member = members[rowIndex]!;
          if (member.userId === userId) return member;
        }
      }
      return undefined;
    },
    refetch: () => query.refetch(),
  };
}

/**
 * Uses the full-list error for the members `QueryBoundary`.
 */
export function membersBoundary(
  result: MembersResult,
): BoundaryQuery<Member[]> {
  return {
    data: result.isLoaded ? result.members : undefined,
    error: result.error,
    isPending: result.isPending,
    isFetching: result.isFetching,
    refetch: result.refetch,
  };
}
