// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";

/** The catalog keys that `errorMessage` needs from a product. */
type ErrorMessageKey =
  | "errors.generic"
  | "errors.unauthenticated"
  | "errors.permissionDenied"
  | "errors.notFound"
  | "errors.alreadyExists"
  | "errors.unavailable"
  | "errors.resourceExhausted"
  | "errors.invalidArgument";

/**
 * The message of a failed request in the selected language. Server messages of
 * precondition, argument, conflict and limit errors are shown as received.
 */
export function errorMessage(
  error: unknown,
  t: (key: ErrorMessageKey) => string,
  fallback = t("errors.generic"),
): string {
  if (!(error instanceof ConnectError)) {
    return fallback;
  }
  switch (error.code) {
    case Code.Unauthenticated:
      return t("errors.unauthenticated");
    case Code.PermissionDenied:
      return t("errors.permissionDenied");
    case Code.NotFound:
      return t("errors.notFound");
    case Code.AlreadyExists:
      return error.rawMessage || t("errors.alreadyExists");
    case Code.Unavailable:
      return t("errors.unavailable");
    case Code.ResourceExhausted:
      return error.rawMessage || t("errors.resourceExhausted");
    case Code.InvalidArgument:
    case Code.FailedPrecondition:
      return error.rawMessage || t("errors.invalidArgument");
    default:
      return fallback;
  }
}

/**
 * Whether a failed read can never succeed on a retry, so the page must not
 * keep showing its last loaded data: the resource is gone (`not_found`), the
 * caller lost access (`permission_denied`) or the session ended
 * (`unauthenticated`). Every other error (a network failure, `unavailable`,
 * `internal`, a deadline) is transient, so loaded data stays on screen.
 */
export function isTerminalError(error: unknown): boolean {
  return (
    error instanceof ConnectError &&
    (error.code === Code.NotFound ||
      error.code === Code.PermissionDenied ||
      error.code === Code.Unauthenticated)
  );
}
