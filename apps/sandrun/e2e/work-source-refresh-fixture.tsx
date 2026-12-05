// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create, isMessage } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  createConnectQueryKey,
  createInfiniteQueryOptions,
  createQueryOptions,
} from "@connectrpc/connect-query";
import {
  AgentIntegrationService,
  ListAgentIntegrationsRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  GitHubInstallationSchema,
  GitHubService,
  ListGitHubInstallationsRequestSchema,
} from "@delino/sandrun-protos/v1/github_pb";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { MAX_PAGE_SIZE, createQueryClient } from "../src/api.ts";
import { MockAuthProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";
import { linkedSetupTransport } from "./setup-guidance-fixture.ts";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((finish) => {
    resolve = finish;
  });
  return { promise, resolve };
}

function createFixture() {
  const mode = new URLSearchParams(window.location.search).get("mode");
  const agent = mode === "agent";
  // Organization A (Globex) submits the delayed setup. Organization B (Acme)
  // shows an installations list whose Show more request is held.
  const pagination = mode === "github-pagination";
  const overview = `/orgs/${MOCK_IDS.globex}`;
  const target = mode === "github-list" ? `${overview}/integrations` : overview;
  const listMethod = agent
    ? "ListAgentIntegrations"
    : "ListGitHubInstallations";
  const writeMethod = agent
    ? "CreateAgentIntegration"
    : "LinkGitHubInstallation";
  const mock = linkedSetupTransport(createMockTransport(), []);
  const queryClient = createQueryClient();
  const write = deferred<boolean>();
  const firstRead = deferred<void>();
  const otherRead = deferred<void>();
  let writeStarted = false;
  let writeStatus: "success" | "error" | null = null;
  let readCount = 0;
  let readReleased = false;
  let firstSignal: AbortSignal | undefined;
  let otherSignal: AbortSignal | undefined;
  const nextPage = deferred<void>();
  let nextPageSignal: AbortSignal | undefined;
  let nextPageStarted = false;
  let nextPageReleased = false;
  let submitterReads = 0;
  const SECOND_PAGE_TOKEN = "fixture-installations-page-2";
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === writeMethod) {
        writeStarted = true;
        try {
          if (await write.promise) {
            throw new ConnectError(
              "Setup write rejected",
              Code.InvalidArgument,
            );
          }
          const response = await mock.unary(method, ...args);
          writeStatus = "success";
          return response;
        } catch (error) {
          writeStatus = "error";
          throw error;
        }
      }
      const path = window.location.pathname;
      const secondPage =
        pagination &&
        method.name === listMethod &&
        (args[3] as { pageToken?: string } | undefined)?.pageToken ===
          SECOND_PAGE_TOKEN;
      // The mock rejects the fixture's page token, so serve the second page
      // from a first-page response and replace its rows below.
      const response = await mock.unary(
        method,
        ...(secondPage
          ? ([
              args[0],
              args[1],
              args[2],
              { ...args[3], pageToken: "" },
              ...args.slice(4),
            ] as unknown as typeof args)
          : args),
      );
      if (method.name === listMethod) {
        const input = create(method.input, args[3]);
        if (
          !isMessage(input, ListAgentIntegrationsRequestSchema) &&
          !isMessage(input, ListGitHubInstallationsRequestSchema)
        )
          return response;
        if (
          pagination &&
          isMessage(input, ListGitHubInstallationsRequestSchema)
        ) {
          if (input.organizationId === MOCK_IDS.globex) submitterReads += 1;
          if (input.organizationId === MOCK_IDS.acme) {
            if (input.pageToken === "") {
              Object.assign(response.message, {
                nextPageToken: SECOND_PAGE_TOKEN,
              });
            } else if (input.pageToken === SECOND_PAGE_TOKEN) {
              nextPageStarted = true;
              nextPageSignal = args[0];
              await nextPage.promise;
              nextPageReleased = true;
              Object.assign(response.message, {
                installations: [
                  create(GitHubInstallationSchema, {
                    installationId: "0193b00c-0000-7000-8000-0000000000f2",
                    organizationId: MOCK_IDS.acme,
                    githubInstallationId: 51000002n,
                    githubAccountLogin: "fixture-second-page-org",
                  }),
                ],
                nextPageToken: "",
              });
            }
          }
          return response;
        }
        if (input.organizationId === MOCK_IDS.acme) {
          otherSignal = args[0];
          await otherRead.promise;
        } else if (
          input.organizationId === MOCK_IDS.globex &&
          path === target &&
          (!agent || input.pageSize === 1)
        ) {
          readCount += 1;
          if (readCount === 1) {
            // The mock has already captured the list from before the write.
            firstSignal = args[0];
            await firstRead.promise;
            readReleased = true;
          }
        }
      }
      return response;
    },
  };
  const invalidatedOrganizations = () => {
    const result: Record<string, boolean> = {};
    const queries = queryClient.getQueryCache().findAll({
      queryKey: createConnectQueryKey({
        schema: GitHubService.method.listGitHubInstallations,
        cardinality: undefined,
      }),
    });
    for (const query of queries) {
      const props = query.queryKey[1] as {
        input?: { organizationId?: string };
      };
      const organizationId = props.input?.organizationId;
      if (organizationId !== undefined) {
        result[organizationId] = query.state.isInvalidated;
      }
    }
    return result;
  };
  const fixture = {
    state: () => ({
      writeStarted,
      writeStatus,
      readCount,
      readReleased,
      readAborted: firstSignal?.aborted ?? null,
      otherAborted: otherSignal?.aborted ?? null,
      nextPageStarted,
      nextPageReleased,
      nextPageAborted: nextPageSignal?.aborted ?? null,
      submitterReads,
      // Whether the cached GitHub queries of each organization are stale.
      invalidated: invalidatedOrganizations(),
    }),
    releaseNextPage: nextPage.resolve,
    // Caches the submitting organization's installations list before the
    // delayed setup completes, so the refresh has data to invalidate.
    seedSubmitterList: () =>
      queryClient
        .prefetchInfiniteQuery(
          createInfiniteQueryOptions(
            GitHubService.method.listGitHubInstallations,
            {
              organizationId: MOCK_IDS.globex,
              pageSize: MAX_PAGE_SIZE,
              pageToken: "",
            },
            {
              transport,
              pageParamKey: "pageToken",
              getNextPageParam: (page) => page.nextPageToken || undefined,
            },
          ),
        )
        .then(() => null),
    finishWrite: write.resolve,
    releaseFirstRead: firstRead.resolve,
    startOtherRead: () => {
      const input = { organizationId: MOCK_IDS.acme, pageSize: 1 };
      const options = { transport };
      const result = agent
        ? queryClient.fetchQuery(
            createQueryOptions(
              AgentIntegrationService.method.listAgentIntegrations,
              input,
              options,
            ),
          )
        : queryClient.fetchQuery(
            createQueryOptions(
              GitHubService.method.listGitHubInstallations,
              input,
              options,
            ),
          );
      void result.catch(() => {});
    },
    releaseOtherRead: otherRead.resolve,
  };
  return { agent, fixture, queryClient, transport };
}

declare global {
  interface Window {
    workSourceRefresh: ReturnType<typeof createFixture>["fixture"];
  }
}

const { agent, fixture, queryClient, transport } = createFixture();
window.workSourceRefresh = fixture;
window.history.replaceState(
  null,
  "",
  agent
    ? `/orgs/${MOCK_IDS.globex}/integrations`
    : "/github/setup?installation_id=51000001&code=fixture-code&state=mock-state",
);
createRoot(document.getElementById("root")!).render(
  <MockAuthProvider>
    <Console
      config={{
        apiOrigin: "https://api.test",
        authMode: AuthMode.Mock,
        logto: undefined,
      }}
      queryClient={queryClient}
      transport={transport}
    />
  </MockAuthProvider>,
);
