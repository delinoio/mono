// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { AuthMode, readConsoleConfig } from "./config.ts";

const MALFORMED_ENDPOINTS = ["not-a-url", "https://login.example/path"];
const APP_IDS = [undefined, "", "   ", "app"];

describe("Logto endpoint validation", () => {
  test.each(
    MALFORMED_ENDPOINTS.flatMap((endpoint) =>
      APP_IDS.flatMap((appId) =>
        [true, false].map((production) => ({ endpoint, appId, production })),
      ),
    ),
  )(
    "rejects the endpoint $endpoint with the app ID $appId (production: $production)",
    ({ endpoint, appId, production }) => {
      expect(() =>
        readConsoleConfig(
          { PUBLIC_LOGTO_ENDPOINT: endpoint, PUBLIC_LOGTO_APP_ID: appId },
          { production },
        ),
      ).toThrow("PUBLIC_LOGTO_ENDPOINT");
    },
  );

  test.each([true, false])(
    "an incomplete valid registration has no Logto settings (production: %s)",
    (production) => {
      const endpointOnly = readConsoleConfig(
        { PUBLIC_LOGTO_ENDPOINT: "https://login.example" },
        { production },
      );
      const blankAppId = readConsoleConfig(
        {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example",
          PUBLIC_LOGTO_APP_ID: "  ",
        },
        { production },
      );
      const appIdOnly = readConsoleConfig(
        { PUBLIC_LOGTO_APP_ID: "app" },
        { production },
      );
      const neither = readConsoleConfig({}, { production });
      for (const config of [endpointOnly, blankAppId, appIdOnly, neither]) {
        expect(config.authMode).toBe(AuthMode.Logto);
        expect(config.logto).toBeUndefined();
      }
    },
  );

  test("a complete registration gives the normalized origin and scopes", () => {
    expect(
      readConsoleConfig(
        {
          PUBLIC_LOGTO_ENDPOINT: " https://login.example/ ",
          PUBLIC_LOGTO_APP_ID: " app ",
          PUBLIC_LOGTO_SCOPES: "read:sandboxes ownsand:use",
        },
        { production: true },
      ).logto,
    ).toEqual({
      endpoint: "https://login.example",
      appId: "app",
      scopes: ["ownsand:use", "read:sandboxes"],
    });
  });

  test.each([
    "app\u0000id",
    "app\tid",
    "app\nid",
    "app\rid",
    "app\u007fid",
    "app\u0080id",
    "\u00e4pp",
    "app\u{1f600}",
    "app\u2028id",
  ])("rejects the malformed application ID %j", (appId) => {
    for (const production of [true, false]) {
      for (const endpoint of [undefined, "https://login.example"]) {
        expect(() =>
          readConsoleConfig(
            { PUBLIC_LOGTO_ENDPOINT: endpoint, PUBLIC_LOGTO_APP_ID: appId },
            { production },
          ),
        ).toThrow(
          new Error(
            "PUBLIC_LOGTO_APP_ID must be a valid OAuth client identifier: printable ASCII characters only",
          ),
        );
      }
    }
  });

  test.each([
    "abcdefghijklmnopqrstu",
    "app-1_2.3~4",
    "a b",
    "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~",
  ])("accepts the valid application ID %j unchanged", (appId) => {
    expect(
      readConsoleConfig(
        {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example",
          PUBLIC_LOGTO_APP_ID: appId,
        },
        { production: true },
      ).logto?.appId,
    ).toBe(appId);
  });

  test("the mock API keeps priority over a malformed application ID", () => {
    const config = readConsoleConfig(
      { PUBLIC_OWNSAND_MOCK_API: "true", PUBLIC_LOGTO_APP_ID: "\u00e4pp" },
      { production: false },
    );
    expect(config.authMode).toBe(AuthMode.Mock);
  });

  test("the mock API keeps priority over a malformed endpoint", () => {
    const env = {
      PUBLIC_OWNSAND_MOCK_API: "true",
      PUBLIC_LOGTO_ENDPOINT: "not-a-url",
    };
    const config = readConsoleConfig(env, { production: false });
    expect(config.authMode).toBe(AuthMode.Mock);
    expect(config.logto).toBeUndefined();
    expect(() => readConsoleConfig(env, { production: true })).toThrow(
      "PUBLIC_OWNSAND_MOCK_API must not be set for a production build",
    );
  });

  test.each([
    ["a double quote", 'read"sandboxes'],
    ["a backslash", "read\\sandboxes"],
    ["a control character", "read\u0007sandboxes"],
    ["a form feed", "read\fsandboxes"],
    ["a vertical tab", "read\vsandboxes"],
    ["a non-ASCII letter", "read:sandboxés"],
    ["a no-break space", "read:sandboxes\u00a0write:sandboxes"],
    ["an ideographic space", "read:sandboxes\u3000write:sandboxes"],
    ["a valid scope next to a malformed one", 'read:sandboxes bad"scope'],
  ])("rejects a scope with %s", (_name, scopes) => {
    for (const production of [true, false]) {
      for (const registration of [
        {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example",
          PUBLIC_LOGTO_APP_ID: "app",
        },
        {},
      ]) {
        const read = () =>
          readConsoleConfig(
            { ...registration, PUBLIC_LOGTO_SCOPES: scopes },
            { production },
          );
        expect(read).toThrow("PUBLIC_LOGTO_SCOPES");
        // The error omits the configured value.
        expect(read).not.toThrow(scopes);
      }
    }
  });

  test.each([true, false])(
    "keeps valid scopes in order, once, with ownsand:use first (production: %s)",
    (production) => {
      const config = readConsoleConfig(
        {
          PUBLIC_LOGTO_ENDPOINT: "https://login.example",
          PUBLIC_LOGTO_APP_ID: "app",
          PUBLIC_LOGTO_SCOPES:
            "\tz:last ownsand:use\r\nopenid  a.b-c_d~e!#$%&'()*+,/;<=>?@[]^`{|}",
        },
        { production },
      );
      expect(config.logto?.scopes).toEqual([
        "ownsand:use",
        "z:last",
        "openid",
        "a.b-c_d~e!#$%&'()*+,/;<=>?@[]^`{|}",
      ]);
    },
  );

  test.each([undefined, "", "   ", "\t\r\n"])(
    "a blank scope list %j keeps only the built-in scope",
    (scopes) => {
      for (const production of [true, false]) {
        expect(
          readConsoleConfig(
            {
              PUBLIC_LOGTO_ENDPOINT: "https://login.example",
              PUBLIC_LOGTO_APP_ID: "app",
              PUBLIC_LOGTO_SCOPES: scopes,
            },
            { production },
          ).logto?.scopes,
        ).toEqual(["ownsand:use"]);
      }
    },
  );

  test("the mock API ignores the scope list", () => {
    expect(
      readConsoleConfig(
        { PUBLIC_OWNSAND_MOCK_API: "true", PUBLIC_LOGTO_SCOPES: 'bad"scope' },
        { production: false },
      ).authMode,
    ).toBe(AuthMode.Mock);
  });
});
