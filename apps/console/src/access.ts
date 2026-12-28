// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

/**
 * The messages that the product APIs send with `unavailable` when they cannot
 * check the access of the caller: the organization directory answer of
 * SandRun, OwnSand, SandFlow and Gateway, and the membership check of SandCrew
 * (`membership.ErrUnavailable`). Keep them equal to the server messages.
 */
const ACCESS_CHECK_UNAVAILABLE_MESSAGES: ReadonlySet<string> = new Set([
  "organization directory unavailable",
  "The membership cannot be checked right now. Try again in a moment.",
]);

/**
 * Tells whether a failed product request means that the user has no access, so
 * that the Console hides the product. A denied request and a failed access
 * check hide it. Any other transient failure (for example `unavailable` from a
 * single read or write) stays in the page that made the request, so the page
 * keeps its content and drafts and its own retry, and a pending creation keeps
 * its request ID.
 */
export function blocksProduct(error: unknown) {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.PermissionDenied) return true;
  return (
    error.code === Code.Unavailable &&
    ACCESS_CHECK_UNAVAILABLE_MESSAGES.has(error.rawMessage)
  );
}
