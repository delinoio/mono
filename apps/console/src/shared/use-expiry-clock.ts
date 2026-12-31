// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";

/**
 * The longest delay that `setTimeout` accepts. A larger value fires at once,
 * so a far expiry is reached in several steps.
 */
const MAX_TIMER_MS = 2 ** 31 - 1;
/** Fires slightly after the expiry, so the clock reads past it. */
const EXPIRY_MARGIN_MS = 50;

/**
 * Returns the current time in milliseconds and advances it when the nearest
 * future expiry in `expiries` passes. With no future expiry it sets no timer.
 */
export function useExpiryClock(expiries: readonly number[]): number {
  const [now, setNow] = useState(() => Date.now());
  let nextExpiry: number | undefined;
  for (const expiry of expiries) {
    if (expiry > now && (nextExpiry === undefined || expiry < nextExpiry)) {
      nextExpiry = expiry;
    }
  }
  // `now` is a dependency, so that every tick arms the next timer, also when
  // a far expiry needed several steps.
  useEffect(() => {
    if (nextExpiry === undefined) return;
    const delay = Math.min(
      Math.max(nextExpiry - Date.now(), 0) + EXPIRY_MARGIN_MS,
      MAX_TIMER_MS,
    );
    const timer = setTimeout(() => setNow(Date.now()), delay);
    return () => clearTimeout(timer);
  }, [nextExpiry, now]);
  return now;
}
