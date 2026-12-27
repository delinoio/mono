// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { readConsoleConfig } from "./config.ts";

test("each build mode has its own default API origin", () => {
  expect(readConsoleConfig({}, { production: true })).toEqual({
    apiOrigin: "https://gateway.api.delino.io",
    logto: undefined,
  });
  expect(readConsoleConfig({}, { production: false }).apiOrigin).toBe(
    "http://127.0.0.1:18800",
  );
});

test("sign-in needs both Logto settings", () => {
  const PUBLIC_LOGTO_ENDPOINT = "https://login.example/";
  const production = { production: true };
  expect(
    readConsoleConfig({ PUBLIC_LOGTO_ENDPOINT }, production).logto,
  ).toBeUndefined();
  expect(
    readConsoleConfig(
      { PUBLIC_LOGTO_ENDPOINT, PUBLIC_LOGTO_APP_ID: " app " },
      production,
    ).logto,
  ).toEqual({ endpoint: "https://login.example", appId: "app" });
});

test.each([
  "gateway",
  "ftp://api.example",
  "https://user@api.example",
  "https://api.example/path",
  "https://api.example?q",
  "https://api.example:",
])("rejects the origin %s", (PUBLIC_API_ORIGIN) => {
  expect(() =>
    readConsoleConfig({ PUBLIC_API_ORIGIN }, { production: true }),
  ).toThrow("PUBLIC_API_ORIGIN");
});
