// SPDX-License-Identifier: Apache-2.0

import { resolveOrigin } from "delino-auth/origin";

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
