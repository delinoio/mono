// SPDX-License-Identifier: Apache-2.0
import { useEffect, useReducer } from "react";
import { isZeroTime } from "./format";

// The time of an API timestamp. An unset one is a deadline that never passes.
export function deadline(value: unknown) {
  return isZeroTime(value) ? Infinity : Date.parse(String(value));
}

// Returns the render time, and renders again when the earliest of the later
// deadlines passes.
export function useRefreshAt(deadlines: readonly number[]) {
  const [, update] = useReducer((value: number) => value + 1, 0);
  const now = Date.now();
  let next = Infinity;
  for (const time of deadlines) {
    if (time > now && time < next) next = time;
  }

  useEffect(() => {
    if (next === Infinity) return;
    let timer: ReturnType<typeof setTimeout>;
    function schedule() {
      // Browser timeouts accept at most a signed 32-bit delay.
      timer = setTimeout(
        () => {
          if (Date.now() >= next) update();
          else schedule();
        },
        Math.min(Math.max(next - Date.now(), 0), 2 ** 31 - 1),
      );
    }
    schedule();
    return () => clearTimeout(timer);
  }, [next]);

  return now;
}
