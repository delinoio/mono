// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { QueryClient } from "@tanstack/react-query";
import { TokenRefreshError } from "delino-auth";
import type { Translate } from "./i18n.tsx";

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
export function errorMessage(error: unknown, t: Translate): string {
  switch (ConnectError.from(error).code) {
    case Code.Unauthenticated:
      return t("form.sessionEnded");
    case Code.PermissionDenied:
      return t("cloud.accessDenied");
    case Code.NotFound:
      return t("cloud.installationNotAvailable");
    case Code.InvalidArgument:
      return t("form.checkYourInputAndTry");
    case Code.FailedPrecondition:
      return t("cloud.installationChanged");
    case Code.AlreadyExists:
      return t("cloud.installationNameInUse");
    case Code.ResourceExhausted:
      return t("cloud.installationLimitReached");
    default:
      return t("form.couldNotVerifyTheResult");
  }
}
