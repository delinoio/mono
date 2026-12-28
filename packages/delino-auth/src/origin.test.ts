// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from "@rstest/core";
import { resolveOrigin } from "./origin.ts";

const FALLBACK = "https://fallback.example.test";
const resolve = (value: string | undefined) =>
  resolveOrigin("SETTING", value, FALLBACK);

describe("resolveOrigin", () => {
  it.each([undefined, "", " \t\n", "\u00a0"])(
    "uses the fallback for the blank value %j",
    (value) => {
      expect(resolve(value)).toBe(FALLBACK);
    },
  );

  it.each([
    ["\u00a0https://api.example.test/\u00a0", "https://api.example.test"],
    ["HTTP://[::1]:8080", "http://[::1]:8080"],
  ])("normalizes %j", (value, origin) => {
    expect(resolve(value)).toBe(origin);
  });

  it.each([
    ["not a url", "is not a valid URL"],
    ["https://user@api.test", "must not contain credentials"],
    ["ftp://api.test", "must use http or https"],
    ["https://api.test/path", "must be an origin without"],
    ["https://api.test/a/..", "must be an origin without"],
    ["https:api.test", "must be an origin without"],
    ["https://api.test\\", "must be an origin without"],
    ["https://api.test?", "must be an origin without"],
    ["https://@api.test", "must use an authority without @"],
    ["https://ap\ti.test", "must use an authority without @"],
    ["https://ap\ni.test", "must use an authority without @"],
    // The URL parser strips a trailing C0 control character, which would hide
    // the empty port.
    ["https://api.test:\u0000", "must use an authority without @"],
    ["https://api.test:\u001f", "must use an authority without @"],
    ["https://[::1]:\u0001", "must use an authority without @"],
    ["https://api.test\u0001", "must use an authority without @"],
    ["https://api.test:", "must specify a port after the colon"],
  ])("rejects %j and names the setting", (value, reason) => {
    expect(() => resolve(value)).toThrow(`SETTING ${reason}`);
  });
});
