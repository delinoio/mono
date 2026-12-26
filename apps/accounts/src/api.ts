// SPDX-License-Identifier: Apache-2.0
import type { DescService } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createContextKey,
  type Interceptor,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { createConnectTransport } from "@connectrpc/connect-web";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  QueryClient,
  type QueryFilters,
  type QueryKey,
} from "@tanstack/react-query";
import { TokenRefreshError } from "delino-auth";

/**
 * Page size of the lists that the pages read in one request. The server
 * lowers larger values to 200.
 */
export const LIST_PAGE_SIZE = 200;

/**
 * A call's last check before it leaves the browser. The transport reads it
 * after it has the access token, because a token refresh can take longer than
 * the time in which the request is still safe to send. A call for which it
 * returns false is not sent and fails as `Code.Canceled` with a
 * `SendNotAllowedError` cause.
 */
export const sendAllowedKey = createContextKey<() => boolean>(() => true, {
  description: "send allowed",
});

/** The cause of a call that `sendAllowedKey` stopped. */
export class SendNotAllowedError extends Error {}

/**
 * The Connect transport of the web app: binary Connect protocol to the
 * absolute accounts-api origin, with the Logto access token of the signed-in
 * user. The token never goes to another origin.
 */
export function createApiTransport(
  origin: string,
  getAccessToken: () => Promise<string | undefined>,
): Transport {
  const auth: Interceptor = (next) => async (req) => {
    if (new URL(req.url).origin !== origin) {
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
    req.header.set("Authorization", `Bearer ${token}`);
    // Keep this check next to `next`, with no await in between.
    if (!req.contextValues.get(sendAllowedKey)()) {
      throw new ConnectError(
        "the request was not sent",
        Code.Canceled,
        undefined,
        undefined,
        new SendNotAllowedError(),
      );
    }
    return next(req);
  };
  return createConnectTransport({
    baseUrl: origin,
    useBinaryFormat: true,
    interceptors: [auth],
  });
}

/** The React Query client: retries only transient read failures. */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 10_000,
        retry: (failures, error) =>
          failures < 2 &&
          error instanceof ConnectError &&
          error.code === Code.Unavailable,
      },
      mutations: { retry: false },
    },
  });
}

/** Invalidates every cached query of the given services. */
export function invalidateServices(
  queryClient: QueryClient,
  ...services: DescService[]
): Promise<void> {
  return Promise.all(
    services.map((schema) =>
      queryClient.invalidateQueries({
        queryKey: createConnectQueryKey({ schema, cardinality: undefined }),
      }),
    ),
  ).then(() => undefined);
}

/** Cancels an active first read whose response could predate a mutation. */
export function cancelPendingFirstRead(
  queryClient: QueryClient,
  filters: { queryKey: QueryKey; exact: boolean },
): Promise<void> | undefined {
  const pendingFirstRead = {
    ...filters,
    type: "active",
    fetchStatus: "fetching",
    predicate: (query) => query.state.data === undefined,
  } satisfies QueryFilters;

  // Invalidation reuses an in-flight fetch without cached data. Cancel the
  // first read so a response from before the mutation cannot make it fresh.
  if (queryClient.getQueryCache().find(pendingFirstRead)) {
    return queryClient.cancelQueries(pendingFirstRead);
  }
}

/** Refreshes the account list after a successful membership change. */
export async function refreshBillingAccounts(
  queryClient: QueryClient,
  scope:
    | typeof BillingAccountService
    | typeof BillingAccountService.method.listBillingAccounts,
): Promise<void> {
  const listKey = createConnectQueryKey({
    schema: BillingAccountService.method.listBillingAccounts,
    cardinality: undefined,
  });
  const cancellation = cancelPendingFirstRead(queryClient, {
    queryKey: listKey,
    exact: false,
  });
  if (cancellation) await cancellation;

  return "method" in scope
    ? invalidateServices(queryClient, scope)
    : queryClient.invalidateQueries({ queryKey: listKey });
}
