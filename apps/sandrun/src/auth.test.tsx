// SPDX-License-Identifier: Apache-2.0
import { LogtoProvider, useLogto } from "@logto/react";
import { afterEach, describe, expect, rstest, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { useEffect } from "react";
import {
  isTransientTokenError,
  LogtoBridge,
  logtoSignInSessionState,
  SignInSessionState,
  useAuth,
} from "./auth.tsx";

/** A Logto client that is signed in and returns a token after a delay. */
class FakeLogtoClient {
  isAuthenticated = async () => true;
  getAccessToken = async () => {
    await new Promise((resolve) => setTimeout(resolve, 5));
    return "token";
  };
  getIdTokenClaims = async () => ({ sub: "user-1" });
  getRefreshToken = async () => undefined;
  getAccessTokenClaims = async () => ({});
  getOrganizationToken = async () => undefined;
  getOrganizationTokenClaims = async () => ({});
  getIdToken = async () => undefined;
  signIn = async () => {};
  signOut = async () => {};
  fetchUserInfo = async () => ({});
  clearAccessToken = async () => {};
  clearAllTokens = async () => {};
}

afterEach(() => {
  cleanup();
});

describe("LogtoBridge", () => {
  test("ignores an existing provider error before and after a successful sign-in attempt", async () => {
    const providerError = new Error("Earlier provider error");
    class SignedOutClient extends FakeLogtoClient {
      isAuthenticated = async () => false;
      fetchUserInfo = async () => {
        throw providerError;
      };
    }
    function Page() {
      const auth = useAuth();
      const { error, fetchUserInfo } = useLogto();
      if (auth.isLoading) return null;
      return (
        <>
          <button type="button" onClick={() => void fetchUserInfo()}>
            Seed provider error
          </button>
          <button type="button" onClick={() => void auth.signIn()}>
            Start sign-in
          </button>
          <p>{error?.message}</p>
          {auth.signInFailed ? <p role="alert">Sign-in failed</p> : null}
        </>
      );
    }
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={SignedOutClient as never}
      >
        <LogtoBridge>
          <Page />
        </LogtoBridge>
      </LogtoProvider>,
    );

    fireEvent.click(
      await screen.findByRole("button", { name: "Seed provider error" }),
    );
    await screen.findByText(providerError.message);
    expect(screen.queryByRole("alert")).toBeNull();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start sign-in" }));
    });
    expect(screen.getByText(providerError.message)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test("a token failure during a successful sign-in does not report a sign-in failure", async () => {
    const tokenError = new Error("Token request failed");
    let finishSignIn!: () => void;
    let signInCalls = 0;
    class SlowSignInClient extends FakeLogtoClient {
      isAuthenticated = async () => false;
      getAccessToken = async () => {
        throw tokenError;
      };
      signIn = async () => {
        signInCalls += 1;
        await new Promise<void>((resolve) => {
          finishSignIn = resolve;
        });
      };
    }
    function Page() {
      const auth = useAuth();
      if (auth.isLoading) return null;
      return (
        <>
          <button type="button" onClick={() => void auth.signIn()}>
            Start sign-in
          </button>
          <button type="button" onClick={() => void auth.getAccessToken()}>
            Request token
          </button>
          {auth.signInFailed ? <p role="alert">Sign-in failed</p> : null}
        </>
      );
    }
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={SlowSignInClient as never}
      >
        <LogtoBridge>
          <Page />
        </LogtoBridge>
      </LogtoProvider>,
    );

    const start = await screen.findByRole("button", { name: "Start sign-in" });
    await act(async () => {
      fireEvent.click(start);
    });
    // A second request while one is in flight is not admitted.
    await act(async () => {
      fireEvent.click(start);
    });
    expect(signInCalls).toBe(1);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Request token" }));
    });
    await act(async () => {
      finishSignIn();
    });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test("reports a rejected sign-in and admits a retry", async () => {
    let signInCalls = 0;
    class RejectingClient extends FakeLogtoClient {
      isAuthenticated = async () => false;
      signIn = async () => {
        signInCalls += 1;
        if (signInCalls === 1) throw new Error("Discovery failed");
      };
    }
    function Page() {
      const auth = useAuth();
      if (auth.isLoading) return null;
      return (
        <>
          <button type="button" onClick={() => void auth.signIn()}>
            Start sign-in
          </button>
          {auth.signInFailed ? <p role="alert">Sign-in failed</p> : null}
        </>
      );
    }
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={RejectingClient as never}
      >
        <LogtoBridge>
          <Page />
        </LogtoBridge>
      </LogtoProvider>,
    );

    const start = await screen.findByRole("button", { name: "Start sign-in" });
    await act(async () => {
      fireEvent.click(start);
    });
    expect(screen.getByRole("alert")).toBeTruthy();
    await act(async () => {
      fireEvent.click(start);
    });
    expect(signInCalls).toBe(2);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test("reports a rejected sign-out, admits one attempt at a time and clears the failure on retry", async () => {
    let signOutCalls = 0;
    let finishSignOut!: () => void;
    class RejectingSignOutClient extends FakeLogtoClient {
      signOut = async (postLogoutRedirectUri?: string) => {
        signOutCalls += 1;
        expect(postLogoutRedirectUri).toBe(window.location.origin);
        if (signOutCalls === 1) throw new Error("End-session failed");
        await new Promise<void>((resolve) => {
          finishSignOut = resolve;
        });
      };
    }
    function Page() {
      const auth = useAuth();
      if (auth.isLoading) return null;
      return (
        <>
          <button type="button" onClick={() => void auth.signOut()}>
            Start sign-out
          </button>
          {auth.signOutFailed ? <p role="alert">Sign-out failed</p> : null}
        </>
      );
    }
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={RejectingSignOutClient as never}
      >
        <LogtoBridge>
          <Page />
        </LogtoBridge>
      </LogtoProvider>,
    );

    const start = await screen.findByRole("button", { name: "Start sign-out" });
    expect(screen.queryByRole("alert")).toBeNull();
    await act(async () => {
      fireEvent.click(start);
    });
    expect(screen.getByRole("alert")).toBeTruthy();
    // The retry clears the failure while it runs, and a second click while
    // it runs is not admitted.
    await act(async () => {
      fireEvent.click(start);
    });
    await act(async () => {
      fireEvent.click(start);
    });
    expect(signOutCalls).toBe(2);
    expect(screen.queryByRole("alert")).toBeNull();
    await act(async () => {
      finishSignOut();
    });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test("a token request does not unmount the page that made it", async () => {
    let mounts = 0;
    // Like the console routes: nothing below renders while `isLoading`.
    function Page() {
      const auth = useAuth();
      // Runs once per mount, like a query that starts when its page mounts.
      // biome-ignore lint/correctness/useExhaustiveDependencies: mount only
      useEffect(() => {
        mounts += 1;
        void auth.getAccessToken();
      }, []);
      return <p>page</p>;
    }
    function Gate() {
      const auth = useAuth();
      return auth.isLoading ? null : <Page />;
    }
    render(
      <LogtoProvider
        config={{ endpoint: "https://logto.test", appId: "app" }}
        LogtoClientClass={FakeLogtoClient as never}
      >
        <LogtoBridge>
          <Gate />
        </LogtoBridge>
      </LogtoProvider>,
    );
    // Wait in short steps: React applies state updates when an `act` scope
    // ends, so one long scope would hide the unmount and mount cycle.
    for (let step = 0; step < 20; step += 1) {
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 10));
      });
    }
    expect(mounts).toBe(1);
  });
});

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
      name: "a missing session",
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

describe("logtoSignInSessionState", () => {
  const location = { origin: "https://console.test", pathname: "/callback" };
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
  ];

  test.each(cases)("classifies $name as $expected", ({ items, expected }) => {
    expect(
      logtoSignInSessionState("app", location, {
        getItem: (key) => items[key] ?? null,
      }),
    ).toBe(expected);
  });

  test("treats a throwing read of the current key as unreadable", () => {
    const getItem = rstest.fn((_key: string): string | null => {
      throw new Error("Storage is inaccessible");
    });
    expect(logtoSignInSessionState("app", location, { getItem })).toBe(
      SignInSessionState.Invalid,
    );
    expect(getItem).toHaveBeenCalledWith(currentKey);
  });

  test("treats a throwing read of the legacy key after a current-key miss as unreadable", () => {
    const getItem = rstest.fn((key: string): string | null => {
      if (key === currentKey) return null;
      throw new Error("Storage is inaccessible");
    });
    expect(logtoSignInSessionState("app", location, { getItem })).toBe(
      SignInSessionState.Invalid,
    );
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
      expect(logtoSignInSessionState("app", location)).toBe(
        SignInSessionState.Invalid,
      );
    });

    test("treats a missing session storage object as unreadable", () => {
      rstest
        .spyOn(window, "sessionStorage", "get")
        .mockReturnValue(null as unknown as Storage);
      expect(logtoSignInSessionState("app", location)).toBe(
        SignInSessionState.Invalid,
      );
    });

    test("reads a readable empty session storage as no pending session", () => {
      window.sessionStorage.clear();
      expect(logtoSignInSessionState("app", location)).toBe(
        SignInSessionState.None,
      );
    });
  });
});
