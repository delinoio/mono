// SPDX-License-Identifier: Apache-2.0
import { useEffect, useState } from "react";

const WALL_CLOCK_RECHECK_MS = 60_000;

/**
 * Tracks whether the wall clock has reached a deadline, so that a view that
 * stays open changes at that time. A missing deadline is never reached.
 *
 * `check` reads the clock again, renders the view when the deadline has passed
 * and returns the result. An action uses it, because a background tab can
 * delay the timer.
 */
export function useDeadline(deadline: number | undefined): {
  passed: boolean;
  check: () => boolean;
} {
  const [, setChecks] = useState(0);
  const passed = deadline !== undefined && Date.now() >= deadline;
  const check = () => {
    if (deadline === undefined || Date.now() < deadline) return false;
    setChecks((checks) => checks + 1);
    return true;
  };
  useEffect(() => {
    if (deadline === undefined || passed) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const wait = () => {
      clearTimeout(timer);
      const left = deadline - Date.now();
      if (left <= 0) {
        setChecks((checks) => checks + 1);
        return;
      }
      // Limit the wait in case the wall clock jumps across the deadline.
      timer = setTimeout(wait, Math.min(left, WALL_CLOCK_RECHECK_MS));
    };
    wait();
    document.addEventListener("visibilitychange", wait);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", wait);
    };
  }, [deadline, passed]);
  return { passed, check };
}
