// SPDX-License-Identifier: Apache-2.0
import { LogtoProvider } from "@logto/react";
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { act, cleanup, render } from "@testing-library/react";
import { TokenRefreshError } from "delino-auth";
import { useEffect } from "react";
import {
  type Auth,
  isTransientTokenError,
  LogtoBridge,
  useAuth,
} from "./auth.tsx";

function namedError(name: string, code?: string): Error {
  return Object.assign(new Error("synthetic"), { name, code });
}

describe("isTransientTokenError", () => {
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
      error: namedError("LogtoRequestError", "http_error_503"),
      transient: true,
    },
    {
      name: "a provider request timeout",
      error: namedError("LogtoRequestError", "http_error_408"),
      transient: true,
    },
    {
      name: "a provider rate limit",
      error: namedError("LogtoRequestError", "rate_limited"),
      transient: true,
    },
    {
      name: "a provider client error without an OAuth body",
      error: namedError("LogtoRequestError", "http_error_401"),
      transient: false,
    },
    {
      name: "an OAuth rejection of the refresh token",
      error: namedError("LogtoRequestError", "invalid_grant"),
      transient: false,
    },
    {
      name: "a missing session",
      error: namedError("LogtoClientError", "not_authenticated"),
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

/**
 * A Logto client that is signed in. Each token request takes the next
 * behavior of `tokenRequests`, so a test scripts overlapping requests.
 */
let tokenRequests: Array<() => Promise<string | undefined>> = [];
let storedUserId: string | undefined = "user-a";

class FakeLogtoClient {
  isAuthenticated = async () => true;
  getAccessToken = async () => {
    const next = tokenRequests.shift();
    if (next === undefined) throw new Error("unexpected token request");
    return next();
  };
  getIdTokenClaims = async () => {
    if (storedUserId === undefined) throw namedError("LogtoClientError");
    return { sub: storedUserId };
  };
  getRefreshToken = async () => undefined;
  getAccessTokenClaims = async () => ({});
  getOrganizationToken = async () => undefined;
  getOrganizationTokenClaims = async () => ({});
  getIdToken = async () => storedUserId;
  signIn = async () => {};
  signOut = async () => {};
  fetchUserInfo = async () => ({});
  clearAccessToken = async () => {};
  clearAllTokens = async () => {};
}

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
  tokenRequests = [];
  storedUserId = "user-a";
});

/** Renders the bridge and returns the `Auth` that it provides. */
async function renderBridge(
  readSession?: () => string | null,
): Promise<() => Auth> {
  let current: Auth | undefined;
  function Probe() {
    const auth = useAuth();
    useEffect(() => {
      current = auth;
    });
    return null;
  }
  await act(async () => {
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={FakeLogtoClient as never}
      >
        <LogtoBridge readSession={readSession}>
          <Probe />
        </LogtoBridge>
      </LogtoProvider>,
    );
  });
  return () => {
    if (current === undefined) throw new Error("the bridge did not render");
    return current;
  };
}

describe("LogtoBridge cross-tab session", () => {
  const idTokenKey = "logto:app:idToken";
  test.each([
    {
      name: "another user signs in",
      userId: "user-b",
      keys: [idTokenKey, "logto:app:refreshToken"],
      reloads: 1,
    },
    {
      name: "the same user refreshes",
      userId: "user-a",
      keys: [idTokenKey],
      reloads: 0,
    },
    {
      name: "the stored claims disappear",
      userId: undefined,
      keys: [idTokenKey],
      reloads: 0,
    },
    {
      name: "an unrelated key changes",
      userId: "user-b",
      keys: ["delino.language.selection"],
      reloads: 0,
    },
  ])("handles storage events when $name", async ({ userId, keys, reloads }) => {
    const sdkError = rs.spyOn(console, "error").mockImplementation(() => {});
    const reload = rs
      .spyOn(window.location, "reload")
      .mockImplementation(() => {});
    const auth = await renderBridge();
    expect(auth().userId).toBe("user-a");

    storedUserId = userId;
    await act(async () => {
      for (const key of keys) {
        window.dispatchEvent(new StorageEvent("storage", { key }));
      }
    });

    expect(reload).toHaveBeenCalledTimes(reloads);
    expect(sdkError).not.toHaveBeenCalled();
  });

  test.each(["getAccessToken", "getAccountAccessToken"] as const)(
    "%s uses the session of the rendered identity",
    async (method) => {
      let session = "first-session";
      const auth = await renderBridge(() => session);
      let start!: () => void;
      const started = new Promise<void>((resolve) => {
        start = resolve;
      });
      let finish!: (token: string) => void;
      const pending = new Promise<string>((resolve) => {
        finish = resolve;
      });
      tokenRequests = [
        async () => {
          start();
          return pending;
        },
      ];

      await act(async () => {
        const result = auth()[method]?.();
        await started;
        storedUserId = "user-b";
        session = "second-session";
        finish("token-from-old-session");
        expect(await result).toBeUndefined();
        tokenRequests = [async () => "token-from-new-session"];
        expect(await auth()[method]?.()).toBeUndefined();
        expect(tokenRequests).toHaveLength(1);
      });
    },
  );
});

const delay = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

describe("LogtoBridge access token", () => {
  test("returns the token of the SDK", async () => {
    const auth = await renderBridge();
    tokenRequests = [async () => "token"];
    expect(await auth().getAccessToken()).toBe("token");
  });

  test("rejects with TokenRefreshError for a transient refresh failure", async () => {
    const auth = await renderBridge();
    const failure = new TypeError("Failed to fetch");
    tokenRequests = [
      async () => {
        throw failure;
      },
    ];
    const error = await auth()
      .getAccessToken()
      .then(
        () => undefined,
        (reason: unknown) => reason,
      );
    expect(error).toBeInstanceOf(TokenRefreshError);
    expect((error as TokenRefreshError).cause).toBe(failure);
  });

  test.each([
    [
      "an OAuth rejection of the refresh token",
      () => namedError("LogtoRequestError", "invalid_grant"),
    ],
    [
      "a missing session",
      () => namedError("LogtoClientError", "not_authenticated"),
    ],
  ])("resolves without a token for %s", async (_name, createError) => {
    const auth = await renderBridge();
    tokenRequests = [
      async () => {
        throw createError();
      },
    ];
    expect(await auth().getAccessToken()).toBeUndefined();
  });

  test("classifies the failure of each call when SDK requests overlap", async () => {
    const auth = await renderBridge();
    // The first request fails late, the second succeeds first and the third
    // fails with an ended session. A shared SDK error state would give every
    // call the failure of the latest request.
    tokenRequests = [
      async () => {
        await delay(30);
        throw new TypeError("Failed to fetch");
      },
      async () => {
        await delay(5);
        return "token";
      },
      async () => {
        await delay(15);
        throw namedError("LogtoRequestError", "invalid_grant");
      },
    ];
    const results = await Promise.allSettled([
      auth().getAccessToken(),
      auth().getAccessToken(),
      auth().getAccessToken(),
    ]);
    expect(results[0]).toMatchObject({
      status: "rejected",
      reason: expect.any(TokenRefreshError),
    });
    expect(results[1]).toEqual({ status: "fulfilled", value: "token" });
    expect(results[2]).toEqual({ status: "fulfilled", value: undefined });
  });
});
