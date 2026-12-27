// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create } from "@bufbuild/protobuf";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
} from "@connectrpc/connect-query";
import {
  SandboxService,
  ListSandboxesResponseSchema,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  ListSnapshotsResponseSchema,
  ListTemplatesResponseSchema,
} from "@delino/ownsand-protos/v1/snapshot_pb";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
import { AuthContextProvider } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import { I18nProvider, loadInitialLanguage } from "../src/i18n.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../src/mock/mock-api.ts";
import {
  LIST_SURFACES,
  snapshotListOptions,
  templateListOptions,
} from "../src/snapshot-lists.ts";

declare global {
  interface Window {
    deviceRemovalFixture: {
      requests: number;
      completed: number;
      invalidated: Set<string>;
      seededLists: string[];
      invalidatedLists: Set<string>;
      sandboxListCount(): number;
      latePushes: string[];
      release?: () => void;
      backAtDefaultPriority(): void;
    };
  }
}

let deferNextPop = false;
const fixture: Window["deviceRemovalFixture"] = {
  requests: 0,
  completed: 0,
  invalidated: new Set(),
  seededLists: [],
  invalidatedLists: new Set(),
  sandboxListCount: () =>
    queryClient.getQueryCache().findAll({
      queryKey: createConnectQueryKey({
        schema: SandboxService.method.listSandboxes,
        cardinality: "infinite",
      }),
    }).length,
  latePushes: [],
  backAtDefaultPriority() {
    deferNextPop = true;
    history.back();
  },
};
window.deviceRemovalFixture = fixture;
// Register before the router so this fixture can defer its popstate handler
// for one real traversal. React classifies popstate as discrete. Keep the
// DOM dispatch type, but let React see a default-priority event type.
window.addEventListener("popstate", (event) => {
  if (!deferNextPop) return;
  deferNextPop = false;
  event.stopImmediatePropagation();
  queueMicrotask(() => {
    const replay = new PopStateEvent("popstate");
    Object.defineProperty(replay, "type", { value: "ownsand-e2e-navigation" });
    window.dispatchEvent(replay);
  });
});
const mock = createMockTransport();
const transport: typeof mock = {
  ...mock,
  async unary(method, ...args) {
    if (method.name !== "RemoveDevice") return mock.unary(method, ...args);
    fixture.requests++;
    await new Promise<void>((resolve) => {
      fixture.release = resolve;
    });
    return mock.unary(method, ...args);
  },
};
const organizationId = MOCK_IDS.acme;
const queryClient = createQueryClient();
// Seed the paginated entries that the pages read, so invalidation of those
// exact entries is observable before the lists are visited.
const seededHashes = new Map<string, string>();
function seedList<T>(name: string, queryKey: readonly unknown[], page: T) {
  queryClient.setQueryData(queryKey, { pages: [page], pageParams: [""] });
  const query = queryClient.getQueryCache().find({ queryKey, exact: true });
  if (!query) throw new Error(`Missing seeded entry: ${name}`);
  seededHashes.set(query.queryHash, name);
  fixture.seededLists.push(name);
}
// Match the unfiltered first load of the Sandboxes page. The e2e test fails if
// that page creates a different entry.
seedList(
  "sandboxes",
  createInfiniteQueryOptions(
    SandboxService.method.listSandboxes,
    {
      organizationId,
      pageSize: 50,
      pageToken: "",
      includeEnded: false,
    },
    {
      transport,
      pageParamKey: "pageToken",
      getNextPageParam: (last) => last.nextPageToken || undefined,
    },
  ).queryKey,
  create(ListSandboxesResponseSchema),
);
for (const surface of LIST_SURFACES) {
  seedList(
    `snapshots:${surface}`,
    snapshotListOptions(transport, organizationId, surface).queryKey,
    create(ListSnapshotsResponseSchema),
  );
  seedList(
    `templates:${surface}`,
    templateListOptions(transport, organizationId, surface).queryKey,
    create(ListTemplatesResponseSchema),
  );
}
queryClient.getQueryCache().subscribe((event) => {
  if (event.type === "updated" && event.action.type === "invalidate") {
    const key = event.query.queryKey[1] as { serviceName?: string } | undefined;
    if (key?.serviceName) fixture.invalidated.add(key.serviceName);
    const seeded = seededHashes.get(event.query.queryHash);
    if (seeded) fixture.invalidatedLists.add(seeded);
  }
});
queryClient.getMutationCache().subscribe((event) => {
  if (event.type === "updated" && event.action.type === "success") {
    fixture.completed++;
  }
});

const organization = `/orgs/${organizationId}`;
history.replaceState(null, "", `${organization}/sandboxes`);
history.pushState(null, "", `${organization}/devices/${MOCK_IDS.buildBox}`);
const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(
  <I18nProvider initial={await loadInitialLanguage()}>
    <AuthContextProvider
      value={{
        isLoading: false,
        isAuthenticated: true,
        userId: MOCK_USER,
        signIn: async () => {},
        signInFailed: false,
        signOut: async () => {},
        signOutFailed: false,
        getAccessToken: async () => undefined,
      }}
    >
      <Console
        config={CONSOLE_CONFIG}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  </I18nProvider>,
);
