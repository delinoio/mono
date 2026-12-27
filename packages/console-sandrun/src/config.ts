// SPDX-License-Identifier: Apache-2.0

const CONSOLE_URL = "https://console.delino.io";

/** Production origin of the SandRun control plane. */
export const DEFAULT_API_ORIGIN = "https://sandrun.api.delino.io";

/** The Logto API resource indicator of the control plane. */
export const API_RESOURCE = "https://sandrun.api.delino.io";

/**
 * The API resource scope that the control plane requires in every user
 * access token. The console always requests it.
 */
export const REQUIRED_API_SCOPE = "sandrun:use";

/** Account settings live in Delino Accounts. */
export const ACCOUNTS_URL = "https://accounts.delino.io";

/**
 * The OwnSand console, which owns device management (enrollment, device
 * limits including the vCPU overcommit, device removal).
 */
export const OWNSAND_CONSOLE_URL = "https://console.delino.io/products/ownsand";

/** URLs for the Delino Suite app switcher, matching the current environment. */
export function suiteAppUrls(): {
  accounts: string;
  ownsand: string;
  sandrun: string;
  sandcrew: string;
} {
  const host = typeof window !== "undefined" ? window.location.hostname : "";
  if (host.endsWith(".delino.localhost")) {
    return {
      accounts: "https://accounts.delino.localhost/",
      ownsand: "https://console.delino.localhost/products/ownsand",
      sandrun: "https://console.delino.localhost/products/sandrun",
      sandcrew: "https://console.delino.localhost/products/sandcrew",
    };
  }
  return {
    accounts: ACCOUNTS_URL,
    ownsand: OWNSAND_CONSOLE_URL,
    sandrun: "https://console.delino.io/products/sandrun",
    sandcrew: "https://console.delino.io/products/sandcrew",
  };
}

/** The devices page of an OwnSand organization in the OwnSand console. */
export function ownsandDevicesUrl(ownsandOrganizationId: string): string {
  return `${CONSOLE_URL}/orgs/${encodeURIComponent(ownsandOrganizationId)}/ownsand/devices`;
}

/** How the console signs people in. */
export enum AuthMode {
  /** Logto single-page application sign-in. */
  Logto = "logto",
  /**
   * An in-browser fake API with a fake signed-in user, for the development
   * server and the end-to-end suite only. Production builds reject it.
   */
  Mock = "mock",
}

/** Build-time variables of the console. All are public. */
export interface ConsoleBuildEnv {
  readonly PUBLIC_API_ORIGIN?: string;
  readonly PUBLIC_LOGTO_ENDPOINT?: string;
  readonly PUBLIC_LOGTO_APP_ID?: string;
  readonly PUBLIC_LOGTO_SCOPES?: string;
  readonly PUBLIC_SANDRUN_MOCK_API?: string;
}

export interface LogtoSettings {
  endpoint: string;
  appId: string;
  scopes: string[];
}

export interface ConsoleConfig {
  apiOrigin: string;
  authMode: AuthMode;
  /** Undefined when the Logto registration is not configured. */
  logto: LogtoSettings | undefined;
}

/** Validates the written form of an HTTP or HTTPS origin and returns its normalized origin. */
export function resolveOrigin(
  name: string,
  value: string | undefined,
  fallback: string,
): string {
  const input = value?.trim() || fallback;
  let url: URL;
  try {
    url = new URL(input);
  } catch {
    throw new Error(`${name} is not a valid URL`);
  }
  if (url.username !== "" || url.password !== "") {
    throw new Error(`${name} must not contain credentials`);
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new Error(`${name} must use http or https`);
  }
  // URL parsing can remove dot segments and treat backslashes as slashes.
  // Check the written form so a value that hides a path still fails.
  const authority = /^https?:\/\/([^/?#\\]+)\/?$/i.exec(input)?.[1];
  if (url.pathname !== "/" || authority === undefined) {
    throw new Error(
      `${name} must be an origin without a path, query or fragment`,
    );
  }
  // The URL parser drops empty user information, embedded ASCII tabs and line
  // breaks, and leading or trailing C0 control characters. Reject all C0
  // control characters and DEL in the written authority, so that a control
  // character after a colon cannot hide an empty port from the check below.
  if (/[@\u0000-\u001f\u007f]/.test(authority)) {
    throw new Error(
      `${name} must use an authority without @ or control characters`,
    );
  }
  // The URL parser also drops a colon with no port.
  if (authority.endsWith(":")) {
    throw new Error(`${name} must specify a port after the colon`);
  }
  return url.origin;
}

/**
 * Normalizes the raw mock setting. `readConsoleConfig` and the value that the
 * bundler inlines for `src/index.tsx` both use it, so the auth mode and the
 * API transport always follow one decision.
 */
export function normalizeMockFlag(value: string | undefined): string {
  return (value ?? "").trim();
}

/**
 * Reads the console configuration. `production` is true for production
 * builds, which must not enable the mock API.
 */
export function readConsoleConfig(
  env: ConsoleBuildEnv,
  options: { production: boolean },
): ConsoleConfig {
  const apiOrigin = resolveOrigin(
    "PUBLIC_API_ORIGIN",
    env.PUBLIC_API_ORIGIN,
    DEFAULT_API_ORIGIN,
  );
  const mock = normalizeMockFlag(env.PUBLIC_SANDRUN_MOCK_API);
  if (mock !== "" && mock !== "true" && mock !== "false") {
    throw new Error("PUBLIC_SANDRUN_MOCK_API must be true or false");
  }
  if (mock === "true") {
    if (options.production) {
      throw new Error(
        "PUBLIC_SANDRUN_MOCK_API must not be set for a production build",
      );
    }
    return { apiOrigin, authMode: AuthMode.Mock, logto: undefined };
  }
  const endpoint = (env.PUBLIC_LOGTO_ENDPOINT ?? "").trim();
  const logtoOrigin =
    endpoint === ""
      ? undefined
      : resolveOrigin("PUBLIC_LOGTO_ENDPOINT", endpoint, endpoint);
  const appId = (env.PUBLIC_LOGTO_APP_ID ?? "").trim();
  const logto =
    logtoOrigin === undefined || appId === ""
      ? undefined
      : {
          endpoint: logtoOrigin,
          appId,
          scopes: [
            REQUIRED_API_SCOPE,
            ...(env.PUBLIC_LOGTO_SCOPES ?? "")
              .split(/\s+/)
              .filter((scope) => scope !== "" && scope !== REQUIRED_API_SCOPE),
          ],
        };
  return { apiOrigin, authMode: AuthMode.Logto, logto };
}
