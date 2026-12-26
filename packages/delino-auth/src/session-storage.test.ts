// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { canReadLogtoSession } from "./index.ts";

afterEach(() => {
  rs.restoreAllMocks();
  window.localStorage.clear();
});

test("reads the SDK's ID token key without changing it", () => {
  window.localStorage.setItem("logto:app:idToken", "token");
  const read = rs.spyOn(window.localStorage, "getItem");
  expect(canReadLogtoSession("app", "idToken")).toBe(true);
  expect(read).toHaveBeenCalledWith("logto:app:idToken");
  expect(window.localStorage.getItem("logto:app:idToken")).toBe("token");
});

test("an empty store is readable", () => {
  expect(canReadLogtoSession("app", "idToken")).toBe(true);
});

test("a rejected read is not readable", () => {
  rs.spyOn(window.localStorage, "getItem").mockImplementationOnce(() => {
    throw new DOMException("denied", "SecurityError");
  });
  expect(canReadLogtoSession("app", "idToken")).toBe(false);
});
