// SPDX-License-Identifier: Apache-2.0
import { useEffect, useLayoutEffect, useState } from "react";

const CLOCK_TICK_MS = 15_000;

/**
 * Returns the current time in milliseconds, refreshed every 15 seconds. When
 * `dataKey` changes, the clock moves to the time the new data renders, so a
 * slow initial load is included in the first queue wait.
 */
export function useQueueWaitClock(dataKey?: unknown): number {
  const [now, setNow] = useState(() => Date.now());
  // Update before paint so the stale mount time never reaches the screen.
  useLayoutEffect(() => {
    setNow(Date.now());
  }, [dataKey]);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), CLOCK_TICK_MS);
    return () => clearInterval(timer);
  }, []);
  return now;
}
