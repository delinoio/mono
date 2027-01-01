// SPDX-License-Identifier: Apache-2.0
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import { act, render } from "@testing-library/react";
import { Accounts } from "../App.tsx";
import { type Auth, AuthContextProvider } from "../auth.tsx";
import type { Checkout } from "../checkout.tsx";
import type { AccountsConfig } from "../config.ts";
import { I18nProvider, loadInitialLanguage } from "../i18n.ts";
import {
  AccountCenterPath,
  buildAccountCenterUrl,
  DEFAULT_SOCIAL_PROVIDERS,
  type LogtoAccountClient,
  type LogtoConnectionsState,
  type LogtoSecurityState,
  type LogtoSessionsState,
  PasskeyKind,
  SessionDeviceKind,
} from "../logto-account.tsx";
import { createFakeApi, type FakeApi } from "./fake-api.ts";

export const TEST_CONFIG: AccountsConfig = {
  apiOrigin: "https://accounts.api.test",
  logto: { endpoint: "https://logto.test", appId: "app", scopes: [] },
};

/** A checkout that records the pages it opens and stays in the app. */
export function fakeCheckout(): Checkout & {
  opened: string[];
  /** The locale of every opened checkout. */
  locales: string[];
  /** Ends the latest launch as a canceled navigation. */
  cancel(): void;
} {
  const opened: string[] = [];
  const locales: string[] = [];
  let cancelLatest: (() => void) | undefined;
  return {
    opened,
    locales,
    open(url, locale) {
      opened.push(url);
      locales.push(locale);
      return new Promise<void>((resolve) => {
        // Workaround: the accounts tsconfig lib is ES2023 and lacks
        // Promise.withResolvers.
        cancelLatest = resolve;
      });
    },
    cancel() {
      cancelLatest?.();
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

/** An in-memory Logto Account API + Account Center test client. */
export function createFakeLogtoAccountClient(
  overrides: {
    security?: Partial<LogtoSecurityState>;
    sessions?: Partial<LogtoSessionsState>;
    connections?: Partial<LogtoConnectionsState>;
  } = {},
): LogtoAccountClient & {
  openedUrls: string[];
  security: LogtoSecurityState;
  sessions: LogtoSessionsState;
  connections: LogtoConnectionsState;
} {
  const openedUrls: string[] = [];
  const security: LogtoSecurityState = {
    apiAvailable: true,
    hasPassword: true,
    passkeys: [
      {
        id: "pk-1",
        name: "MacBook Pro · Touch ID",
        kind: PasskeyKind.Synced,
        createdAt: "2026-01-14T00:00:00Z",
        lastUsedAt: "2026-12-26T00:00:00Z",
      },
      {
        id: "pk-2",
        name: "YubiKey 5C NFC",
        kind: PasskeyKind.SecurityKey,
        createdAt: "2026-02-03T00:00:00Z",
        lastUsedAt: "2026-12-20T00:00:00Z",
      },
    ],
    totp: { id: "totp-1", createdAt: "2025-11-08T00:00:00Z" },
    backupCodes: { id: "bc-1", remaining: 8, total: 10 },
    mfaEnabled: true,
    mfaSettings: { skipMfaOnSignIn: false, enabled: true, required: false },
    connectedProviderCount: 2,
    ...overrides.security,
  };
  const sessions: LogtoSessionsState = {
    apiAvailable: true,
    sessions: [
      {
        id: "sess-current",
        device: "Chrome on macOS",
        kind: SessionDeviceKind.Browser,
        location: "Seoul, KR",
        ip: "203.0.113.42",
        current: true,
      },
      {
        id: "sess-iphone",
        device: "Safari on iPhone",
        kind: SessionDeviceKind.Mobile,
        location: "Seoul, KR",
        ip: "198.51.100.18",
        lastActiveAt: "2026-12-26T12:00:00Z",
        current: false,
      },
      {
        id: "sess-cli",
        device: "DeliDev CLI on macOS",
        kind: SessionDeviceKind.DeviceAuth,
        location: "Tokyo, JP",
        ip: "192.0.2.91",
        lastActiveAt: "2026-12-24T12:00:00Z",
        current: false,
      },
    ],
    authorizedApps: [
      {
        id: "grant-cli",
        name: "Delino CLI",
        scopes: "OwnSand, SandRun, SandCrew",
        authorizedAt: "2026-01-10T00:00:00Z",
      },
    ],
    ...overrides.sessions,
  };
  const connections: LogtoConnectionsState = {
    apiAvailable: true,
    providers: DEFAULT_SOCIAL_PROVIDERS.map((p) => {
      if (p.target === "github") {
        return {
          ...p,
          connected: true,
          identityLabel: "@alexkim · alex@delino.io",
        };
      }
      if (p.target === "google") {
        return {
          ...p,
          connected: true,
          identityLabel: "alex.kim@gmail.com",
        };
      }
      return { ...p, connected: false };
    }),
    otherSignInMethodCount: 2,
    ...overrides.connections,
  };

  return {
    openedUrls,
    security,
    sessions,
    connections,
    accountCenterUrl(path: AccountCenterPath, options) {
      return buildAccountCenterUrl(TEST_CONFIG.logto?.endpoint, path, options);
    },
    openAccountCenter(url) {
      openedUrls.push(url);
    },
    async getSecurity() {
      return {
        ...security,
        passkeys: security.passkeys.map((p) => ({ ...p })),
      };
    },
    async renamePasskey(id, name) {
      const target = security.passkeys.find((p) => p.id === id);
      if (target) target.name = name;
    },
    async removePasskey(id) {
      security.passkeys = security.passkeys.filter((p) => p.id !== id);
    },
    async disableTotp(id) {
      if (security.totp?.id === id) {
        security.totp = undefined;
      }
    },
    async getSessions() {
      return {
        ...sessions,
        sessions: sessions.sessions.map((s) => ({ ...s })),
        authorizedApps: sessions.authorizedApps.map((a) => ({ ...a })),
      };
    },
    async revokeSession(id) {
      sessions.sessions = sessions.sessions.filter((s) => s.id !== id);
    },
    async revokeOtherSessions() {
      sessions.sessions = sessions.sessions.filter((s) => s.current);
    },
    async revokeAuthorizedApp(id) {
      sessions.authorizedApps = sessions.authorizedApps.filter(
        (a) => a.id !== id,
      );
    },
    async getConnections() {
      return {
        ...connections,
        providers: connections.providers.map((p) => ({ ...p })),
      };
    },
    async disconnectProvider(target) {
      const item = connections.providers.find((p) => p.target === target);
      if (item) {
        item.connected = false;
        item.identityLabel = undefined;
      }
    },
  };
}

/** Renders the app at `path` against a fake API. */
export function renderApp(
  path: string,
  options: {
    api?: FakeApi;
    signedIn?: boolean;
    queryClient?: QueryClient;
    checkout?: Checkout;
    logtoAccount?: LogtoAccountClient;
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
  const logtoAccount = options.logtoAccount ?? createFakeLogtoAccountClient();
  const signIns: number[] = [];
  const signOuts: number[] = [];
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
    signOut: async () => {
      signOuts.push(1);
    },
    signOutFailed: false,
    getAccessToken: options.getAccessToken ?? (async () => "token"),
    logtoEndpoint: (options.config ?? TEST_CONFIG).logto?.endpoint,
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
        logtoAccount={logtoAccount}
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
  return { api, queryClient, signIns, signOuts, logtoAccount };
}

/** Lets pending requests and effects finish. */
export async function settle(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}
