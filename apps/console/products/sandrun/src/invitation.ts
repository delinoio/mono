// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

/**
 * Invitation links carry the secret in the URL fragment, so it does not
 * reach the static host's logs. The console reads the fragment, removes it
 * from the address bar and keeps the secret only in component state; it
 * stores nothing in browser storage (docs/apps-sandrun-console-foundation.md).
 */

/**
 * Codes of a failed acceptance that do not show whether the server stored the
 * membership, for example after a lost reply. Every other code rejects the
 * call before anything is stored.
 */
const UNKNOWN_ACCEPT_OUTCOMES: ReadonlySet<Code> = new Set([
  Code.Canceled,
  Code.Unknown,
  Code.DeadlineExceeded,
  Code.Internal,
  Code.Unavailable,
]);

/** Reports whether a failed acceptance can still have joined the caller. */
export function mayHaveAccepted(error: unknown): boolean {
  return UNKNOWN_ACCEPT_OUTCOMES.has(ConnectError.from(error).code);
}
