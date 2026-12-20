// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { act, cleanup, renderHook } from "@testing-library/react";
import { StrictMode } from "react";
import { signOutToOrigin, useSignInOnEntry } from "./index.ts";

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  window.sessionStorage.clear();
});

function openApp() {
  const signIn = rs.fn(async () => {});
  const initialProps = {
    enabled: true,
    isAuthenticated: false,
    isLoading: true,
    storageUnavailable: false,
  };
  const view = renderHook(
    ({ enabled, ...session }) =>
      useSignInOnEntry({ ...session, signIn }, enabled),
    { initialProps, wrapper: StrictMode },
  );
  return {
    ...view,
    signIn,
    update: async (props: Partial<typeof initialProps> = {}) => {
      await act(async () =>
        view.rerender({ ...initialProps, isLoading: false, ...props }),
      );
    },
  };
}

test("waits for restoration and starts only once across renders", async () => {
  const app = openApp();
  expect(app.signIn).not.toHaveBeenCalled();
  await app.update();
  await app.update();
  expect(app.signIn).toHaveBeenCalledTimes(1);
  expect(app.result.current).toBe(false);
});

test("keeps the loading state until the automatic attempt settles", async () => {
  let finish!: () => void;
  const attempt = new Promise<void>((resolve) => {
    finish = resolve;
  });
  const signIn = rs.fn(() => attempt);
  const { result } = renderHook(
    () =>
      useSignInOnEntry(
        {
          isLoading: false,
          isAuthenticated: false,
          signIn,
        },
        true,
      ),
    { wrapper: StrictMode },
  );
  expect(result.current).toBe(true);
  expect(signIn).toHaveBeenCalledTimes(1);
  await act(async () => finish());
  expect(result.current).toBe(false);
});

test("does not reauthenticate after a restored user signs out", async () => {
  const app = openApp();
  await app.update({ isAuthenticated: true });
  await app.update();
  expect(app.signIn).not.toHaveBeenCalled();
});

test("does not start sign-in after leaving a callback while loading", async () => {
  const app = openApp();
  await app.update({ enabled: false, isLoading: true });
  await app.update();
  expect(app.signIn).not.toHaveBeenCalled();
});

test("stays signed out for the return from Logto only", async () => {
  const signOut = rs.fn(async () => {});
  await signOutToOrigin(signOut);
  expect(signOut).toHaveBeenCalledWith(window.location.origin);
  const returning = openApp();
  await returning.update();
  expect(returning.signIn).not.toHaveBeenCalled();
  returning.unmount();
  const fresh = openApp();
  await fresh.update();
  expect(fresh.signIn).toHaveBeenCalledTimes(1);
});

test("a rejected sign-out does not suppress the next entry", async () => {
  const failure = new Error("discovery failed");
  await expect(
    signOutToOrigin(async () => {
      throw failure;
    }),
  ).rejects.toBe(failure);
  const app = openApp();
  await app.update();
  expect(app.signIn).toHaveBeenCalledTimes(1);
});

test("leaves recovery to the app when local storage is blocked", async () => {
  const app = openApp();
  await app.update({ storageUnavailable: true });
  expect(app.signIn).not.toHaveBeenCalled();
  expect(app.result.current).toBe(false);
});

test("blocked session storage permits sign-out and skips automatic sign-in", async () => {
  rs.spyOn(window, "sessionStorage", "get").mockImplementation(() => {
    throw new Error("storage disabled");
  });
  const signOut = rs.fn(async () => {});
  await signOutToOrigin(signOut);
  expect(signOut).toHaveBeenCalledTimes(1);
  const app = openApp();
  await app.update();
  expect(app.signIn).not.toHaveBeenCalled();
});
