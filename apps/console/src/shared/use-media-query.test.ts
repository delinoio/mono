// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import {
  COARSE_OR_COMPACT_QUERY,
  shouldAutoFocus,
  useMediaQuery,
} from "./use-media-query.ts";

afterEach(cleanup);

test.each(["addEventListener", "addListener"])(
  "follows changes through %s and unsubscribes on unmount",
  (method) => {
    let matches = false;
    const listeners = new Set<() => void>();
    const add = (listener: () => void) => listeners.add(listener);
    const remove = (listener: () => void) => listeners.delete(listener);
    const subscription =
      method === "addEventListener"
        ? {
            addEventListener: (_type: string, listener: () => void) =>
              add(listener),
            removeEventListener: (_type: string, listener: () => void) =>
              remove(listener),
          }
        : { addListener: add, removeListener: remove };
    using _matchMedia = rs.spyOn(window, "matchMedia").mockImplementation(
      (query: string) =>
        ({
          get matches() {
            return matches;
          },
          media: query,
          ...subscription,
        }) as unknown as MediaQueryList,
    );

    const view = renderHook(() => useMediaQuery("(max-width: 760px)"));
    expect(view.result.current).toBe(false);

    act(() => {
      matches = true;
      for (const listener of listeners) listener();
    });
    expect(view.result.current).toBe(true);

    view.unmount();
    expect(listeners.size).toBe(0);
  },
);

test("shouldAutoFocus is disabled only when the compact or coarse query matches", () => {
  let matches = false;
  using _matchMedia = rs.spyOn(window, "matchMedia").mockImplementation(
    (query: string) =>
      ({
        get matches() {
          return query === COARSE_OR_COMPACT_QUERY && matches;
        },
        media: query,
      }) as unknown as MediaQueryList,
  );

  expect(shouldAutoFocus()).toBe(true);
  matches = true;
  expect(shouldAutoFocus()).toBe(false);
});

test("shouldAutoFocus is enabled where matchMedia is missing", () => {
  const descriptor = Object.getOwnPropertyDescriptor(window, "matchMedia");
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    value: undefined,
  });
  try {
    expect(shouldAutoFocus()).toBe(true);
  } finally {
    if (descriptor) Object.defineProperty(window, "matchMedia", descriptor);
    else Reflect.deleteProperty(window, "matchMedia");
  }
});
