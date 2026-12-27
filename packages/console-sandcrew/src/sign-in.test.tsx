// SPDX-License-Identifier: Apache-2.0
import { LogtoProvider, useLogto } from "@logto/react";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { type ReactNode, StrictMode } from "react";
import { Console } from "./App.tsx";
import { LogtoBridge, useAuth } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { sessionPath } from "./router.tsx";

const LOGTO = { endpoint: "https://logto.test", appId: "app", scopes: [] };
const SESSION_KEY = "logto:app:signInSession";
const DESTINATION_KEY = "sandcrew.sign-in-destination";
const CALLBACK = "/callback?code=fixture&state=fixture";
const CHAT = sessionPath(MOCK_IDS.acme, MOCK_IDS.activeSession);

/**
 * The chat transcript renders after the console loads the session and its
 * history through the mock transport. On a CI runner that is busy with other
 * workspace tasks this takes longer than the 1 s default of `findBy` queries,
 * and the wait itself is the slow operation. Allow more time than the 3 s
 * of the console tests that wait for a streamed update.
 */
const TRANSCRIPT_WAIT = { timeout: 5000 };
/** The test also starts sign-in first, so its own limit exceeds the query wait. */
const TRANSCRIPT_TEST_TIMEOUT = 15_000;

let failCallback: boolean;
let failStart: boolean;
let callbackCalls: number;
let signInCalls: number;
let authenticated: boolean;
let signOutAttempts: string[];
let failSignOut: boolean;
let holdSignOut: Promise<void> | undefined;
let holdSignIn: Promise<void> | undefined;
let holdAuthentication: Promise<void> | undefined;
let signInError: Error | undefined;
let failToken: boolean;

class FakeLogtoClient {
  isAuthenticated = async () => {
    await holdAuthentication;
    return authenticated;
  };
  getIdTokenClaims = async () => ({ sub: MOCK_USER });
  getAccessToken = async () => {
    if (failToken) throw new Error("Token request failed");
    return "fixture";
  };
  getRefreshToken = async () => undefined;
  getAccessTokenClaims = async () => undefined;
  getOrganizationToken = async () => undefined;
  getOrganizationTokenClaims = async () => undefined;
  getIdToken = async () => undefined;
  // Like the SDK: the local session is gone before the end-session redirect,
  // and a discovery failure rejects after that.
  signOut = async (postLogoutRedirectUri?: string) => {
    signOutAttempts.push(postLogoutRedirectUri ?? "");
    authenticated = false;
    await holdSignOut;
    if (failSignOut) throw new Error("Discovery request failed");
  };
  fetchUserInfo = async () => undefined;
  clearAccessToken = async () => {};
  clearAllTokens = async () => {};

  signIn = async (redirectUri: string) => {
    signInCalls += 1;
    await holdSignIn;
    if (failStart) throw signInError ?? new Error("Sign-in request failed");
    expect(redirectUri).toBe(window.location.origin + "/callback");
    window.sessionStorage.setItem(
      SESSION_KEY,
      JSON.stringify({
        redirectUri,
        codeVerifier: "fixture",
        state: "fixture",
      }),
    );
  };

  isSignInRedirected = async () =>
    window.sessionStorage.getItem(SESSION_KEY) !== null;

  handleSignInCallback = async (url: string) => {
    callbackCalls += 1;
    expect(url).toBe(window.location.origin + CALLBACK);
    if (failCallback) throw new Error("Callback request failed");
    window.sessionStorage.removeItem(SESSION_KEY);
  };
}

/**
 * Requests a token through the plain SDK method, like a page of the console
 * does. A failed request is recorded in the provider's shared error field.
 */
function TokenProbe() {
  const { getAccessToken } = useLogto();
  return (
    <button type="button" onClick={() => void getAccessToken("fixture")}>
      Request token
    </button>
  );
}

function open(
  path: string,
  language?: Awaited<ReturnType<typeof loadInitialLanguage>>,
  extra?: ReactNode,
) {
  window.history.replaceState(null, "", path);
  const app = (
    <StrictMode>
      <LogtoProvider config={LOGTO} LogtoClientClass={FakeLogtoClient as never}>
        <LogtoBridge>
          {extra}
          <Console
            config={{
              apiOrigin: "https://api.test",
              authMode: AuthMode.Logto,
              logto: LOGTO,
            }}
            transport={createMockTransport()}
          />
        </LogtoBridge>
      </LogtoProvider>
    </StrictMode>
  );
  return render(
    language === undefined ? (
      app
    ) : (
      <I18nProvider initial={language}>{app}</I18nProvider>
    ),
  );
}

/**
 * The Logto SDK reports each failure with `console.error` before React shows
 * it. Rstest prints the logged error with its stack trace inside that call.
 * For these SDK errors the call blocks for 100 to 700 ms on an idle machine,
 * so on a busy CI runner it can use up the 1 s limit of the `findBy` query
 * that waits for the failure message. Record the expected report instead of
 * printing it, and check that the SDK reported this error.
 */
function captureSdkError() {
  return rs.spyOn(console, "error").mockImplementation(() => {});
}

async function beginSignIn(path: string) {
  const before = signInCalls;
  const view = open(path);
  await waitFor(() => expect(signInCalls).toBe(before + 1));
  expect(window.sessionStorage.getItem(SESSION_KEY)).not.toBeNull();
  view.unmount();
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  failCallback = false;
  failStart = false;
  callbackCalls = 0;
  signInCalls = 0;
  authenticated = false;
  signOutAttempts = [];
  failSignOut = false;
  holdSignOut = undefined;
  holdSignIn = undefined;
  holdAuthentication = undefined;
  signInError = undefined;
  failToken = false;
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

test(
  "restores a notification chat after the Logto callback",
  async () => {
    await beginSignIn(CHAT);
    const beforeCallback = window.history.length;
    open(CALLBACK);

    await screen.findByText(/I cloned the repository/, {}, TRANSCRIPT_WAIT);
    expect(window.location.pathname).toBe(CHAT);
    expect(window.location.search).toBe("");
    expect(window.history.length).toBe(beforeCallback);
    expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
    expect(callbackCalls).toBe(1);
  },
  TRANSCRIPT_TEST_TIMEOUT,
);

test(
  "restores only the metadata of another member's session",
  async () => {
    const path = sessionPath(MOCK_IDS.acme, MOCK_IDS.otherSession);
    await beginSignIn(path);
    open(CALLBACK);

    await screen.findByText(
      "This session belongs to another member. Only its owner can read the chat.",
      {},
      TRANSCRIPT_WAIT,
    );
    expect(window.location.pathname).toBe(path);
    expect(screen.queryByRole("region", { name: "Transcript" })).toBeNull();
  },
  TRANSCRIPT_TEST_TIMEOUT,
);

test.each([null, "https://other.test" + CHAT, "/orgs/../sessions/fixture"])(
  "returns to the picker with an absent or invalid destination (%s)",
  async (destination) => {
    await beginSignIn("/");
    if (destination !== null) {
      window.sessionStorage.setItem(DESTINATION_KEY, destination);
    }
    open(CALLBACK);

    await screen.findByRole("heading", { name: "Organizations" });
    expect(window.location.pathname).toBe("/");
    expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
    expect(callbackCalls).toBe(1);
  },
);

test("a new attempt from the picker discards the abandoned chat destination", async () => {
  await beginSignIn(CHAT);
  await beginSignIn("/");
  open(CALLBACK);

  await screen.findByRole("heading", { name: "Organizations" });
  expect(window.location.pathname).toBe("/");
});

test.each(["idle", "failed", "unreadable"])(
  "discards the saved chat after a callback in the %s state",
  async (scenario) => {
    await beginSignIn(CHAT);
    if (scenario === "idle") window.sessionStorage.removeItem(SESSION_KEY);
    if (scenario === "unreadable")
      window.sessionStorage.setItem(SESSION_KEY, "{");
    failCallback = scenario === "failed";
    const logged = failCallback ? captureSdkError() : undefined;
    open(CALLBACK);

    if (scenario === "idle") {
      await screen.findByRole("button", { name: "Sign in with Delino" });
      expect(window.location.pathname).toBe("/");
    } else {
      await screen.findByText("Something went wrong. Try again.");
      expect(window.location.pathname + window.location.search).toBe(CALLBACK);
    }
    if (logged !== undefined) {
      expect(logged).toHaveBeenCalledWith(
        expect.objectContaining({ message: "Callback request failed" }),
      );
    }
    // The callback page removes the saved destination in an effect that can
    // run after the error notice is in the document.
    await waitFor(() =>
      expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull(),
    );
    expect(signInCalls).toBe(1);
    expect(callbackCalls).toBe(scenario === "failed" ? 1 : 0);
  },
);

test("discards the destination if Logto cannot start sign-in", async () => {
  failStart = true;
  const logged = captureSdkError();
  open(CHAT);
  await screen.findByText(
    "Sign-in did not start. Check your connection and try again.",
  );

  expect(logged).toHaveBeenCalledWith(
    expect.objectContaining({ message: "Sign-in request failed" }),
  );
  expect(window.location.pathname).toBe(CHAT);
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
});

const SIGN_IN_FAILED =
  "Sign-in did not start. Check your connection and try again.";

function holdNextSignIn(): () => void {
  let release: () => void = () => {};
  holdSignIn = new Promise<void>((resolve) => {
    release = resolve;
  });
  return release;
}

test("keeps the destination when a sibling token request fails during a successful sign-in", async () => {
  failToken = true;
  const logged = captureSdkError();
  const release = holdNextSignIn();
  open(CHAT, undefined, <TokenProbe />);
  await waitFor(() => expect(signInCalls).toBe(1));
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBe(CHAT);

  // The provider records the failed token request while sign-in is pending.
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Request token" }));
  });
  expect(logged).toHaveBeenCalledWith(
    expect.objectContaining({ message: "Token request failed" }),
  );
  await act(async () => {
    release();
  });

  expect(signInCalls).toBe(1);
  expect(screen.queryByText(SIGN_IN_FAILED)).toBeNull();
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBe(CHAT);
  expect(window.sessionStorage.getItem(SESSION_KEY)).not.toBeNull();
});

test(
  "restores the chat after a successful sign-in with a failed sibling token request",
  async () => {
    failToken = true;
    captureSdkError();
    const release = holdNextSignIn();
    const view = open(CHAT, undefined, <TokenProbe />);
    await waitFor(() => expect(signInCalls).toBe(1));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Request token" }));
    });
    await act(async () => {
      release();
    });
    view.unmount();
    failToken = false;
    open(CALLBACK);

    await screen.findByText(/I cloned the repository/, {}, TRANSCRIPT_WAIT);
    expect(window.location.pathname).toBe(CHAT);
    expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
  },
  TRANSCRIPT_TEST_TIMEOUT,
);

test("shows the failure notice for each failed sign-in with the same Error object", async () => {
  failStart = true;
  signInError = new Error("Sign-in request failed");
  const logged = captureSdkError();
  open(CHAT);
  const click = () =>
    act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });
  await screen.findByText(SIGN_IN_FAILED);
  expect(signInCalls).toBe(1);
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();

  // The retry runs a new attempt: the notice goes away while it is pending
  // and returns when the same Error object rejects it again.
  const release = holdNextSignIn();
  await click();
  expect(signInCalls).toBe(2);
  expect(screen.queryByText(SIGN_IN_FAILED)).toBeNull();
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBe(CHAT);
  await act(async () => {
    release();
  });
  await screen.findByText(SIGN_IN_FAILED);
  expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
  expect(logged).toHaveBeenCalledWith(signInError);
});

test("does not start a second sign-in while one is pending", async () => {
  failStart = true;
  captureSdkError();
  open(CHAT);
  await screen.findByText(SIGN_IN_FAILED);
  failStart = false;
  const release = holdNextSignIn();
  const button = await screen.findByRole("button", {
    name: "Sign in with Delino",
  });
  await act(async () => {
    fireEvent.click(button);
    fireEvent.click(button);
  });
  expect(signInCalls).toBe(2);
  await act(async () => {
    release();
  });
  expect(screen.queryByText(SIGN_IN_FAILED)).toBeNull();
});

test.each(["unreadable", "failed"])(
  "shows the language menu on a callback in the %s state",
  async (scenario) => {
    await beginSignIn("/");
    if (scenario === "unreadable")
      window.sessionStorage.setItem(SESSION_KEY, "{");
    failCallback = scenario === "failed";
    if (failCallback) captureSdkError();
    open(CALLBACK, await loadInitialLanguage(["en-US"]));

    await screen.findByText("Something went wrong. Try again.");
    const menu = screen.getByRole("combobox", { name: "Language" });
    expect(menu).toBeTruthy();
    fireEvent.click(menu);
    fireEvent.click(await screen.findByRole("option", { name: "한국어" }));
    await screen.findByRole("combobox", { name: "언어" });
  },
);

test.each(["unreadable", "failed"])(
  "offers a new sign-in attempt after a callback in the %s state",
  async (scenario) => {
    await beginSignIn("/");
    if (scenario === "unreadable")
      window.sessionStorage.setItem(SESSION_KEY, "{");
    failCallback = scenario === "failed";
    if (failCallback) captureSdkError();
    open(CALLBACK);

    await screen.findByText("Something went wrong. Try again.");
    const callsBefore = signInCalls;
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Sign in with Delino" }),
      );
    });

    expect(signInCalls).toBe(callsBefore + 1);
    // The error stays visible until the redirect navigates away.
    expect(screen.getByText("Something went wrong. Try again.")).toBeTruthy();
    expect(window.sessionStorage.getItem(DESTINATION_KEY)).toBeNull();
    expect(callbackCalls).toBe(scenario === "failed" ? 1 : 0);
  },
);

const LEGACY_SESSION_KEY = "logto:app";

/**
 * Make one sign-in session read throw, like a browser that denies storage.
 * The spy replaces the `window.sessionStorage` getter, because the test
 * environment's storage object does not keep a patched method.
 */
function denySessionRead(
  scenario: "getter" | "current" | "legacy",
  { removal = false }: { removal?: boolean } = {},
) {
  const denied = () =>
    new DOMException("Session storage denied", "SecurityError");
  const real = window.sessionStorage;
  const deniedKey = scenario === "current" ? SESSION_KEY : LEGACY_SESSION_KEY;
  const denying = new Proxy(real, {
    get(target, property) {
      if (property === "getItem") {
        return (key: string) => {
          if (key === deniedKey) throw denied();
          return target.getItem(key);
        };
      }
      if (property === "removeItem" && removal) {
        return () => {
          throw denied();
        };
      }
      const value: unknown = Reflect.get(target, property);
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
  rs.spyOn(window, "sessionStorage", "get").mockImplementation(() => {
    if (scenario === "getter") throw denied();
    return denying;
  });
  return real;
}

test.each(["getter", "current", "legacy"] as const)(
  "stays on the callback with a recovery action when the session read is denied (%s)",
  async (scenario) => {
    await beginSignIn(CHAT);
    // The legacy key is read only while the current key holds nothing.
    if (scenario === "legacy") window.sessionStorage.removeItem(SESSION_KEY);
    const store = denySessionRead(scenario);
    open(CALLBACK);

    await screen.findByText("Something went wrong. Try again.");
    expect(
      screen.getByRole("button", { name: "Sign in with Delino" }),
    ).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(CALLBACK);
    expect(callbackCalls).toBe(0);
    // A denied getter also denies the removal. Otherwise the page clears the
    // saved chat destination.
    if (scenario !== "getter") {
      await waitFor(() => expect(store.getItem(DESTINATION_KEY)).toBeNull());
    }
  },
);

test("offers sign-in when the session read and the destination removal are both denied", async () => {
  await beginSignIn(CHAT);
  denySessionRead("current", { removal: true });
  open(CALLBACK);

  await screen.findByText("Something went wrong. Try again.");
  expect(
    screen.getByRole("button", { name: "Sign in with Delino" }),
  ).toBeTruthy();
  expect(window.location.pathname + window.location.search).toBe(CALLBACK);
  expect(callbackCalls).toBe(0);
});

const SHARED_SIGN_OUT_FAILED =
  "Shared sign-out did not start. Your Delino session may still be active.";

/** Shows the signed-in user once the bridge has read the ID-token claims. */
function SignedInUser() {
  const { userId } = useAuth();
  return userId === undefined ? null : (
    <output aria-label="Signed-in user">{userId}</output>
  );
}

/**
 * Opens the console with a restored session and waits until its mount effects
 * have run. The "Sign out" button is in the document one commit before React
 * runs the entry check of `useSignInOnEntry`, which consumes the sign-out
 * marker that a click sets. A click in that gap makes the check consume the
 * marker of the mount that is about to be discarded, so the next mount starts
 * sign-in. The bridge reads the user in an effect of the same commit as the
 * entry check, and React runs every pending effect before it renders the
 * resulting update, so the user is visible only after the entry check ran.
 */
async function openSignedIn() {
  authenticated = true;
  open("/", undefined, <SignedInUser />);
  await screen.findByRole("status", { name: "Signed-in user" });
  return screen.findByRole("button", { name: "Sign out" });
}

test("keeps the sign-out failure and a retry after the local session cleared", async () => {
  failSignOut = true;
  const logged = captureSdkError();
  fireEvent.click(await openSignedIn());

  // The SDK cleared the local session, so the signed-out page shows the notice.
  const notice = await screen.findByText(SHARED_SIGN_OUT_FAILED);
  expect(notice.closest("[role=alert]")).toBeTruthy();
  expect(logged).toHaveBeenCalledWith(
    expect.objectContaining({ message: "Discovery request failed" }),
  );
  expect(
    screen.getByRole("button", { name: "Sign in with Delino" }),
  ).toBeTruthy();
  expect(signOutAttempts).toEqual([window.location.origin]);

  // A retry that fails again keeps the notice.
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Retry sign-out" }));
  });
  await screen.findByText(SHARED_SIGN_OUT_FAILED);
  expect(signOutAttempts).toEqual([
    window.location.origin,
    window.location.origin,
  ]);

  // A retry that succeeds removes the notice.
  failSignOut = false;
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Retry sign-out" }));
  });
  await waitFor(() =>
    expect(screen.queryByText(SHARED_SIGN_OUT_FAILED)).toBeNull(),
  );
  expect(signOutAttempts).toHaveLength(3);
  expect(screen.queryByRole("button", { name: "Retry sign-out" })).toBeNull();
});

test("shows no notice after a successful sign-out", async () => {
  fireEvent.click(await openSignedIn());

  // The SDK navigates to the end-session endpoint after a successful call,
  // so the success path keeps the redirect and shows no notice.
  await waitFor(() =>
    expect(signOutAttempts).toEqual([window.location.origin]),
  );
  await act(async () => {});
  expect(screen.queryByText(SHARED_SIGN_OUT_FAILED)).toBeNull();
  expect(screen.queryByRole("button", { name: "Retry sign-out" })).toBeNull();
  cleanup();
  open("/");
  await screen.findByRole("button", { name: "Sign in with Delino" });
  expect(signInCalls).toBe(0);
});

test("does not run two sign-outs at once", async () => {
  let release: () => void = () => {};
  holdSignOut = new Promise<void>((resolve) => {
    release = resolve;
  });
  const button = await openSignedIn();
  await act(async () => {
    fireEvent.click(button);
    fireEvent.click(button);
  });
  expect(signOutAttempts).toHaveLength(1);
  await act(async () => {
    release();
  });
  expect(signOutAttempts).toHaveLength(1);
  expect(screen.queryByText(SHARED_SIGN_OUT_FAILED)).toBeNull();
});

/** Keeps the SDK restoring the session until the returned function runs. */
function holdRestore(): () => void {
  let release: () => void = () => {};
  holdAuthentication = new Promise<void>((resolve) => {
    release = resolve;
  });
  return release;
}

function expectRestoringStatus() {
  expect(screen.getByRole("status", { name: "Loading" })).toBeTruthy();
  expect(
    screen.queryByRole("button", { name: "Sign in with Delino" }),
  ).toBeNull();
}

test.each(["/", CHAT])(
  "shows a loading status while restoring a signed-out session (%s)",
  async (path) => {
    const releaseSignIn = holdNextSignIn();
    const release = holdRestore();
    open(path);
    await act(async () => {});
    expectRestoringStatus();
    expect(signInCalls).toBe(0);

    await act(async () => {
      release();
    });
    await screen.findByRole("status", { name: "Signing in" });
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
    expect(signInCalls).toBe(1);

    await act(async () => {
      releaseSignIn();
    });
    await screen.findByRole("button", { name: "Sign in with Delino" });
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
  },
);

test.each([
  ["the organization picker", "/"],
  ["a session link", CHAT],
])(
  "shows a loading status while restoring a signed-in session on %s",
  async (_, path) => {
    authenticated = true;
    const release = holdRestore();
    open(path);
    await act(async () => {});
    expectRestoringStatus();

    await act(async () => {
      release();
    });
    if (path === CHAT) {
      await screen.findByText(/I cloned the repository/, {}, TRANSCRIPT_WAIT);
    } else {
      await screen.findByRole("heading", { name: "Organizations" });
    }
    expect(window.location.pathname).toBe(path);
    expect(signInCalls).toBe(0);
  },
  TRANSCRIPT_TEST_TIMEOUT,
);

test(
  "keeps the signing-in status on the callback while the session is restored",
  async () => {
    await beginSignIn(CHAT);
    const release = holdRestore();
    open(CALLBACK);
    await act(async () => {});
    expect(screen.getByRole("status", { name: "Signing in" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();

    authenticated = true;
    await act(async () => {
      release();
    });
    await screen.findByText(/I cloned the repository/, {}, TRANSCRIPT_WAIT);
    expect(window.location.pathname).toBe(CHAT);
    expect(callbackCalls).toBe(1);
  },
  TRANSCRIPT_TEST_TIMEOUT,
);
