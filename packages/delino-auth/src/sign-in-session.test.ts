// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rstest, test } from "@rstest/core";
import { logtoSignInSessionState, SignInSessionState } from "./index.ts";

describe("logtoSignInSessionState", () => {
  const location = { origin: "https://console.test", pathname: "/callback" };
  const sessionKeyName = "signInSession";
  const currentKey = "logto:app:signInSession";
  const legacyKey = "logto:app";
  const sessionFor = (pathname: string) =>
    JSON.stringify({
      redirectUri: location.origin + pathname,
      codeVerifier: "v",
      state: "s",
    });
  const pending = sessionFor("/callback");

  const cases: Array<{
    name: string;
    items: Record<string, string>;
    expected: SignInSessionState;
  }> = [
    { name: "no entry", items: {}, expected: SignInSessionState.None },
    {
      name: "empty current key with an unreadable legacy entry",
      items: { [currentKey]: "", [legacyKey]: "null" },
      expected: SignInSessionState.None,
    },
    {
      name: "entry for another application",
      items: { "logto:other:signInSession": "null" },
      expected: SignInSessionState.None,
    },
    {
      name: "readable legacy entry for another path",
      items: { [legacyKey]: sessionFor("/other") },
      expected: SignInSessionState.None,
    },
    {
      name: "readable current entry for this path",
      items: { [currentKey]: pending, [legacyKey]: "null" },
      expected: SignInSessionState.Pending,
    },
    {
      name: "readable legacy entry for this path",
      items: { [legacyKey]: pending },
      expected: SignInSessionState.Pending,
    },
    {
      name: "unreadable current entry with a pending legacy entry",
      items: { [currentKey]: "null", [legacyKey]: pending },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with invalid JSON",
      items: { [legacyKey]: "{not json" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "empty object",
      items: { [currentKey]: "{}" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "missing redirect URI",
      items: { [currentKey]: '{"codeVerifier":"v","state":"s"}' },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "numeric code verifier",
      items: {
        [currentKey]:
          '{"redirectUri":"https://console.test/callback","codeVerifier":1,"state":"s"}',
      },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "current entry with JSON null",
      items: { [currentKey]: "null" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with JSON null",
      items: { [legacyKey]: "null" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "current entry with an array",
      items: { [currentKey]: "[]" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with an array",
      items: { [legacyKey]: "[]" },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "current entry with a JSON string",
      items: { [currentKey]: '"text"' },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with a JSON string",
      items: { [legacyKey]: '"text"' },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "current entry with missing code verifier",
      items: {
        [currentKey]:
          '{"redirectUri":"https://console.test/callback","state":"s"}',
      },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with missing code verifier",
      items: {
        [legacyKey]:
          '{"redirectUri":"https://console.test/callback","state":"s"}',
      },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "current entry with missing state",
      items: {
        [currentKey]:
          '{"redirectUri":"https://console.test/callback","codeVerifier":"v"}',
      },
      expected: SignInSessionState.Invalid,
    },
    {
      name: "legacy entry with missing state",
      items: {
        [legacyKey]:
          '{"redirectUri":"https://console.test/callback","codeVerifier":"v"}',
      },
      expected: SignInSessionState.Invalid,
    },
  ];

  test.each(cases)("classifies $name as $expected", ({ items, expected }) => {
    expect(
      logtoSignInSessionState("app", sessionKeyName, location, {
        getItem: (key) => items[key] ?? null,
      }),
    ).toBe(expected);
  });

  test("treats a throwing read of the current key as unreadable", () => {
    const getItem = rstest.fn((_key: string): string | null => {
      throw new Error("Storage is inaccessible");
    });
    expect(
      logtoSignInSessionState("app", sessionKeyName, location, { getItem }),
    ).toBe(SignInSessionState.Invalid);
    expect(getItem).toHaveBeenCalledWith(currentKey);
  });

  test("treats a throwing read of the legacy key after a current-key miss as unreadable", () => {
    const getItem = rstest.fn((key: string): string | null => {
      if (key === currentKey) return null;
      throw new Error("Storage is inaccessible");
    });
    expect(
      logtoSignInSessionState("app", sessionKeyName, location, { getItem }),
    ).toBe(SignInSessionState.Invalid);
    expect(getItem.mock.calls).toEqual([[currentKey], [legacyKey]]);
  });

  describe("with the browser session storage", () => {
    afterEach(() => {
      rstest.restoreAllMocks();
    });

    test("treats a throwing session storage getter as unreadable", () => {
      rstest.spyOn(window, "sessionStorage", "get").mockImplementation(() => {
        throw new DOMException("Storage denied", "SecurityError");
      });
      expect(logtoSignInSessionState("app", sessionKeyName, location)).toBe(
        SignInSessionState.Invalid,
      );
    });

    test("treats a missing session storage object as unreadable", () => {
      rstest
        .spyOn(window, "sessionStorage", "get")
        .mockReturnValue(null as unknown as Storage);
      expect(logtoSignInSessionState("app", sessionKeyName, location)).toBe(
        SignInSessionState.Invalid,
      );
    });

    test("reads a readable empty session storage as no pending session", () => {
      window.sessionStorage.clear();
      expect(logtoSignInSessionState("app", sessionKeyName, location)).toBe(
        SignInSessionState.None,
      );
    });
  });
});
