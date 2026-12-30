// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import * as actual from "@logto/react" with { rstest: "importActual" };
import { Accounts } from "./App.tsx";
import { type Auth, LogtoAuthProvider, useAuth } from "./auth.tsx";
import { I18nProvider } from "./i18n.ts";
import { createFakeApi } from "./testing/fake-api.ts";
import { seedLogtoIdToken } from "./testing/logto-session.ts";
import { TEST_CONFIG } from "./testing/render.tsx";
import source from "../i18n/messages/en.json";

/**
 * Counts the calls that reach the sign-in boundary: the `signInOrThrow` that
 * `LogtoBridge` takes from the Logto SDK. The SDK shares one pending OIDC
 * discovery request across overlapping sign-ins, so a discovery request count
 * cannot show that the `activeSignIn` guard in `src/auth.tsx` works. This
 * file wraps the real SDK hook and counts at the boundary the guard protects.
 * The factory runs when `@logto/react` is first imported by `./auth.tsx`.
 */
const boundary = { signInCalls: 0 };
rs.mock("@logto/react", () => {
  return {
    ...actual,
    useLogto: () => {
      const logto = actual.useLogto();
      return {
        ...logto,
        signInOrThrow: (...args: Parameters<typeof logto.signInOrThrow>) => {
          boundary.signInCalls++;
          return logto.signInOrThrow(...args);
        },
      };
    },
  };
});

const SETTINGS = { endpoint: "https://logto.test", appId: "app", scopes: [] };
const SIGN_IN_SESSION_KEY = `logto:${SETTINGS.appId}:signInSession`;
const SDK_WAIT_MS = 20_000;
const TEST_TIMEOUT_MS = 2 * SDK_WAIT_MS + 5_000;
const FAILURE_TEXT =
  "Sign-in did not start. Check your connection and try again.";
const APP_URL = "http://localhost:3000/";
const SIGN_IN = "Sign in with Delino";

const realFetch = globalThis.fetch;
const localStorageDescriptor = Object.getOwnPropertyDescriptor(
  window,
  "localStorage",
);
let discoveryRequests = 0;
let discoveryGate: Promise<void> | undefined;

beforeEach(() => {
  (
    window as unknown as { happyDOM: { setURL(url: string): void } }
  ).happyDOM.setURL(APP_URL);
  window.sessionStorage.clear();
  window.localStorage.clear();
  boundary.signInCalls = 0;
  discoveryRequests = 0;
  discoveryGate = undefined;
  // Discovery always fails, like the 503 of the browser recovery checks.
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = new URL(
      typeof input === "string" || input instanceof URL ? input : input.url,
    );
    if (url.pathname === "/oidc/.well-known/openid-configuration") {
      discoveryRequests++;
      await discoveryGate;
      throw new TypeError("network down");
    }
    return new Response("not found", { status: 404 });
  }) as typeof fetch;
});

afterEach(() => {
  cleanup();
  globalThis.fetch = realFetch;
  rs.restoreAllMocks();
  if (localStorageDescriptor) {
    Object.defineProperty(window, "localStorage", localStorageDescriptor);
  } else {
    Reflect.deleteProperty(window, "localStorage");
  }
});

let auth!: Auth;
/** Exposes the auth context that the recovery controls call `signIn` on. */
function AuthProbe() {
  auth = useAuth();
  return null;
}

function renderAt(path: string, api = createFakeApi(), strict = false) {
  window.history.replaceState(null, "", path);
  const app = (
    <I18nProvider initial={{ lang: "en", messages: source }}>
      <LogtoAuthProvider settings={SETTINGS}>
        <AuthProbe />
        <Accounts
          config={TEST_CONFIG}
          transport={api.transport}
          checkout={undefined}
          queryClient={
            new QueryClient({ defaultOptions: { queries: { retry: false } } })
          }
        />
      </LogtoAuthProvider>
    </I18nProvider>
  );
  render(strict ? <StrictMode>{app}</StrictMode> : app);
}

function press() {
  return act(async () => {
    fireEvent.click(screen.getByRole("button", { name: SIGN_IN }));
  });
}

test.each([
  {
    route: "/billing",
    notice: "Your session ended. Sign in again.",
    prepare() {
      const api = createFakeApi();
      api.failNext.set(
        "ListBillingAccounts",
        new ConnectError("token expired", Code.Unauthenticated),
      );
      seedLogtoIdToken(SETTINGS);
      return api;
    },
  },
  {
    route: "/callback",
    notice: "The sign-in could not be completed. Sign in again.",
    prepare() {
      // An unreadable stored session makes the callback route show recovery.
      window.sessionStorage.setItem(SIGN_IN_SESSION_KEY, "{");
      return createFakeApi();
    },
  },
])(
  "recovery on $route sends one call to the sign-in boundary per attempt",
  async ({ route, notice, prepare }) => {
    renderAt(route, prepare());
    await screen.findByText(notice, {}, { timeout: SDK_WAIT_MS });
    expect(boundary.signInCalls).toBe(0);

    let release!: () => void;
    discoveryGate = new Promise<void>((resolve) => {
      release = resolve;
    });
    try {
      // A control that rendered before the pending state keeps a handler from
      // before the press. Its call must still join the attempt.
      const staleSignIn = auth.signIn;
      await press();
      await waitFor(() => expect(discoveryRequests).toBe(1), {
        timeout: SDK_WAIT_MS,
      });
      // Repeated presses must not call the SDK while the attempt is pending.
      // The button is disabled then, so call the same entry points that its
      // click handler and a stale handler use, which only the `activeSignIn`
      // guard in `auth.tsx` can stop.
      await press();
      await act(async () => {
        void auth.signIn();
        void auth.signIn();
        void staleSignIn();
      });
      expect(
        screen.getByRole("button", { name: SIGN_IN }).getAttribute("aria-busy"),
      ).toBe("true");
      expect(boundary.signInCalls).toBe(1);
    } finally {
      await act(async () => {
        release();
      });
    }

    await screen.findByText(FAILURE_TEXT, {}, { timeout: SDK_WAIT_MS });
    expect(boundary.signInCalls).toBe(1);
    expect(
      screen.getByRole<HTMLButtonElement>("button", { name: SIGN_IN }).disabled,
    ).toBe(false);

    // One deliberate retry after the failure is a second attempt.
    discoveryGate = undefined;
    await press();
    await waitFor(() => expect(boundary.signInCalls).toBe(2), {
      timeout: SDK_WAIT_MS,
    });
    await screen.findByText(FAILURE_TEXT, {}, { timeout: SDK_WAIT_MS });
    expect(boundary.signInCalls).toBe(2);
  },
  TEST_TIMEOUT_MS,
);

test.each([
  { route: "/", failure: "blocked getter" },
  { route: "/", failure: "blocked token read" },
  { route: "/billing", failure: "blocked getter" },
  { route: "/billing", failure: "blocked token read" },
])(
  "shows storage recovery on $route after a $failure under StrictMode without API calls",
  async ({ route, failure }) => {
    if (failure === "blocked getter") {
      Object.defineProperty(window, "localStorage", {
        configurable: true,
        get() {
          throw new DOMException("Storage is blocked", "SecurityError");
        },
      });
    } else {
      const storage = window.localStorage;
      const getItem = storage.getItem.bind(storage);
      rs.spyOn(storage, "getItem").mockImplementation((key) => {
        if (key === `logto:${SETTINGS.appId}:idToken`) {
          throw new DOMException("Storage is blocked", "SecurityError");
        }
        return getItem(key);
      });
    }

    const api = createFakeApi();
    renderAt(route, api, true);

    expect(
      screen.getByText(
        "Sign-in is unavailable because your browser blocks local storage.",
      ),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reload" })).toBeTruthy();
    expect(api.calls).toHaveLength(0);
  },
);
