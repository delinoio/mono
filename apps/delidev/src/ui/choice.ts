// SPDX-License-Identifier: Apache-2.0
import { useState } from "react";

const PREFIX = "delidev.choice.";

/**
 * Remembers which organization, project or zone the user looked at. It is a
 * convenience only: without storage, the first entry is selected.
 */
export function useChoice<T>(
  connectionId: string,
  name: string,
  entries: readonly T[] | undefined,
  idOf: (entry: T) => string,
): [selected: T | undefined, select: (id: string) => void] {
  const key = `${PREFIX}${connectionId}.${name}`;
  const [id, setId] = useState(() => {
    try {
      return window.localStorage.getItem(key);
    } catch {
      return null;
    }
  });
  const selected = entries?.find((entry) => idOf(entry) === id) ?? entries?.[0];
  return [
    selected,
    (next) => {
      setId(next);
      try {
        window.localStorage.setItem(key, next);
      } catch {
        // The choice lasts until the screen closes.
      }
    },
  ];
}

/** Forgets the choices of a deleted connection. */
export function forgetChoices(connectionId: string): void {
  try {
    const { localStorage } = window;
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(`${PREFIX}${connectionId}.`)) {
        localStorage.removeItem(key);
      }
    }
  } catch {
    // Without storage, there is nothing to forget.
  }
}
