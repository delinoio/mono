// SPDX-License-Identifier: Apache-2.0

/** Production origin of the SandCrew control plane. */
export const DEFAULT_API_ORIGIN = "https://sandcrew.api.delino.io";

/** The Logto API resource indicator of the control plane. */
export const API_RESOURCE = "https://sandcrew.api.delino.io";

/**
 * The API resource scope that the control plane requires in every user
 * access token. The console always requests it.
 */
export const REQUIRED_API_SCOPE = "sandcrew:use";

/** Account settings live in delino-accounts. */
export const ACCOUNTS_URL = "https://accounts.delino.io";

/**
 * The SandRun console, which owns organizations, members and runner
 * profiles. SandCrew has no member pages.
 */
export const SANDRUN_CONSOLE_URL = "https://sandrun.delino.io";

/** The members page of an organization in the SandRun console. */
export function sandrunMembersUrl(organizationId: string): string {
  return `${SANDRUN_CONSOLE_URL}/orgs/${encodeURIComponent(organizationId)}/members`;
}

/** The runner profiles page of an organization in the SandRun console. */
export function sandrunProfilesUrl(organizationId: string): string {
  return `${SANDRUN_CONSOLE_URL}/orgs/${encodeURIComponent(organizationId)}/profiles`;
}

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
      ownsand: "https://ownsand.delino.localhost/",
      sandrun: "https://sandrun.delino.localhost/",
      sandcrew: "https://sandcrew.delino.localhost/",
    };
  }
  return {
    accounts: ACCOUNTS_URL,
    ownsand: "https://ownsand.delino.io",
    sandrun: SANDRUN_CONSOLE_URL,
    sandcrew: "https://sandcrew.delino.io",
  };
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
  readonly PUBLIC_SANDCREW_MOCK_API?: string;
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
  // The URL parser drops empty user information and embedded ASCII tabs and
  // line breaks. Reject them in the written authority.
  if (/[@\t\r\n]/.test(authority)) {
    throw new Error(
      `${name} must use an authority without @, tabs or line breaks`,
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
  const mock = normalizeMockFlag(env.PUBLIC_SANDCREW_MOCK_API);
  if (mock !== "" && mock !== "true" && mock !== "false") {
    throw new Error("PUBLIC_SANDCREW_MOCK_API must be true or false");
  }
  if (mock === "true") {
    if (options.production) {
      throw new Error(
        "PUBLIC_SANDCREW_MOCK_API must not be set for a production build",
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
