// SPDX-License-Identifier: Apache-2.0
import { useEffect } from "react";

/** Joins the active page and the app or product in the browser tab title. */
export function pageTitle(page: string, product: string) {
  return `${page} · ${product}`;
}

/** Sets the browser tab title while the current page is shown. */
export function useDocumentTitle(title: string | undefined) {
  useEffect(() => {
    if (title !== undefined) document.title = title;
  }, [title]);
}

/** Sets the browser tab title for a rendered branch. */
export function DocumentTitle({ title }: { title: string | undefined }) {
  useDocumentTitle(title);
  return null;
}
