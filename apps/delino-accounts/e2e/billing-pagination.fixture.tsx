// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { createInfiniteQueryOptions } from "@connectrpc/connect-query";
import {
  BillingAccountRole,
  BillingAccountService,
  ListBillingAccountsResponseSchema,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { onlineManager } from "@tanstack/react-query";
import { createRoot } from "react-dom/client";
import { LIST_PAGE_SIZE, createQueryClient } from "../src/api.ts";
import { Accounts } from "../src/App.tsx";
import { AuthContextProvider, NOT_CONFIGURED } from "../src/auth.tsx";
import { ACCOUNTS_CONFIG } from "../src/build-config.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";

const params = new URLSearchParams(location.search);
const offline = params.has("offline");
const failedRefresh = params.has("failed-refresh");
if (offline) onlineManager.setOnline(false);

const firstAccount = {
  billingAccountId: "0193a1b2-0000-7000-8000-000000000001",
  name: "Acme",
  callerRole: BillingAccountRole.OWNER,
};
const cachedPage = create(ListBillingAccountsResponseSchema, {
  billingAccounts: [firstAccount],
  nextPageToken: failedRefresh ? "" : "cached",
});
let releaseRefresh!: () => void;
const refresh = new Promise<void>((resolve) => {
  releaseRefresh = resolve;
});
const requests: string[] = [];
const retrySignals: AbortSignal[] = [];
let settleRetry: ((succeed: boolean) => void) | undefined;
const transport = createRouterTransport(({ service }) => {
  service(BillingAccountService, {
    async listBillingAccounts({ pageToken }, { signal }) {
      requests.push(pageToken);
      if (failedRefresh) {
        if (requests.length === 1) {
          throw new ConnectError("busy", Code.ResourceExhausted);
        }
        retrySignals.push(signal);
        const succeed = await new Promise<boolean>((resolve) => {
          settleRetry = resolve;
        });
        if (!succeed) throw new ConnectError("busy", Code.ResourceExhausted);
        return { billingAccounts: [{ ...firstAccount, name: "Refreshed" }] };
      }
      if (pageToken === "") {
        await refresh;
        return {
          billingAccounts: [firstAccount],
          nextPageToken: offline ? "cached" : "refreshed",
        };
      }
      return {
        billingAccounts: [
          {
            billingAccountId: "0193a1b2-0000-7000-8000-000000000002",
            name: pageToken === "cached" && !offline ? "Stale" : "Bravo",
            callerRole: BillingAccountRole.OWNER,
          },
        ],
      };
    },
  });
});
const queryClient = createQueryClient();
const { queryKey } = createInfiniteQueryOptions(
  BillingAccountService.method.listBillingAccounts,
  { pageSize: LIST_PAGE_SIZE, pageToken: "" },
  {
    transport,
    pageParamKey: "pageToken",
    getNextPageParam: (last) => last.nextPageToken || undefined,
  },
);
const cachedData = { pages: [cachedPage], pageParams: [""] };
queryClient.setQueryData(queryKey, cachedData);

const cache = queryClient.getQueryCache();
const billingList = cache.find({ queryKey });
let reusedCachedData = false;
let startedRefresh = false;
cache.subscribe((event) => {
  if (event.query !== billingList) return;
  // React subscribes after rendering from the cache and before running the
  // pagination effect. Start a refresh here to exercise that ordering.
  if (event.type === "observerAdded" && !startedRefresh) {
    startedRefresh = true;
    void event.observer.refetch();
  }
  if (
    event.type === "updated" &&
    event.action.type === "success" &&
    event.query.state.fetchMeta?.fetchMore === undefined
  ) {
    reusedCachedData = event.query.state.data === cachedData;
  }
});

const fixture = {
  requests: () => [...requests],
  fetchStatus: () => queryClient.getQueryState(queryKey)?.fetchStatus ?? null,
  reusedCachedData: () => reusedCachedData,
  retryAborts: () => retrySignals.map((signal) => signal.aborted),
  settleRetry: (succeed: boolean) => {
    settleRetry?.(succeed);
    return null;
  },
  releaseRefresh: () => {
    releaseRefresh();
    return null;
  },
};

declare global {
  interface Window {
    billingPaginationFixture: typeof fixture;
  }
}

window.billingPaginationFixture = fixture;
window.history.replaceState(null, "", "/billing");
const initial = await loadInitialLanguage();
createRoot(document.getElementById("root")!).render(
  <I18nProvider initial={initial}>
    <AuthContextProvider
      value={{
        ...NOT_CONFIGURED,
        isAuthenticated: true,
        userId: "billing-pagination-fixture",
      }}
    >
      <Accounts
        config={ACCOUNTS_CONFIG}
        transport={transport}
        queryClient={queryClient}
        checkout={undefined}
      />
    </AuthContextProvider>
  </I18nProvider>,
);
