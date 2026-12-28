// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { expect, test } from "@rstest/core";
import { blocksProduct } from "./access.ts";

test("hides a product on a denied request and on a failed access check of any product", () => {
  expect(blocksProduct(new ConnectError("denied", Code.PermissionDenied))).toBe(
    true,
  );
  expect(
    blocksProduct(
      new ConnectError("organization directory unavailable", Code.Unavailable),
    ),
  ).toBe(true);
  expect(
    blocksProduct(
      new ConnectError(
        "The membership cannot be checked right now. Try again in a moment.",
        Code.Unavailable,
      ),
    ),
  ).toBe(true);
});

test.each([
  ["SandCrew GetAgentOptions", "agent options unavailable"],
  ["SandCrew SendMessage", "response lost"],
  ["SandCrew WatchSession", "stream unavailable"],
  ["Gateway ListInstallations", "installation state unavailable"],
  ["SandFlow StartRun", "response lost"],
  ["token refresh", "Token refresh unavailable"],
])("keeps the product mounted on a transient %s failure", (_name, message) => {
  expect(blocksProduct(new ConnectError(message, Code.Unavailable))).toBe(
    false,
  );
});

test("keeps the product mounted on other failures", () => {
  expect(blocksProduct(new ConnectError("slow", Code.DeadlineExceeded))).toBe(
    false,
  );
  expect(blocksProduct(new ConnectError("bad", Code.Internal))).toBe(false);
  expect(blocksProduct(new Error("network"))).toBe(false);
});
