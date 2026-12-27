// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  type Interceptor,
  type StreamRequest,
  type UnaryRequest,
} from "@connectrpc/connect";
import { TokenRefreshError } from "./token-refresh.ts";

/**
 * Sends each Connect request to `origin` with the access token of the signed-in
 * user. It never asks for a token for another origin.
 *
 * `checkBeforeSend` can stop a request that has its token: it throws, and the
 * request is not sent. It runs with no `await` between it and the send, so what
 * it checks cannot change before the request leaves.
 */
export function createAccessTokenInterceptor(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
  checkBeforeSend?: (request: UnaryRequest | StreamRequest) => void,
): Interceptor {
  return (next) => async (request) => {
    if (new URL(request.url).origin !== origin) {
      throw new ConnectError(
        "refusing to send a token to another origin",
        Code.PermissionDenied,
      );
    }
    let token: string | undefined;
    try {
      token = await getAccessToken();
    } catch (error) {
      if (error instanceof TokenRefreshError) {
        // The session may still be valid, so report a transient failure that
        // the query retry policy retries and that keeps cached data. No
        // request is sent without a token, so a write is never replayed.
        throw new ConnectError(
          "could not refresh the access token",
          Code.Unavailable,
          undefined,
          undefined,
          error,
        );
      }
      throw error;
    }
    if (token === undefined) {
      throw new ConnectError("not signed in", Code.Unauthenticated);
    }
    request.header.set("Authorization", `Bearer ${token}`);
    checkBeforeSend?.(request);
    return next(request);
  };
}
