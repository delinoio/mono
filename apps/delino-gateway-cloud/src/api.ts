// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { QueryClient } from "@tanstack/react-query";
import { TokenRefreshError } from "./auth.tsx";

export type TokenSource = () => Promise<string | undefined>;

/**
 * The Connect transport to the API with the access token of the user. It
 * reports an ended session, also when the server rejects the token.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: TokenSource,
  onSessionEnd: () => void,
): Transport {
  const auth: Interceptor = (next) => async (req) => {
    let token: string | undefined;
    try {
      token = await getAccessToken();
    } catch (error) {
      if (!(error instanceof TokenRefreshError)) throw error;
      // The session may still be valid, so report a transient failure.
      throw new ConnectError(
        "could not refresh the access token",
        Code.Unavailable,
        undefined,
        undefined,
        error,
      );
    }
    if (token === undefined) {
      onSessionEnd();
      throw new ConnectError("not signed in", Code.Unauthenticated);
    }
    req.header.set("Authorization", `Bearer ${token}`);
    try {
      return await next(req);
    } catch (error) {
      if (ConnectError.from(error).code === Code.Unauthenticated) {
        onSessionEnd();
      }
      throw error;
    }
  };
  return createConnectTransport({ baseUrl: origin, interceptors: [auth] });
}

/** Retries only transient read failures and keeps no result of a closed page. */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        gcTime: 0,
        retry: (failures, error) =>
          failures < 2 &&
          error instanceof ConnectError &&
          error.code === Code.Unavailable,
      },
    },
  });
}

/** A message that is safe to show. Server details stay out of the page. */
export function errorMessage(error: unknown): string {
  switch (ConnectError.from(error).code) {
    case Code.Unauthenticated:
      return "Your session ended. Sign in again.";
    case Code.PermissionDenied:
      return "Access denied. Your account cannot manage installations.";
    case Code.NotFound:
      return "This installation is not available. It may be revoked. Refresh the list.";
    case Code.InvalidArgument:
      return "Check your input and try again.";
    case Code.FailedPrecondition:
      return "The installation changed. Close this dialog, refresh the list and review the current policy.";
    default:
      return "Could not verify the result. Check your connection and the current state before you retry.";
  }
}
