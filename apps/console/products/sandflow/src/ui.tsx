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
    // Cancel even the initial read. A response begun before an action can
    // otherwise replace a newer result while React Query reuses the request.
    await client.cancelQueries();
    await client.invalidateQueries();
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
