// SPDX-License-Identifier: Apache-2.0
/**
 * Client and context for Logto end-user Account API (`/api/my-account/*`) and
 * prebuilt Account Center UI deep links (`/account/*`).
 *
 * Logto remains the source of truth for credentials, passkeys, MFA factors,
 * sessions, OAuth grants and external social identities
 * (docs/repository-auth-contract.md). When the tenant has Account API
 * enabled, the pages read and manage those records directly inside Delino
 * Accounts; step-up flows (adding a passkey, changing password/email,
 * configuring TOTP/recovery codes, or linking a social connector) hand off to
 * the Logto Account Center deep link with a return redirect back to the exact
 * Delino Accounts page.
 */
import { createContext, type ReactNode, useContext, useMemo } from "react";
import { useAuth } from "./auth.tsx";
import { englishText, type Text } from "./text.ts";

export enum PasskeyKind {
  Synced = "synced",
  SecurityKey = "security-key",
}

export interface LogtoPasskey {
  id: string;
  /** The user or provider name. Omitted when the record has no name. */
  name?: string;
  kind: PasskeyKind;
  createdAt?: string;
  lastUsedAt?: string;
}

export interface LogtoMfaSettings {
  skipMfaOnSignIn: boolean;
  enabled?: boolean;
  required?: boolean;
}

export interface LogtoSecurityState {
  /** False when the tenant Account API is unavailable or denied. */
  apiAvailable: boolean;
  hasPassword: boolean;
  passwordUpdatedAt?: string;
  passkeys: LogtoPasskey[];
  totp?: {
    id: string;
    createdAt?: string;
  };
  backupCodes?: {
    id: string;
    remaining: number;
    total: number;
  };
  /** Effective MFA verification policy from `/api/my-account/mfa-settings`. */
  mfaEnabled: boolean;
  /** Raw MFA verification settings from `/api/my-account/mfa-settings`. */
  mfaSettings?: LogtoMfaSettings;
  /** Number of linked social providers (used for last sign-in method guard). */
  connectedProviderCount: number;
}

export enum SessionDeviceKind {
  Browser = "browser",
  Mobile = "mobile",
  DeviceAuth = "device-auth",
}

export enum SessionBrowser {
  Edge = "edge",
  Opera = "opera",
  OperaMini = "opera-mini",
  SamsungInternet = "samsung-internet",
  Firefox = "firefox",
  Chrome = "chrome",
  Safari = "safari",
  MobileBrowser = "mobile-browser",
  WebBrowser = "web-browser",
}

export enum SessionOperatingSystem {
  IPhone = "iphone",
  IPad = "ipad",
  Android = "android",
  MacOS = "macos",
  Windows = "windows",
  Linux = "linux",
}

/**
 * A session device: a display name from the sign-in or the browser and
 * operating system detected from its user agent.
 */
export type SessionDevice =
  | { readonly name: string }
  | {
      readonly browser: SessionBrowser;
      readonly os?: SessionOperatingSystem;
    };

enum SessionGrantRevokeTarget {
  All = "all",
  FirstParty = "firstParty",
}

export interface LogtoSession {
  id: string;
  device: SessionDevice;
  kind: SessionDeviceKind;
  location?: string;
  ip?: string;
  lastActiveAt?: string;
  current: boolean;
}

export interface LogtoAuthorizedApp {
  id: string;
  /** The provider name. Omitted when the grant has no application name. */
  name?: string;
  scopes: string;
  authorizedAt?: string;
}

export interface LogtoSessionsState {
  apiAvailable: boolean;
  sessions: LogtoSession[];
  authorizedApps: LogtoAuthorizedApp[];
}

export interface LogtoConnectedAccount {
  target: string;
  name: string;
  connected: boolean;
  identityLabel?: string;
  connectedAt?: string;
}

export interface LogtoConnectionsState {
  apiAvailable: boolean;
  providers: LogtoConnectedAccount[];
  /** Number of non-social sign-in methods (passkeys + password). */
  otherSignInMethodCount: number;
}

export enum AccountCenterPath {
  Security = "/account/security",
  Email = "/account/email",
  Password = "/account/password",
  PasskeyAdd = "/account/passkey/add",
  PasskeyManage = "/account/passkey/manage",
  AuthenticatorApp = "/account/authenticator-app",
  AuthenticatorAppReplace = "/account/authenticator-app/replace",
  BackupCodesManage = "/account/backup-codes/manage",
  BackupCodesGenerate = "/account/backup-codes/generate",
  BackupCodesRegenerate = "/account/backup-codes/regenerate",
}

export interface LogtoAccountClient {
  /** Builds a Logto Account Center deep link returning to `returnPath`. */
  accountCenterUrl(
    path: AccountCenterPath,
    options: { returnPath: string; lang: string; showSuccess?: boolean },
  ): string | undefined;
  /** Opens a Logto Account Center URL in the current window. */
  openAccountCenter(url: string): void;
  getSecurity(): Promise<LogtoSecurityState>;
  renamePasskey(id: string, name: string): Promise<void>;
  removePasskey(id: string): Promise<void>;
  disableTotp(id: string): Promise<void>;
  getSessions(): Promise<LogtoSessionsState>;
  revokeSession(id: string): Promise<void>;
  revokeOtherSessions(): Promise<void>;
  revokeAuthorizedApp(id: string): Promise<void>;
  getConnections(): Promise<LogtoConnectionsState>;
  disconnectProvider(target: string): Promise<void>;
}

export const DEFAULT_SOCIAL_PROVIDERS: readonly {
  target: string;
  name: string;
}[] = [
  { target: "github", name: "GitHub" },
  { target: "google", name: "Google" },
  { target: "apple", name: "Apple" },
];

/** Builds a Logto Account Center URL with `redirect` and `ui_locales`. */
export function buildAccountCenterUrl(
  endpoint: string | undefined,
  path: AccountCenterPath,
  options: { returnPath: string; lang: string; showSuccess?: boolean },
): string | undefined {
  if (!endpoint) return undefined;
  const url = new URL(path, endpoint);
  const redirect =
    typeof window !== "undefined"
      ? new URL(options.returnPath, window.location.origin).toString()
      : options.returnPath;
  url.searchParams.set("redirect", redirect);
  if (options.showSuccess !== false) {
    url.searchParams.set("show_success", "true");
  }
  if (options.lang) {
    url.searchParams.set("ui_locales", options.lang);
  }
  return url.toString();
}

export class LogtoAccountApiError extends Error {
  readonly status: number;
  readonly requiresVerification: boolean;
  constructor(message: string, status: number, requiresVerification = false) {
    super(message);
    this.name = "LogtoAccountApiError";
    this.status = status;
    this.requiresVerification = requiresVerification;
  }
}

interface RawMyAccount {
  hasPassword?: boolean;
  identities?: Record<
    string,
    {
      userId?: string;
      details?: {
        email?: string;
        name?: string;
        username?: string;
        rawData?: { login?: string };
      };
    }
  >;
}

interface RawMfaVerification {
  id: string;
  type: string;
  name?: string;
  agent?: string;
  createdAt?: string;
  lastUsedAt?: string;
  remainCodes?: number;
  codes?: unknown[];
}

interface RawMfaSettings {
  skipMfaOnSignIn?: boolean;
  enabled?: boolean;
  required?: boolean;
}

interface RawSession {
  payload?: {
    uid?: string;
    accountId?: string;
    loginTs?: number;
    iat?: number;
  };
  sessionUid?: string;
  id?: string;
  lastSubmission?: {
    interactionEvent?: string;
    userId?: string;
    signInContext?: {
      ip?: string;
      userAgent?: string;
      city?: string;
      country?: string;
    };
  } | null;
  clientId?: string | null;
  accountId?: string | null;
  expiresAt?: number;
  isCurrent?: boolean;
}

interface RawGrant {
  id?: string;
  application?: {
    id?: string;
    name?: string;
  };
  payload?: {
    jti?: string;
    clientId?: string;
    clientName?: string;
    openid?: { scope?: string };
    resources?: Record<string, string>;
    iat?: number;
  };
  clientName?: string;
  scopes?: string[];
  createdAt?: string;
}

function classifyPasskeyKind(agent?: string, name?: string): PasskeyKind {
  const text = `${agent ?? ""} ${name ?? ""}`.toLowerCase();
  if (
    text.includes("yubikey") ||
    text.includes("security key") ||
    text.includes("fido") ||
    text.includes("usb") ||
    text.includes("nfc")
  ) {
    return PasskeyKind.SecurityKey;
  }
  return PasskeyKind.Synced;
}

// Mobile user agents carry several browser tokens: almost every browser also
// says "Safari", and Chromium forks also say "Chrome". Check the most specific
// token first.
function mobileBrowser(ua: string): SessionBrowser {
  if (/\b(?:edg|edga|edgios)\//.test(ua)) return SessionBrowser.Edge;
  if (ua.includes("opera mini/")) return SessionBrowser.OperaMini;
  if (/\b(?:opr|opt)\//.test(ua)) return SessionBrowser.Opera;
  if (ua.includes("samsungbrowser/")) return SessionBrowser.SamsungInternet;
  if (ua.includes("firefox/") || ua.includes("fxios/"))
    return SessionBrowser.Firefox;
  if (ua.includes("chrome") || ua.includes("crios/"))
    return SessionBrowser.Chrome;
  if (ua.includes("safari")) return SessionBrowser.Safari;
  return SessionBrowser.MobileBrowser;
}

function classifySessionDevice(userAgent?: string): {
  device: SessionDevice;
  kind: SessionDeviceKind;
} {
  const ua = (userAgent ?? "").toLowerCase();
  if (ua.includes("delidev") || ua.includes("delino-cli")) {
    return {
      device: { name: "Delino CLI" },
      kind: SessionDeviceKind.DeviceAuth,
    };
  }
  if (ua.includes("iphone") || ua.includes("ipad") || ua.includes("android")) {
    const browser = mobileBrowser(ua);
    const os = ua.includes("iphone")
      ? SessionOperatingSystem.IPhone
      : ua.includes("ipad")
        ? SessionOperatingSystem.IPad
        : SessionOperatingSystem.Android;
    return { device: { browser, os }, kind: SessionDeviceKind.Mobile };
  }
  // Desktop Chromium forks carry the Chrome and Safari tokens they derive
  // from, so check their own identifiers first.
  const browser = ua.includes("edg/")
    ? SessionBrowser.Edge
    : /\b(?:opr|opera)\//.test(ua)
      ? SessionBrowser.Opera
      : ua.includes("firefox")
        ? SessionBrowser.Firefox
        : ua.includes("chrome")
          ? SessionBrowser.Chrome
          : ua.includes("safari")
            ? SessionBrowser.Safari
            : SessionBrowser.WebBrowser;
  const os = ua.includes("mac os")
    ? SessionOperatingSystem.MacOS
    : ua.includes("windows")
      ? SessionOperatingSystem.Windows
      : ua.includes("linux")
        ? SessionOperatingSystem.Linux
        : undefined;
  return {
    device: os === undefined ? { browser } : { browser, os },
    kind: SessionDeviceKind.Browser,
  };
}

const SESSION_OS_NAMES: Record<SessionOperatingSystem, string> = {
  [SessionOperatingSystem.IPhone]: "iPhone",
  [SessionOperatingSystem.IPad]: "iPad",
  [SessionOperatingSystem.Android]: "Android",
  [SessionOperatingSystem.MacOS]: "macOS",
  [SessionOperatingSystem.Windows]: "Windows",
  [SessionOperatingSystem.Linux]: "Linux",
};

function sessionBrowserLabel(browser: SessionBrowser, text: Text): string {
  switch (browser) {
    case SessionBrowser.Edge:
      return "Edge";
    case SessionBrowser.Opera:
      return "Opera";
    case SessionBrowser.OperaMini:
      return "Opera Mini";
    case SessionBrowser.SamsungInternet:
      return "Samsung Internet";
    case SessionBrowser.Firefox:
      return "Firefox";
    case SessionBrowser.Chrome:
      return "Chrome";
    case SessionBrowser.Safari:
      return "Safari";
    case SessionBrowser.MobileBrowser:
      return text.t("account.sessions.mobileBrowser");
    case SessionBrowser.WebBrowser:
      return text.t("account.sessions.webBrowser");
  }
}

/**
 * The label of a session device in the selected language. Browser and
 * operating system names stay as product names; the connecting word and the
 * generic browser names use the catalog of the language.
 */
export function sessionDeviceLabel(
  device: SessionDevice,
  text: Text = englishText,
): string {
  if ("name" in device) return device.name;
  const browser = sessionBrowserLabel(device.browser, text);
  if (device.os === undefined) return browser;
  return text.t("account.sessions.deviceOn", {
    browser,
    os: SESSION_OS_NAMES[device.os],
  });
}

/** A passkey name in the selected language when the record has none. */
export function passkeyDisplayName(
  passkey: Pick<LogtoPasskey, "name">,
  text: Text = englishText,
): string {
  return passkey.name || text.t("account.security.passkeys.fallbackName");
}

/** An authorized application name in the selected language when the grant has none. */
export function authorizedAppDisplayName(
  app: Pick<LogtoAuthorizedApp, "name">,
  text: Text = englishText,
): string {
  return app.name || text.t("account.sessions.fallbackAppName");
}

function formatEpochTimestamp(value: number | undefined): string | undefined {
  if (typeof value !== "number" || !Number.isFinite(value) || value <= 0) {
    return undefined;
  }
  const ms = value < 1_000_000_000_000 ? value * 1000 : value;
  const date = new Date(ms);
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString();
}

function formatSignInLocation(
  city?: string,
  country?: string,
): string | undefined {
  const parts = [city?.trim(), country?.trim()].filter((part): part is string =>
    Boolean(part),
  );
  return parts.length > 0 ? parts.join(", ") : undefined;
}

function isPlainObject(value: unknown): boolean {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function resolveMfaEnabled(
  settings: RawMfaSettings,
  hasConfiguredMfaFactor: boolean,
): boolean {
  if (settings.required === true) {
    return true;
  }
  if (settings.skipMfaOnSignIn === true) {
    return false;
  }
  if (typeof settings.enabled === "boolean") {
    return settings.enabled;
  }
  return hasConfiguredMfaFactor;
}

function extractRawSessions(
  data: { sessions?: RawSession[] } | RawSession[] | undefined,
): RawSession[] | undefined {
  if (Array.isArray(data)) {
    return data;
  }
  if (data && typeof data === "object" && Array.isArray(data.sessions)) {
    return data.sessions;
  }
  return undefined;
}

function extractRawGrants(
  data: { grants?: RawGrant[] } | RawGrant[] | undefined,
): RawGrant[] | undefined {
  if (Array.isArray(data)) {
    return data;
  }
  if (data && typeof data === "object" && Array.isArray(data.grants)) {
    return data.grants;
  }
  return undefined;
}

function decodeSessions(rawSessions: RawSession[]): LogtoSession[] {
  return rawSessions.map((item, index) => {
    const signInContext = item.lastSubmission?.signInContext;
    const { device, kind } = classifySessionDevice(signInContext?.userAgent);
    return {
      id: item.payload?.uid || item.sessionUid || item.id || `s-${index}`,
      device,
      kind,
      location: formatSignInLocation(
        signInContext?.city,
        signInContext?.country,
      ),
      ip: signInContext?.ip?.trim() || undefined,
      lastActiveAt: formatEpochTimestamp(
        item.payload?.loginTs ?? item.payload?.iat,
      ),
      current: Boolean(item.isCurrent),
    };
  });
}

/** Creates a live Logto Account API + Account Center client. */
export function createLogtoAccountClient(
  endpoint: string | undefined,
  getAccountAccessToken: (() => Promise<string | undefined>) | undefined,
  openUrl: (url: string) => void = (url) => window.location.assign(url),
): LogtoAccountClient {
  async function request<T>(
    path: string,
    init: RequestInit = {},
  ): Promise<{ ok: true; data: T } | { ok: false; status: number }> {
    if (!endpoint || !getAccountAccessToken) {
      return { ok: false, status: 0 };
    }
    const token = await getAccountAccessToken();
    if (!token) {
      return { ok: false, status: 401 };
    }
    const url = new URL(path, endpoint).toString();
    const res = await fetch(url, {
      ...init,
      headers: {
        Accept: "application/json",
        ...(init.body !== undefined
          ? { "Content-Type": "application/json" }
          : {}),
        ...init.headers,
        Authorization: `Bearer ${token}`,
      },
    });
    if (res.status === 204) {
      return { ok: true, data: undefined as T };
    }
    if (!res.ok) {
      return { ok: false, status: res.status };
    }
    const data = (await res.json()) as T;
    return { ok: true, data };
  }

  async function mutateOrThrow(path: string, init: RequestInit): Promise<void> {
    const res = await request<unknown>(path, init);
    if (!res.ok) {
      throw new LogtoAccountApiError(
        `Logto Account API returned ${res.status}`,
        res.status,
        res.status === 401 || res.status === 403,
      );
    }
  }

  return {
    accountCenterUrl(path, options) {
      return buildAccountCenterUrl(endpoint, path, options);
    },
    openAccountCenter(url) {
      openUrl(url);
    },
    async getSecurity(): Promise<LogtoSecurityState> {
      const [accountRes, mfaRes, mfaSettingsRes] = await Promise.all([
        request<RawMyAccount>("/api/my-account"),
        request<RawMfaVerification[]>("/api/my-account/mfa-verifications"),
        request<RawMfaSettings>("/api/my-account/mfa-settings"),
      ]);
      if (
        !accountRes.ok ||
        !mfaRes.ok ||
        !Array.isArray(mfaRes.data) ||
        !mfaSettingsRes.ok ||
        !isPlainObject(mfaSettingsRes.data)
      ) {
        return {
          apiAvailable: false,
          hasPassword: false,
          passkeys: [],
          mfaEnabled: false,
          connectedProviderCount: 0,
        };
      }
      const mfas = mfaRes.data;
      const passkeys: LogtoPasskey[] = mfas
        .filter((item) => item.type === "WebAuthn")
        .map((item) => ({
          id: item.id,
          name: item.name || item.agent || undefined,
          kind: classifyPasskeyKind(item.agent, item.name),
          createdAt: item.createdAt,
          lastUsedAt: item.lastUsedAt,
        }));
      const totpItem = mfas.find((item) => item.type === "Totp");
      const backupItem = mfas.find((item) => item.type === "BackupCode");
      const rawMfaSettings = mfaSettingsRes.data;
      const mfaSettings: LogtoMfaSettings = {
        skipMfaOnSignIn: Boolean(rawMfaSettings.skipMfaOnSignIn),
        ...(typeof rawMfaSettings.enabled === "boolean"
          ? { enabled: rawMfaSettings.enabled }
          : {}),
        ...(typeof rawMfaSettings.required === "boolean"
          ? { required: rawMfaSettings.required }
          : {}),
      };
      const mfaEnabled = resolveMfaEnabled(
        mfaSettings,
        Boolean(totpItem || backupItem),
      );
      const identities = accountRes.data.identities ?? {};
      return {
        apiAvailable: true,
        hasPassword: Boolean(accountRes.data.hasPassword),
        passkeys,
        totp: totpItem
          ? { id: totpItem.id, createdAt: totpItem.createdAt }
          : undefined,
        backupCodes: backupItem
          ? {
              id: backupItem.id,
              remaining: backupItem.remainCodes ?? 0,
              total: Array.isArray(backupItem.codes)
                ? backupItem.codes.length
                : 10,
            }
          : undefined,
        mfaEnabled,
        mfaSettings,
        connectedProviderCount: Object.keys(identities).length,
      };
    },
    async renamePasskey(id: string, name: string): Promise<void> {
      await mutateOrThrow(
        `/api/my-account/mfa-verifications/${encodeURIComponent(id)}/name`,
        { method: "PATCH", body: JSON.stringify({ name }) },
      );
    },
    async removePasskey(id: string): Promise<void> {
      await mutateOrThrow(
        `/api/my-account/mfa-verifications/${encodeURIComponent(id)}`,
        { method: "DELETE" },
      );
    },
    async disableTotp(id: string): Promise<void> {
      await mutateOrThrow(
        `/api/my-account/mfa-verifications/${encodeURIComponent(id)}`,
        { method: "DELETE" },
      );
    },
    async getSessions(): Promise<LogtoSessionsState> {
      const [sessionsRes, grantsRes] = await Promise.all([
        request<{ sessions?: RawSession[] } | RawSession[]>(
          "/api/my-account/sessions",
        ),
        request<{ grants?: RawGrant[] } | RawGrant[]>("/api/my-account/grants"),
      ]);
      const rawSessions = sessionsRes.ok
        ? extractRawSessions(sessionsRes.data)
        : undefined;
      const rawGrants = grantsRes.ok
        ? extractRawGrants(grantsRes.data)
        : undefined;
      if (rawSessions === undefined || rawGrants === undefined) {
        return { apiAvailable: false, sessions: [], authorizedApps: [] };
      }
      const sessions = decodeSessions(rawSessions);
      const authorizedApps: LogtoAuthorizedApp[] = rawGrants.map(
        (item, index) => {
          const scopes =
            item.scopes?.join(", ") ||
            item.payload?.openid?.scope ||
            Object.keys(item.payload?.resources ?? {}).join(", ");
          const authorizedAt =
            item.createdAt ||
            (item.payload?.iat
              ? new Date(item.payload.iat * 1000).toISOString()
              : undefined);
          return {
            id: item.id || item.payload?.jti || `g-${index}`,
            name:
              item.application?.name ||
              item.clientName ||
              item.payload?.clientName ||
              item.payload?.clientId ||
              undefined,
            scopes,
            authorizedAt,
          };
        },
      );
      return { apiAvailable: true, sessions, authorizedApps };
    },
    async revokeSession(id: string): Promise<void> {
      const params = new URLSearchParams({
        revokeGrantsTarget: SessionGrantRevokeTarget.All,
      });
      await mutateOrThrow(
        `/api/my-account/sessions/${encodeURIComponent(id)}?${params.toString()}`,
        { method: "DELETE" },
      );
    },
    async revokeOtherSessions(): Promise<void> {
      const sessionsRes = await request<
        { sessions?: RawSession[] } | RawSession[]
      >("/api/my-account/sessions");
      if (!sessionsRes.ok) {
        throw new LogtoAccountApiError(
          `Logto Account API returned ${sessionsRes.status}`,
          sessionsRes.status,
          sessionsRes.status === 401 || sessionsRes.status === 403,
        );
      }
      const rawSessions = extractRawSessions(sessionsRes.data);
      if (rawSessions === undefined) {
        throw new LogtoAccountApiError(
          "Logto Account API returned an invalid sessions payload",
          0,
        );
      }
      const others = decodeSessions(rawSessions).filter((s) => !s.current);
      let firstFailure: { error: unknown } | undefined;
      for (const session of others) {
        try {
          await this.revokeSession(session.id);
        } catch (error) {
          if (error instanceof LogtoAccountApiError) {
            if (error.requiresVerification) throw error;
            if (error.status === 404) continue;
          }
          firstFailure ??= { error };
        }
      }
      if (firstFailure) throw firstFailure.error;
    },
    async revokeAuthorizedApp(id: string): Promise<void> {
      await mutateOrThrow(`/api/my-account/grants/${encodeURIComponent(id)}`, {
        method: "DELETE",
      });
    },
    async getConnections(): Promise<LogtoConnectionsState> {
      const [accountRes, mfaRes] = await Promise.all([
        request<RawMyAccount>("/api/my-account"),
        request<RawMfaVerification[]>("/api/my-account/mfa-verifications"),
      ]);
      if (!accountRes.ok || !isPlainObject(accountRes.data)) {
        return {
          apiAvailable: false,
          providers: [],
          otherSignInMethodCount: 0,
        };
      }
      const identities = accountRes.data.identities ?? {};
      const mfas = mfaRes.ok && Array.isArray(mfaRes.data) ? mfaRes.data : [];
      const passkeyCount = mfas.filter((m) => m.type === "WebAuthn").length;
      const otherSignInMethodCount =
        passkeyCount + (accountRes.data.hasPassword ? 1 : 0);

      const knownTargets = new Set(
        DEFAULT_SOCIAL_PROVIDERS.map((p) => p.target),
      );
      const providers: LogtoConnectedAccount[] = DEFAULT_SOCIAL_PROVIDERS.map(
        (preset) => {
          const linked = identities[preset.target];
          if (!linked) {
            return {
              target: preset.target,
              name: preset.name,
              connected: false,
            };
          }
          const handle = linked.details?.rawData?.login
            ? `@${linked.details.rawData.login}`
            : linked.details?.username;
          const parts = [handle, linked.details?.email].filter(Boolean);
          const identityLabel =
            parts.length > 0
              ? parts.join(" · ")
              : linked.details?.name || linked.userId || undefined;
          return {
            target: preset.target,
            name: preset.name,
            connected: true,
            identityLabel,
          };
        },
      );
      for (const [target, linked] of Object.entries(identities)) {
        if (knownTargets.has(target)) continue;
        providers.push({
          target,
          name: target.charAt(0).toUpperCase() + target.slice(1),
          connected: true,
          identityLabel:
            linked.details?.email ||
            linked.details?.name ||
            linked.details?.username ||
            linked.userId ||
            undefined,
        });
      }
      return { apiAvailable: true, providers, otherSignInMethodCount };
    },
    async disconnectProvider(target: string): Promise<void> {
      await mutateOrThrow(
        `/api/my-account/identities/${encodeURIComponent(target)}`,
        { method: "DELETE" },
      );
    },
  };
}

const LogtoAccountContext = createContext<LogtoAccountClient | undefined>(
  undefined,
);

export function LogtoAccountProvider({
  client,
  logtoEndpoint,
  children,
}: {
  client?: LogtoAccountClient;
  logtoEndpoint?: string;
  children: ReactNode;
}) {
  const auth = useAuth();
  const resolved = useMemo(
    () =>
      client ??
      createLogtoAccountClient(
        logtoEndpoint ?? auth.logtoEndpoint,
        auth.getAccountAccessToken,
      ),
    [client, logtoEndpoint, auth.logtoEndpoint, auth.getAccountAccessToken],
  );
  return (
    <LogtoAccountContext.Provider value={resolved}>
      {children}
    </LogtoAccountContext.Provider>
  );
}

export function useLogtoAccountClient(): LogtoAccountClient {
  const client = useContext(LogtoAccountContext);
  if (client === undefined) {
    throw new Error("useLogtoAccountClient needs a LogtoAccountProvider");
  }
  return client;
}
