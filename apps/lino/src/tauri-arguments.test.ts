// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import {
  requestedTarget,
  tauriCommandIndex,
} from "../../delidev/tauri-arguments.mjs";

test("selects third-party notices for short Tauri target options", () => {
  const triple = "x86_64-apple-darwin";
  expect(tauriCommandIndex(["-v", "build"])).toBe(1);
  expect(tauriCommandIndex(["--verbose", "ios", "build"])).toBe(1);
  for (const args of [
    ["build", "-t", triple],
    ["build", `-t${triple}`],
    ["build", `-t=${triple}`],
    ["build", "-dt", triple],
    ["build", `--target=${triple}`],
    ["build", "--target", triple],
  ]) {
    expect(requestedTarget(args)).toBe(triple);
  }
  expect(requestedTarget(["build", "--", `-t${triple}`])).toBeUndefined();
  expect(requestedTarget(["build"])).toBeUndefined();
});
