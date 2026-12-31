// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { createAccessTokenInterceptor } from "delino-auth/connect";

/**
 * The Connect transport of a product: binary Connect protocol to the absolute
 * API origin, with the Logto access token of the signed-in user. It refuses to
 * send the token to any other origin.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
): Transport {
  const auth = createAccessTokenInterceptor(origin, getAccessToken);
  return createConnectTransport({
    baseUrl: origin,
    useBinaryFormat: true,
    interceptors: [auth],
  });
}
