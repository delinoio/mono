// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import test from "node:test";
import { parseCurlConfigValue } from "./fixture-curl-config.mjs";

test("reads quoted values with the escape rules of curl", () => {
  for (const [line, expected] of [
    ['data-binary = "@/tmp/plain/body.json"', "@/tmp/plain/body.json"],
    ['data-binary = "@/tmp/a b/body.json"', "@/tmp/a b/body.json"],
    ['data-binary = "@/tmp/a\\"b/body.json"', '@/tmp/a"b/body.json'],
    ['data-binary = "@/tmp/a\\\\b/body.json"', "@/tmp/a\\b/body.json"],
    ['data-binary = "@/tmp/a\\\\\\"b/body.json"', '@/tmp/a\\"b/body.json'],
    ['data-binary = "@/tmp/a\\\\nb/body.json"', "@/tmp/a\\nb/body.json"],
    ['data-binary = "@/tmp/a\\nb/body.json"', "@/tmp/a\nb/body.json"],
    ['data-binary = "@/tmp/a\\qb/body.json"', "@/tmp/aqb/body.json"],
  ]) {
    assert.equal(parseCurlConfigValue(`${line}\n`, "data-binary"), expected);
  }
});

test("ends a quoted value at the first unescaped double quote", () => {
  assert.equal(
    parseCurlConfigValue(
      'data-binary = "@/tmp/a"b/body.json"\n',
      "data-binary",
    ),
    "@/tmp/a",
  );
});

test("finds the named option and reports a missing one", () => {
  const config = 'url = "https://example.test/x"\nheader = "A: b"\n';
  assert.equal(parseCurlConfigValue(config, "url"), "https://example.test/x");
  assert.equal(parseCurlConfigValue(config, "data-binary"), undefined);
});
