// SPDX-License-Identifier: Apache-2.0

/** Production origin of the Gateway Cloud API. */
export const DEFAULT_API_ORIGIN = "https://gateway.api.delino.io";

/** The fixed development listener of the Gateway Cloud API. */
export const DEVELOPMENT_API_ORIGIN = "http://127.0.0.1:18800";

/** The Logto API resource indicator of the Gateway Cloud API. */
export const API_RESOURCE = "https://gateway.api.delino.io";

/** The scope that the API requires in every user access token. */
export const REQUIRED_API_SCOPE = "gateway:manage";

/** Account settings live in Delino Accounts. */
export const ACCOUNTS_URL = "https://accounts.delino.io";

/** Build-time variables of the console. All are public. */
export interface ConsoleBuildEnv {
  readonly PUBLIC_API_ORIGIN?: string;
  readonly PUBLIC_LOGTO_ENDPOINT?: string;
  readonly PUBLIC_LOGTO_APP_ID?: string;
}

export interface LogtoSettings {
  endpoint: string;
  appId: string;
}

export interface ConsoleConfig {
  apiOrigin: string;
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

/** Reads the console configuration from the build environment. */
export function readConsoleConfig(
  env: ConsoleBuildEnv,
  options: { production: boolean },
): ConsoleConfig {
  const apiOrigin = resolveOrigin(
    "PUBLIC_API_ORIGIN",
    env.PUBLIC_API_ORIGIN,
    options.production ? DEFAULT_API_ORIGIN : DEVELOPMENT_API_ORIGIN,
  );
  const endpoint = (env.PUBLIC_LOGTO_ENDPOINT ?? "").trim();
  const appId = (env.PUBLIC_LOGTO_APP_ID ?? "").trim();
  const origin =
    endpoint === ""
      ? undefined
      : resolveOrigin("PUBLIC_LOGTO_ENDPOINT", endpoint, endpoint);
  return {
    apiOrigin,
    logto:
      origin === undefined || appId === ""
        ? undefined
        : { endpoint: origin, appId },
  };
}
