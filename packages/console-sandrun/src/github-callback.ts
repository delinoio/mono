// SPDX-License-Identifier: Apache-2.0

/**
 * The GitHub App setup callback: GitHub returns to `/github/setup` with
 * `installation_id`, `code` and `state` in the query. The console keeps them
 * only in memory until it sends them to `LinkGitHubInstallation`, and
 * removes them from the address bar at once.
 */

/** The query parameters of the callback. */
export enum GitHubCallbackParam {
  InstallationId = "installation_id",
  Code = "code",
  State = "state",
  SetupAction = "setup_action",
}

export interface GitHubCallback {
  githubInstallationId: bigint;
  code: string;
  state: string;
}

const MAX_INT64 = 2n ** 63n - 1n;

/**
 * The longest `code` and `state` the API accepts, in UTF-8 bytes. They
 * mirror `maxCodeLength` and `maxStateLength` in the SandRun API GitHub
 * service; the API rejects a longer value, so the console treats it as an
 * invalid address instead of sending requests that cannot succeed.
 */
export const MAX_CALLBACK_CODE_BYTES = 512;
export const MAX_CALLBACK_STATE_BYTES = 128;

const utf8 = new TextEncoder();

function utf8Length(value: string): number {
  return utf8.encode(value).length;
}

/** Parses the callback query; undefined when a value is missing or invalid. */
export function parseGitHubCallback(
  search: string,
): GitHubCallback | undefined {
  const params = new URLSearchParams(search);
  const id = params.get(GitHubCallbackParam.InstallationId) ?? "";
  const code = params.get(GitHubCallbackParam.Code) ?? "";
  const state = params.get(GitHubCallbackParam.State) ?? "";
  if (
    !/^[1-9][0-9]{0,18}$/.test(id) ||
    code === "" ||
    state === "" ||
    utf8Length(code) > MAX_CALLBACK_CODE_BYTES ||
    utf8Length(state) > MAX_CALLBACK_STATE_BYTES
  ) {
    return undefined;
  }
  const githubInstallationId = BigInt(id);
  if (githubInstallationId > MAX_INT64) {
    return undefined;
  }
  return { githubInstallationId, code, state };
}

/**
 * Removes the callback parameters (and every other query parameter) from
 * the address bar without a navigation.
 */
export function stripCallbackFromAddress(
  location: Pick<Location, "origin" | "pathname" | "search" | "hash">,
  history: Pick<History, "replaceState">,
): void {
  if (location.search !== "") {
    // A pathname that starts with two slashes can be read as a host.
    history.replaceState(
      null,
      "",
      location.origin + location.pathname + location.hash,
    );
  }
}
