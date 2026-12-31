// SPDX-License-Identifier: Apache-2.0
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useQueryClient } from "@tanstack/react-query";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "./i18n.ts";

const compactViewportQuery = "(max-width: 900px)";
const suppressAutoFocusQuery = "(max-width: 760px), (pointer: coarse)";

export function shouldAutoFocus(): boolean {
  if (
    typeof window === "undefined" ||
    typeof window.matchMedia !== "function"
  ) {
    return true;
  }
  return !window.matchMedia(suppressAutoFocusQuery).matches;
}

export function useCompactViewport(): boolean {
  const [compact, setCompact] = useState(() =>
    typeof window !== "undefined" && typeof window.matchMedia === "function"
      ? window.matchMedia(compactViewportQuery).matches
      : false,
  );
  useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const query = window.matchMedia(compactViewportQuery);
    setCompact(query.matches);
    const onChange = (event: MediaQueryListEvent) => setCompact(event.matches);
    query.addEventListener?.("change", onChange);
    return () => query.removeEventListener?.("change", onChange);
  }, []);
  return compact;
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
export function useResume(visible: boolean, refetch: () => unknown) {
  const hidden = useRef(false);
  useEffect(() => {
    if (!visible) hidden.current = true;
    else if (hidden.current) {
      hidden.current = false;
      void refetch();
    }
  }, [visible, refetch]);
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
    <Button
      type="button"
      variant={ButtonVariant.Secondary}
      size={ButtonSize.Small}
      disabled={list.isFetching}
      onClick={() => void list.fetchNextPage()}
    >
      {t("more")}
    </Button>
  ) : null;
}
