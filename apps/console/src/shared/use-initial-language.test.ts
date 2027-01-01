// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import { useInitialLanguage } from "./use-initial-language.ts";

afterEach(cleanup);

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  // Workaround: the console tsconfig lib lacks Promise.withResolvers.
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

test("returns the loaded value and loads once across rerenders", async () => {
  const result = deferred<string | undefined>();
  const load = rs.fn(() => result.promise);
  const view = renderHook(() => useInitialLanguage(load, () => {}));
  expect(view.result.current).toBeUndefined();

  await act(async () => {
    result.resolve("en");
    await result.promise;
  });
  expect(view.result.current).toBe("en");

  view.rerender();
  expect(load).toHaveBeenCalledTimes(1);
});

test("calls the latest onReset when the load rejects", async () => {
  const result = deferred<string | undefined>();
  const first = rs.fn();
  const second = rs.fn();
  const view = renderHook(
    ({ onReset }) => useInitialLanguage(() => result.promise, onReset),
    { initialProps: { onReset: first } },
  );
  view.rerender({ onReset: second });

  await act(async () => {
    result.reject(new Error("failed"));
    await result.promise.catch(() => {});
  });
  expect(first).not.toHaveBeenCalled();
  expect(second).toHaveBeenCalledTimes(1);
});

test("ignores a rejection that arrives after unmount", async () => {
  const result = deferred<string | undefined>();
  const onReset = rs.fn();
  const view = renderHook(() =>
    useInitialLanguage(() => result.promise, onReset),
  );
  view.unmount();

  await act(async () => {
    result.reject(new Error("failed"));
    await result.promise.catch(() => {});
  });
  expect(onReset).not.toHaveBeenCalled();
});
