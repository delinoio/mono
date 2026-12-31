// SPDX-License-Identifier: Apache-2.0
import {
  type GitHubCallback,
  parseGitHubCallback,
  stripCallbackFromAddress,
} from "./github-callback.ts";
import { takeSecretFromAddress } from "../../../src/shared/invitation-secret.ts";
import { parseRoute, RouteId } from "./router.tsx";

/** The routes whose address carries a one-time secret or callback. */
export type EntryRouteId = RouteId.Invitation | RouteId.GitHubSetup;

/** The values that an entry address carries, read once and kept in memory. */
export interface EntryInput {
  invitationSecret?: string;
  githubCallback?: GitHubCallback;
}

/**
 * Reads the entry values of a route from the address and removes them from
 * the address bar without a navigation.
 */
export function takeEntryInputFromAddress(
  id: EntryRouteId,
  location: Pick<Location, "origin" | "hash" | "pathname" | "search">,
  history: Pick<History, "replaceState">,
): EntryInput {
  if (id === RouteId.Invitation) {
    return { invitationSecret: takeSecretFromAddress(location, history) };
  }
  const githubCallback = parseGitHubCallback(location.search);
  stripCallbackFromAddress(location, history);
  return { githubCallback };
}

/**
 * The entry values that bootstrap captured from the first address, before
 * it waits for the initial language catalog. The first entry route visit
 * takes them over; they never serve a later visit
 * (docs/apps-sandrun-console-foundation.md).
 */
export interface InitialEntry {
  readonly id: EntryRouteId;
  readonly input: EntryInput;
  /** True once an entry route has mounted; the capture is then spent. */
  claimed: boolean;
}

/**
 * Captures and cleans the entry address when the first address is an entry
 * route; returns undefined for every other address and leaves it unchanged.
 */
export function captureInitialEntry(
  location: Pick<Location, "origin" | "hash" | "pathname" | "search">,
  history: Pick<History, "replaceState">,
): InitialEntry | undefined {
  const { id } = parseRoute(location.pathname);
  if (id !== RouteId.Invitation && id !== RouteId.GitHubSetup) {
    return undefined;
  }
  return {
    id,
    input: takeEntryInputFromAddress(id, location, history),
    claimed: false,
  };
}
