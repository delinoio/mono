// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  billingReturnPath,
  type PaddleJS,
  startCheckout,
} from "./paddle-checkout.tsx";

const account = "3b897ffd-6acd-4ced-ad87-d74c9380376f";
const query = `_ptxn=txn_01h12345678901234567890123&account=${account}`;
afterEach(() => {
  rs.useRealTimers();
});

function fixture() {
  const calls: string[] = [];
  let callback: ((event: { name: string }) => void) | undefined;
  const paddle: PaddleJS = {
    Environment: {
      set(env) {
        calls.push(env);
      },
    },
    Initialize({ token, checkout, eventCallback }) {
      calls.push(token, checkout.settings.locale);
      callback = eventCallback;
    },
  };
  const fail = () => calls.push("failed");
  const leave = (path: string) => calls.push(path);
  return {
    calls,
    fail,
    leave,
    emit: (name: string) => callback?.({ name }),
    load: async () => paddle,
  };
}

test.each(["checkout.completed", "checkout.closed"])(
  "returns once on %s",
  async (event) => {
    rs.useFakeTimers();
    const f = fixture();
    const open = () =>
      startCheckout(
        "test_abc",
        "en",
        new URLSearchParams(query + "&locale=pt-BR"),
        f.fail,
        f.leave,
        f.load,
      );
    open()();
    open();
    await rs.advanceTimersByTimeAsync(0);
    expect(f.calls).toEqual(["sandbox", "test_abc", "pt-BR"]);
    f.emit("checkout.loaded");
    f.emit("checkout.payment.failed");
    await rs.advanceTimersByTimeAsync(31_000);
    expect(f.calls).toHaveLength(3);
    f.emit(event);
    f.emit("checkout.closed");
    expect(f.calls).toEqual([
      "sandbox",
      "test_abc",
      "pt-BR",
      `/billing/${account}`,
    ]);
  },
);

test("uses the live environment and selected language, and reports checkout errors", async () => {
  rs.useFakeTimers();
  const f = fixture();
  startCheckout(
    "live_abc",
    "ko",
    new URLSearchParams(query + "&locale=unknown"),
    f.fail,
    f.leave,
    f.load,
  );
  await rs.advanceTimersByTimeAsync(0);
  f.emit("checkout.error");
  f.emit("checkout.closed");
  expect(f.calls).toEqual(["live_abc", "ko", "failed"]);
});
test.each(["", "account=https://example.com", "account=..%2Fsettings"])(
  "does not accept a return URL from %s",
  (params) => {
    expect(billingReturnPath(new URLSearchParams(params))).toBe("/billing");
  },
);
test.each(["", "_ptxn=invalid", query + "&_ptxn=txn_other"])(
  "rejects an invalid transaction query %s",
  async (params) => {
    rs.useFakeTimers();
    const f = fixture();
    startCheckout(
      "test_abc",
      "en",
      new URLSearchParams(params),
      f.fail,
      f.leave,
      f.load,
    );
    await rs.advanceTimersByTimeAsync(0);
    expect(f.calls).toEqual(["failed"]);
  },
);
test("handles missing configuration, load failure and a silent SDK", async () => {
  rs.useFakeTimers();
  const f = fixture();
  const params = new URLSearchParams(query);
  startCheckout(undefined, "en", params, f.fail, f.leave, f.load);
  startCheckout("live_abc", "en", params, f.fail, f.leave, async () => {
    throw new Error("offline");
  });
  startCheckout("live_abc", "en", params, f.fail, f.leave, f.load);
  await rs.advanceTimersByTimeAsync(31_000);
  expect(f.calls.filter((item) => item === "failed")).toHaveLength(3);
  f.emit("checkout.completed");
  expect(f.calls).not.toContain(`/billing/${account}`);
});
