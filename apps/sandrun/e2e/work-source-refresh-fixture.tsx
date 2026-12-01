// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create, isMessage } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import {
  AgentIntegrationService,
  ListAgentIntegrationsRequestSchema,
} from "@delino/sandrun-protos/v1/agent_integration_pb";
import {
  GitHubService,
  ListGitHubInstallationsRequestSchema,
} from "@delino/sandrun-protos/v1/github_pb";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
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
      const response = await mock.unary(method, ...args);
      if (method.name === listMethod) {
        const input = create(method.input, args[3]);
        if (
          !isMessage(input, ListAgentIntegrationsRequestSchema) &&
          !isMessage(input, ListGitHubInstallationsRequestSchema)
        )
          return response;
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
  const fixture = {
    state: () => ({
      writeStarted,
      writeStatus,
      readCount,
      readReleased,
      readAborted: firstSignal?.aborted ?? null,
      otherAborted: otherSignal?.aborted ?? null,
    }),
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
