// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { isTransientTokenError } from "./index.ts";

describe("isTransientTokenError", () => {
  function sdkError(name: string, code: string): Error {
    return Object.assign(new Error("synthetic"), { name, code });
  }
  function namedError(name: string): Error {
    return Object.assign(new Error("synthetic"), { name });
  }
  /** Like the SDK's structured error: the body code, with the response in `cause`. */
  function structuredError(code: string, cause: unknown): Error {
    return Object.assign(new Error("synthetic", { cause }), {
      name: "LogtoRequestError",
      code,
    });
  }

  const cases: Array<{ name: string; error: unknown; transient: boolean }> = [
    {
      name: "a fetch network failure",
      error: new TypeError("Failed to fetch"),
      transient: true,
    },
    {
      name: "a request abort",
      error: namedError("AbortError"),
      transient: true,
    },
    {
      name: "a request timeout",
      error: namedError("TimeoutError"),
      transient: true,
    },
    {
      name: "a provider server error",
      error: sdkError("LogtoRequestError", "http_error_503"),
      transient: true,
    },
    {
      name: "a provider rate limit",
      error: sdkError("LogtoRequestError", "rate_limited"),
      transient: true,
    },
    {
      name: "a provider client error without an OAuth body",
      error: sdkError("LogtoRequestError", "http_error_401"),
      transient: false,
    },
    {
      name: "an OAuth rejection of the refresh token",
      error: sdkError("LogtoRequestError", "oidc.invalid_grant"),
      transient: false,
    },
    {
      name: "a missing refresh token",
      error: sdkError("LogtoClientError", "not_authenticated"),
      transient: false,
    },
    {
      name: "a structured rate limit with a response-like cause",
      error: structuredError("rate_limit.exceeded", { status: 429 }),
      transient: true,
    },
    {
      name: "a structured service outage with a response-like cause",
      error: structuredError("server.unavailable", { status: 503 }),
      transient: true,
    },
    {
      name: "a structured service outage with a real response",
      error: structuredError(
        "server.unavailable",
        new Response(null, { status: 503 }),
      ),
      transient: true,
    },
    {
      name: "a structured rate limit with a real response",
      error: structuredError(
        "rate_limit.exceeded",
        new Response(null, { status: 429 }),
      ),
      transient: true,
    },
    {
      name: "a structured invalid_grant rejection with a 400 response",
      error: structuredError(
        "oidc.invalid_grant",
        new Response(null, { status: 400 }),
      ),
      transient: false,
    },
    {
      name: "a structured rejection with a 401 response",
      error: structuredError(
        "oidc.invalid_client",
        new Response(null, { status: 401 }),
      ),
      transient: false,
    },
    {
      name: "a rate limit code with a 400 response",
      error: structuredError(
        "rate_limited",
        new Response(null, { status: 400 }),
      ),
      transient: false,
    },
    {
      name: "a server error code with a 401 response",
      error: structuredError(
        "http_error_503",
        new Response(null, { status: 401 }),
      ),
      transient: false,
    },
    {
      name: "a rate limit code with a 429 response",
      error: structuredError(
        "rate_limited",
        new Response(null, { status: 429 }),
      ),
      transient: true,
    },
    {
      name: "a server error code with a 503 response",
      error: structuredError(
        "http_error_503",
        new Response(null, { status: 503 }),
      ),
      transient: true,
    },
    {
      name: "a structured error with a 600 status",
      error: structuredError("custom", { status: 600 }),
      transient: false,
    },
    {
      name: "a structured error whose cause has no numeric status",
      error: structuredError("custom", { status: "503" }),
      transient: false,
    },
    {
      name: "a structured error without a cause",
      error: structuredError("custom", undefined),
      transient: false,
    },
    {
      name: "a structured error with a null cause",
      error: structuredError("custom", null),
      transient: false,
    },
    {
      name: "a value that is not an error",
      error: "offline",
      transient: false,
    },
  ];

  test.each(cases)("classifies $name", ({ error, transient }) => {
    expect(isTransientTokenError(error)).toBe(transient);
  });
});
