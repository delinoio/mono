// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { formatCompactTokens } from "./format";

test.each([
  [500, "500"],
  [1_500, "2K"],
  [999_499, "999K"],
  [999_500, "1.0M"],
  [999_999, "1.0M"],
  [1_000_000, "1.0M"],
])("%i tokens read %s", (value, text) => {
  expect(formatCompactTokens(value)).toBe(text);
});

test.each([0, -1, Number.NaN, "1500"])("%s has no token count", (value) => {
  expect(formatCompactTokens(value)).toBe("—");
});
