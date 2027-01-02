// SPDX-License-Identifier: Apache-2.0
import type { DescService } from "@bufbuild/protobuf";
import {
  configureTextEncoding,
  getTextEncoding,
} from "@bufbuild/protobuf/wire";
import {
  Code,
  ConnectError,
  createContextKey,
  type Transport,
} from "@connectrpc/connect";
import {
  type ConnectQueryKey,
  createConnectQueryKey,
  createQueryOptions,
} from "@connectrpc/connect-query";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AccountService } from "@delino/accounts-protos/v1/account_pb";
import { BillingAccountService } from "@delino/accounts-protos/v1/billing_account_pb";
import {
  QueryClient,
  type QueryFilters,
  type QueryKey,
} from "@tanstack/react-query";
import { createAccessTokenInterceptor } from "delino-auth/connect";
import { sameBillingAccountId } from "./uuid.ts";

// Protobuf strings are length-delimited, so a leading U+FEFF is data even
// when it is the entire account name. Protobuf-ES defaults to stripping it.
// Keep it in all Accounts binary fields until Protobuf-ES does so itself.
const decoder = new TextDecoder("utf-8", { ignoreBOM: true });
const strictDecoder = new TextDecoder("utf-8", {
  ignoreBOM: true,
  fatal: true,
});
configureTextEncoding({
  ...getTextEncoding(),
  decodeUtf8: (bytes, strict) =>
    (strict ? strictDecoder : decoder).decode(bytes),
});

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
  // Keep the check in the interceptor, which runs it with no await before the
  // send.
  const auth = createAccessTokenInterceptor(origin, getAccessToken, (req) => {
    if (!req.contextValues.get(sendAllowedKey)()) {
      throw new ConnectError(
        "the request was not sent",
        Code.Canceled,
        undefined,
        undefined,
        new SendNotAllowedError(),
      );
    }
  });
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

/**
 * Query options for the caller's profile. The profile record inside the
 * response is required: a successful response without it is an incomplete
 * read, so it fails like a read error and the page offers a retry instead of
 * a form that would save blank defaults over the stored profile.
 */
export function accountProfileQueryOptions(transport: Transport) {
  const options = createQueryOptions(
    AccountService.method.getProfile,
    {},
    { transport },
  );
  const queryFn: typeof options.queryFn = async (context) => {
    const response = await options.queryFn(context);
    if (response.profile === undefined) {
      throw new ConnectError(
        "GetProfile response is missing the profile",
        Code.Internal,
      );
    }
    return response;
  };
  return { ...options, queryFn };
}

/**
 * Query options for the caller's preferences, with the same incomplete-read
 * check as `accountProfileQueryOptions`: a response without the preferences
 * record is a retryable failure and never opens the form with defaults.
 */
export function accountPreferencesQueryOptions(transport: Transport) {
  const options = createQueryOptions(
    AccountService.method.getPreferences,
    {},
    { transport },
  );
  const queryFn: typeof options.queryFn = async (context) => {
    const response = await options.queryFn(context);
    if (response.preferences === undefined) {
      throw new ConnectError(
        "GetPreferences response is missing the preferences",
        Code.Internal,
      );
    }
    return response;
  };
  return { ...options, queryFn };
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

/** Invalidates the cached queries of `service` for one billing account. */
export function invalidateBillingAccountService(
  queryClient: QueryClient,
  service: DescService,
  billingAccountId: string,
): Promise<void> {
  return queryClient.invalidateQueries({
    queryKey: createConnectQueryKey({
      schema: service,
      cardinality: undefined,
    }),
    predicate: ({ queryKey }) => {
      const { input } = (queryKey as ConnectQueryKey)[1];
      const cachedId =
        input === "skipped" ? undefined : input?.billingAccountId;
      return (
        typeof cachedId === "string" &&
        sameBillingAccountId(cachedId, billingAccountId)
      );
    },
  });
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
