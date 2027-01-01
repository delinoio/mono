// SPDX-License-Identifier: Apache-2.0
import type {
  InfiniteData,
  QueryFunction,
  QueryKey,
} from "@tanstack/react-query";

const pageTokensByFetch = new WeakMap<AbortSignal, Set<string>>();

export function rejectRepeatedPageToken<
  Page extends { nextPageToken: string },
  Key extends QueryKey,
>(queryPage: QueryFunction<Page, Key, string | undefined>, cycleError: Error) {
  return async (
    context: Parameters<QueryFunction<Page, Key, string | undefined>>[0],
  ): Promise<Page> => {
    const { client, pageParam, queryKey, signal } = context;
    let pageTokens = pageTokensByFetch.get(signal);
    if (pageTokens === undefined) {
      // React Query shares a signal across one fetch. A continuation starts
      // with the cached prefix. A refresh starts a new walk at the first page.
      const cached = pageParam
        ? client.getQueryData<InfiniteData<Page, string>>(queryKey)
        : undefined;
      pageTokens = new Set(cached?.pageParams);
      pageTokensByFetch.set(signal, pageTokens);
    }

    const page = await queryPage(context);
    if (pageParam) pageTokens.add(pageParam);
    if (page.nextPageToken && pageTokens.has(page.nextPageToken)) {
      throw cycleError;
    }
    return page;
  };
}

export function refetchUnlessContinuationFailed(query: {
  state: {
    status: string;
    fetchMeta: { fetchMore?: { direction: string } } | null;
  };
}): boolean {
  // Let manual retry request the failed page after a route change, window
  // focus or reconnect. An automatic refresh would restart at the first page.
  return !(
    query.state.status === "error" &&
    query.state.fetchMeta?.fetchMore?.direction === "forward"
  );
}
