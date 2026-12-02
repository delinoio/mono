// SPDX-License-Identifier: Apache-2.0
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import { act, render } from "@testing-library/react";
import { Accounts } from "../App.tsx";
import { type Auth, AuthContextProvider } from "../auth.tsx";
import type { AccountsConfig } from "../config.ts";
import { I18nProvider, loadInitialLanguage } from "../i18n.ts";
import type { Checkout } from "../paddle.tsx";
import { createFakeApi, type FakeApi } from "./fake-api.ts";

export const TEST_CONFIG: AccountsConfig = {
  apiOrigin: "https://accounts.api.test",
  logto: { endpoint: "https://logto.test", appId: "app", scopes: [] },
  paddle: undefined,
};

/** A checkout that records the transactions it opens. */
export function fakeCheckout(): Checkout & {
  opened: string[];
  /** The signal of every `open` call, in call order. */
  signals: (AbortSignal | undefined)[];
  /** The locale of every opened checkout, resolved when it opened. */
  locales: (string | undefined)[];
  close(): void;
} {
  let onClosed: (() => void) | undefined;
  const opened: string[] = [];
  const signals: (AbortSignal | undefined)[] = [];
  const locales: (string | undefined)[] = [];
  return {
    opened,
    signals,
    locales,
    async open(transactionId, closed, signal, locale) {
      signals.push(signal);
      // Like the Paddle adapter, an aborted request opens nothing.
      if (signal?.aborted) return;
      opened.push(transactionId);
      locales.push(typeof locale === "function" ? locale() : locale);
      onClosed = closed;
    },
    close() {
      onClosed?.();
    },
  };
}

/**
 * Renders the app inside the real `I18nProvider`, with the language that the
 * browser storage selects, so a test can switch the language.
 */
export async function renderAppWithI18n(
  path: string,
  options: Parameters<typeof renderApp>[1] = {},
) {
  // Load the stored language before the first render, as `index.tsx` does.
  const initial = await loadInitialLanguage();
  return renderApp(path, { ...options, i18n: initial });
}

/** Renders the app at `path` against a fake API. */
export function renderApp(
  path: string,
  options: {
    api?: FakeApi;
    signedIn?: boolean;
    queryClient?: QueryClient;
    checkout?: Checkout;
    config?: AccountsConfig;
    /** Replaces the access token source of the signed-in user. */
    getAccessToken?: () => Promise<string | undefined>;
    /**
     * Uses the app's own API transport, which reads `getAccessToken`, instead
     * of the fake API transport.
     */
    appTransport?: boolean;
    /** Reports a sign-in that failed before the redirect. */
    signInFailed?: boolean;
    /** Wraps the app in `I18nProvider` with this initial language. */
    i18n?: Awaited<ReturnType<typeof loadInitialLanguage>>;
    /** Renders inside `StrictMode`, as `index.tsx` does. */
    strict?: boolean;
  } = {},
) {
  window.history.replaceState(null, "", path);
  const api = options.api ?? createFakeApi();
  const signIns: number[] = [];
  const signedIn = options.signedIn ?? true;
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: signedIn,
    userId: signedIn ? api.userId : undefined,
    signIn: async () => {
      signIns.push(1);
    },
    signInPending: false,
    signInFailed: options.signInFailed ?? false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: options.getAccessToken ?? (async () => "token"),
  };
  const queryClient =
    options.queryClient ??
    new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
  const app = (
    <AuthContextProvider value={auth}>
      <Accounts
        config={options.config ?? TEST_CONFIG}
        transport={options.appTransport ? undefined : api.transport}
        queryClient={queryClient}
        checkout={options.checkout}
      />
    </AuthContextProvider>
  );
  const wrapped =
    options.i18n === undefined ? (
      app
    ) : (
      <I18nProvider initial={options.i18n}>{app}</I18nProvider>
    );
  render(options.strict ? <StrictMode>{wrapped}</StrictMode> : wrapped);
  return { api, queryClient, signIns };
}

/** Lets pending requests and effects finish. */
export async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}
