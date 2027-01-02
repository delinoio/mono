// SPDX-License-Identifier: Apache-2.0
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useEffect, useRef } from "react";
import { nextPageTokenUnlessRepeated } from "../../../src/shared/pagination.ts";
import { useMediaQuery } from "../../../src/shared/use-media-query.ts";
import { useI18n } from "./i18n.ts";

export { shouldAutoFocus } from "../../../src/shared/use-media-query.ts";

export function useCompactViewport(onMediaChange?: () => void): boolean {
  return useMediaQuery("(max-width: 900px)", onMediaChange);
}

export function useRefresh() {
  const client = useQueryClient();
  return async () => {
    // Remember pending "Load more" requests before cancelling them. A refresh
    // only reads pages that were already committed, so without this the
    // requested continuation would be lost.
    const continuations = client
      .getQueryCache()
      .findAll({
        predicate: (query) =>
          query.isActive() &&
          query.state.fetchStatus !== "idle" &&
          query.state.fetchMeta?.fetchMore?.direction === "forward",
      })
      .map((query) => query.queryKey);
    // Cancel even the initial read. A response begun before an action can
    // otherwise replace a newer result while React Query reuses the request.
    await client.cancelQueries();
    await client.invalidateQueries();
    // Reissue each requested continuation from the refreshed first page in the
    // background, so the action that started the refresh does not wait for it
    // and the owner does not need a second click.
    for (const queryKey of continuations) {
      const query = client.getQueryCache().find({ queryKey, exact: true });
      if (
        !query ||
        !query.isActive() ||
        query.state.status !== "success" ||
        query.state.fetchStatus !== "idle"
      )
        continue;
      void query
        .fetch(undefined, {
          cancelRefetch: false,
          meta: { fetchMore: { direction: "forward" } },
        })
        .catch(() => undefined);
    }
  };
}

// A hidden view stays mounted and does not poll. Read again when it returns.
// React Query reuses an unfinished initial read when the query has no data yet,
// so cancel that read before requesting current data.
export function useResume(
  visible: boolean,
  refetch: () => unknown,
  cancel: () => unknown,
) {
  const hidden = useRef(false);
  useEffect(() => {
    if (!visible) hidden.current = true;
    else if (hidden.current) {
      hidden.current = false;
      void (async () => {
        await cancel();
        await refetch();
      })();
    }
  }, [visible, refetch, cancel]);
}

export function Problem({ error }: { error: Error | null }) {
  return error ? <p role="alert">{error.message}</p> : null;
}

// A local clock repeats an hour when daylight saving time ends, so two
// instants can format to the same wall time. Compare offsets one day apart to
// detect a repeated local time and append its zone name or offset.
function localMilliseconds(date: Date) {
  return Date.UTC(
    date.getFullYear(),
    date.getMonth(),
    date.getDate(),
    date.getHours(),
    date.getMinutes(),
    date.getSeconds(),
    date.getMilliseconds(),
  );
}

function hasRepeatedLocalTime(date: Date) {
  const local = localMilliseconds(date);
  const offset = local - date.getTime();
  for (const day of [-1, 1]) {
    const probe = new Date(date.getTime() + day * 24 * 60 * 60 * 1000);
    const probeOffset = localMilliseconds(probe) - probe.getTime();
    if (probeOffset === offset) continue;
    const candidate = new Date(local - probeOffset);
    if (localMilliseconds(candidate) === local) return true;
  }
  return false;
}

function timeZoneName(lang: string, date: Date) {
  return new Intl.DateTimeFormat(lang, { timeZoneName: "short" })
    .formatToParts(date)
    .find((part) => part.type === "timeZoneName")?.value;
}

export function DateTime({ value }: { value?: Timestamp }) {
  const { lang } = useI18n();
  if (!value) return null;
  const date = timestampDate(value);
  const zone = hasRepeatedLocalTime(date)
    ? timeZoneName(lang, date)
    : undefined;
  return (
    <time dateTime={date.toISOString()}>
      {date.toLocaleString(lang, { dateStyle: "medium", timeStyle: "medium" })}
      {zone ? ` ${zone}` : ""}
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

export const pagination = {
  pageParamKey: "pageToken" as const,
  getNextPageParam: nextPageTokenUnlessRepeated,
};

interface PageList {
  hasNextPage: boolean;
  isFetching: boolean;
  fetchNextPage(): Promise<unknown>;
}

export function More({
  list,
  onMore,
}: {
  list: PageList;
  onMore?: () => void;
}) {
  const { t } = useI18n();
  return list.hasNextPage ? (
    <Button
      type="button"
      variant={ButtonVariant.Secondary}
      size={ButtonSize.Small}
      onClick={() => {
        onMore?.();
        return list.fetchNextPage();
      }}
    >
      {t("more")}
    </Button>
  ) : null;
}
