// SPDX-License-Identifier: Apache-2.0
import { expect } from "@rstest/core";
import { css, findAtRuleBlock } from "./stylesheet-source.ts";

export const forcedColorsMedia = "@media (forced-colors: active)";

export function forcedColorsStyles(): string {
  const body = findAtRuleBlock(css, forcedColorsMedia);
  expect(body).not.toBeNull();
  return body ?? "";
}
