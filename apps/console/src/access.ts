// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

/**
 * The message that every product API sends when it cannot reach the
 * organization directory to check the access of the caller.
 */
const DIRECTORY_UNAVAILABLE_MESSAGE = "organization directory unavailable";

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
    error.rawMessage === DIRECTORY_UNAVAILABLE_MESSAGE
  );
}
