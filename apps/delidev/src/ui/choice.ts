// SPDX-License-Identifier: Apache-2.0
import { useState } from "react";
import { type ServicePages, usePageSearch } from "../queries.ts";

const PREFIX = "delidev.choice.";

const keyOf = (connectionId: string, name: string) =>
  `${PREFIX}${connectionId}.${name}`;

/** Reads what the user selected last, or `null`. */
export function readChoice(connectionId: string, name: string): string | null {
  try {
    return window.localStorage.getItem(keyOf(connectionId, name));
  } catch {
    return null;
  }
}

function writeChoice(connectionId: string, name: string, id: string | null) {
  const key = keyOf(connectionId, name);
  try {
    if (id === null) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, id);
  } catch {
    // The choice lasts until the screen closes.
  }
}

export interface Choice<T> {
  /** The entry of the route, of the last selection, or the first one. */
  selected: T | undefined;
  /** `true` while the entry can still be on a later page. */
  searching: boolean;
  /** The ID of the last selection, also when no entry has it. */
  storedId: string | null;
  /** Remembers a selection, or forgets it with `null`. */
  select: (id: string | null) => void;
}

/**
 * Selects the organization, project or zone that a screen shows.
 *
 * The route decides first. An entry of the route that does not exist selects
 * nothing, so that a screen never changes another resource than the link names.
 * The last selection is a convenience: without storage or without its entry,
 * the first entry is selected.
 */
export function useChoice<T>(
  connectionId: string,
  name: string,
  view: ServicePages<T>,
  idOf: (entry: T) => string,
  routedId?: string,
): Choice<T> {
  const [storedId, setStoredId] = useState(() =>
    readChoice(connectionId, name),
  );
  const entries = view.data;
  const wanted = routedId ?? storedId;
  const found =
    wanted === null
      ? undefined
      : entries?.find((entry) => idOf(entry) === wanted);
  const searching = usePageSearch(view, wanted !== null && !found);
  const useFirst = routedId === undefined && !searching;
  return {
    selected: found ?? (useFirst ? entries?.[0] : undefined),
    searching,
    storedId,
    select: (id) => {
      setStoredId(id);
      writeChoice(connectionId, name, id);
    },
  };
}

/** Forgets the choices of a deleted connection. */
export function forgetChoices(connectionId: string): void {
  try {
    const { localStorage } = window;
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(keyOf(connectionId, ""))) {
        localStorage.removeItem(key);
      }
    }
  } catch {
    // Without storage, there is nothing to forget.
  }
}
