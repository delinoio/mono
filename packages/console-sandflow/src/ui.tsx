// SPDX-License-Identifier: Apache-2.0
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useQueryClient } from "@tanstack/react-query";
import { useI18n } from "./i18n.ts";

export function useRefresh() {
  const client = useQueryClient();
  return async () => {
    // Cancel even the initial read. A response begun before an action can
    // otherwise replace a newer result while React Query reuses the request.
    await client.cancelQueries();
    await client.invalidateQueries();
  };
}

export function Problem({ error }: { error: Error | null }) {
  return error ? <p role="alert">{error.message}</p> : null;
}

export function DateTime({ value }: { value?: Timestamp }) {
  const { lang } = useI18n();
  if (!value) return null;
  const date = timestampDate(value);
  return (
    <time dateTime={date.toISOString()}>
      {date.toLocaleString(lang, { dateStyle: "medium", timeStyle: "medium" })}
    </time>
  );
}

export function isJson(text: string) {
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

interface Page {
  nextPageToken: string;
}
export const pagination = {
  pageParamKey: "pageToken" as const,
  getNextPageParam: (last: Page, pages: Page[]) =>
    last.nextPageToken &&
    !pages.slice(0, -1).some((p) => p.nextPageToken === last.nextPageToken)
      ? last.nextPageToken
      : undefined,
};

interface PageList {
  hasNextPage: boolean;
  isFetching: boolean;
  fetchNextPage(): Promise<unknown>;
}

export function More({ list }: { list: PageList }) {
  const { t } = useI18n();
  return list.hasNextPage ? (
    <button
      type="button"
      disabled={list.isFetching}
      onClick={() => void list.fetchNextPage()}
    >
      {t("more")}
    </button>
  ) : null;
}
