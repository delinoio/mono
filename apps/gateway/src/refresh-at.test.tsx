// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import { deadline, useRefreshAt } from "./refresh-at";

afterEach(() => {
  cleanup();
  rs.useRealTimers();
});

const now = Date.parse("2026-12-30T00:00:00Z");

test("an unset time is a deadline that never passes", () => {
  expect(deadline(undefined)).toBe(Infinity);
  expect(deadline("0001-01-01T00:00:00Z")).toBe(Infinity);
  expect(deadline("2026-12-30T00:00:00Z")).toBe(now);
});

test("the hook renders again at each later deadline, also beyond one browser timeout", () => {
  rs.useFakeTimers({ now, toFake: ["Date", "setTimeout", "clearTimeout"] });
  // The second deadline is further than the signed 32-bit delay of a timeout.
  const near = now + 1000;
  const far = now + 2 ** 31 + 5000;
  let renders = 0;
  const { result } = renderHook(() => {
    renders++;
    return useRefreshAt([Infinity, far, now - 1, near, NaN]);
  });
  expect(result.current).toBe(now);

  act(() => rs.advanceTimersByTime(999));
  expect(renders).toBe(1);
  act(() => rs.advanceTimersByTime(1));
  expect(result.current).toBe(near);
  expect(renders).toBe(2);

  act(() => rs.advanceTimersByTime(far - near - 1));
  expect(renders).toBe(2);
  act(() => rs.advanceTimersByTime(1));
  expect(result.current).toBe(far);
  expect(renders).toBe(3);
});
