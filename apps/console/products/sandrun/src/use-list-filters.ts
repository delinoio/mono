// SPDX-License-Identifier: Apache-2.0
import { useRouter } from "./router.tsx";

/** The query parameters that hold the list filters of a page. */
export enum FilterParam {
  Kind = "kind",
  State = "state",
  Profile = "profile",
  Ended = "ended",
}

/**
 * The list filters of the current page. They live in the query of the address,
 * not in the page, so browser Back and Forward restore them with their history
 * entry. A change replaces the current entry and adds none. A navigation from
 * the console opens a list without filters.
 */
export function useListFilters() {
  const { search, navigate } = useRouter();
  const params = new URLSearchParams(search);
  return {
    read: (param: FilterParam) => params.get(param) ?? undefined,
    /** A choice that the page does not offer reads as no filter. */
    readChoice: (param: FilterParam, choices: readonly number[]) => {
      const value = params.get(param);
      return choices.some((choice) => String(choice) === value)
        ? (value ?? undefined)
        : undefined;
    },
    /** Sets each named filter; `undefined` or an empty value removes it. */
    write: (changes: Partial<Record<FilterParam, string | undefined>>) => {
      const url = new URL(window.location.href);
      for (const [param, value] of Object.entries(changes)) {
        if (value) url.searchParams.set(param, value);
        else url.searchParams.delete(param);
      }
      navigate(url.pathname + url.search + url.hash, {
        replace: true,
        preserveScroll: true,
      });
    },
  };
}
