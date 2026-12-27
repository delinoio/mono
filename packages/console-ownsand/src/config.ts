// SPDX-License-Identifier: Apache-2.0

/** Production origin of the OwnSand control plane. */
export const DEFAULT_API_ORIGIN = "https://ownsand.api.delino.io";

/** The Logto API resource indicator of the control plane. */
export const API_RESOURCE = "https://ownsand.api.delino.io";

/**
 * The API resource scope that the control plane requires in every user
 * access token. The console always requests it.
 */
export const REQUIRED_API_SCOPE = "ownsand:use";

/**
 * The production origin of Delino Accounts. The messages of the control plane
 * name this origin in every environment.
 */
export const PRODUCTION_ACCOUNTS_URL = "https://accounts.delino.io";

/** Whether `hostname` belongs to local development through portless. */
function isLocalDelinoHost(hostname: string): boolean {
  return hostname.toLowerCase().endsWith(".delino.localhost");
}

function currentHostname(): string {
  return typeof window !== "undefined" ? window.location.hostname : "";
}

/**
 * The Delino Accounts origin for a console that runs on `hostname`: the local
 * Delino Accounts for a `.delino.localhost` console, whose control plane reads
 * billing accounts from the local accounts-api, and production everywhere else.
 */
export function accountsUrl(hostname: string): string {
  return isLocalDelinoHost(hostname)
    ? "https://accounts.delino.localhost"
    : PRODUCTION_ACCOUNTS_URL;
}

/** Account settings and billing live in Delino Accounts. */
export const ACCOUNTS_URL = accountsUrl(currentHostname());

/** URLs of sibling Delino consoles for the shared app switcher. */
export interface SuiteAppUrls {
  accounts: string;
  ownsand: string;
  sandrun: string;
  sandcrew: string;
}

/**
 * Resolves sibling Delino console URLs, matching `.delino.localhost` during
 * local portless development and `.delino.io` everywhere else.
 */
export function suiteAppUrls(): SuiteAppUrls {
  if (isLocalDelinoHost(currentHostname())) {
    return {
      accounts: "https://accounts.delino.localhost/",
      ownsand: "https://console.delino.localhost/products/ownsand",
      sandrun: "https://console.delino.localhost/products/sandrun",
      sandcrew: "https://console.delino.localhost/products/sandcrew",
    };
  }
  return {
    accounts: "https://accounts.delino.io/",
    ownsand: "https://console.delino.io/products/ownsand",
    sandrun: "https://console.delino.io/products/sandrun",
    sandcrew: "https://console.delino.io/products/sandcrew",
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
  readonly PUBLIC_OWNSAND_MOCK_API?: string;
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

/**
 * Validates an http or https origin without path, query, fragment, backslash
 * or credentials.
 */
export function resolveOrigin(
  name: string,
  value: string | undefined,
  fallback: string,
): string {
  const origin = value?.trim() || fallback;
  let url: URL;
  try {
    url = new URL(origin);
  } catch {
    throw new Error(`${name} is not a valid URL`);
  }
  if (url.username !== "" || url.password !== "") {
    throw new Error(`${name} must not contain credentials`);
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new Error(`${name} must use http or https`);
  }
  // The URL parser can normalize extra or missing scheme slashes, backslashes
  // and dot segments to a bare origin. Check the written shape as well.
  const authority = /^https?:\/\/([^/?#\\]+)\/?$/i.exec(origin)?.[1];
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
 * The syntax of an OAuth client identifier: `client-id = *VSCHAR` with
 * `VSCHAR = %x20-7E` (RFC 6749 Appendix A.1). The caller rejects the empty
 * string separately, because a blank ID means that Logto is not configured.
 */
const OAUTH_CLIENT_ID_PATTERN = /^[\x20-\x7E]+$/;

/**
 * Normalizes the raw mock setting. `readConsoleConfig` and the value that the
 * bundler inlines for `src/index.tsx` both use it, so the auth mode and the
 * API transport always follow one decision.
 */
export function normalizeMockFlag(value: string | undefined): string {
  return (value ?? "").trim();
}

/**
 * One OAuth scope token, `1*( %x21 / %x23-5B / %x5D-7E )` in RFC 6749
 * section 3.3: printable ASCII except space, double quote and backslash.
 */
const SCOPE_TOKEN = /^[\x21\x23-\x5B\x5D-\x7E]+$/;

/**
 * Splits the raw `PUBLIC_LOGTO_SCOPES` value into optional scopes in order
 * and without the built-in scope. Only ASCII space, tab,
 * CR and LF separate tokens, so a no-break space or another Unicode
 * whitespace character fails the token check instead of splitting silently.
 * The error names the variable and omits the value.
 */
function parseOptionalScopes(value: string | undefined): string[] {
  const scopes: string[] = [];
  for (const scope of (value ?? "").split(/[ \t\r\n]+/)) {
    if (scope === "") {
      continue;
    }
    if (!SCOPE_TOKEN.test(scope)) {
      throw new Error(
        "PUBLIC_LOGTO_SCOPES must contain only scope tokens of printable ASCII without spaces, double quotes or backslashes, separated by spaces",
      );
    }
    if (scope !== REQUIRED_API_SCOPE) {
      scopes.push(scope);
    }
  }
  return scopes;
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
  const mock = normalizeMockFlag(env.PUBLIC_OWNSAND_MOCK_API);
  if (mock !== "" && mock !== "true" && mock !== "false") {
    throw new Error("PUBLIC_OWNSAND_MOCK_API must be true or false");
  }
  if (mock === "true") {
    if (options.production) {
      throw new Error(
        "PUBLIC_OWNSAND_MOCK_API must not be set for a production build",
      );
    }
    return { apiOrigin, authMode: AuthMode.Mock, logto: undefined };
  }
  const endpoint = (env.PUBLIC_LOGTO_ENDPOINT ?? "").trim();
  const appId = (env.PUBLIC_LOGTO_APP_ID ?? "").trim();
  // A supplied application ID must be a valid OAuth client identifier, even
  // when the endpoint is missing. Errors name the variable and omit its value.
  if (appId !== "" && !OAUTH_CLIENT_ID_PATTERN.test(appId)) {
    throw new Error(
      "PUBLIC_LOGTO_APP_ID must be a valid OAuth client identifier: printable ASCII characters only",
    );
  }
  // Validate a supplied endpoint even when the application ID is missing, so
  // a typo fails the build instead of silently showing "not configured".
  const logtoOrigin =
    endpoint === ""
      ? undefined
      : resolveOrigin("PUBLIC_LOGTO_ENDPOINT", endpoint, endpoint);
  // Validate supplied scopes even when the registration is incomplete, like
  // the endpoint, so a typo fails the build instead of reaching the SDK.
  const optionalScopes = parseOptionalScopes(env.PUBLIC_LOGTO_SCOPES);
  const logto =
    logtoOrigin === undefined || appId === ""
      ? undefined
      : {
          endpoint: logtoOrigin,
          appId,
          scopes: [REQUIRED_API_SCOPE, ...optionalScopes],
        };
  return { apiOrigin, authMode: AuthMode.Logto, logto };
}
