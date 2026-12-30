// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { expect, test } from "@rstest/core";

test("only hashed bundle directories opt into immutable caching", () => {
  const headers = readFileSync(
    new URL("../public/_headers", import.meta.url),
    "utf8",
  );
  const rules = headers
    .split(/\n(?=\/)/)
    .filter((rule) => /cache-control:/i.test(rule));
  const policy = "Cache-Control: public, max-age=31536000, immutable";
  expect(rules.map((rule) => rule.trim())).toEqual([
    `/static/js/*.js\n  ${policy}`,
    `/static/css/*.css\n  ${policy}`,
  ]);
});
