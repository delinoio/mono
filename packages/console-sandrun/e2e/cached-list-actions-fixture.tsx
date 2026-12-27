// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { RequestState } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import {
  type GetOwnSandLinkResponse,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type CancelRequestRequest,
  type Request,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";
import { matchQuery } from "@tanstack/react-query";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { createQueryClient, resetWorkLists } from "../src/api.ts";
import { MockAuthProvider } from "../src/auth.tsx";
import { API_RESOURCE, AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

const reads = {
  overview: OwnSandLinkService.method.getOwnSandLink,
  "dev-sessions": DevSessionService.method.listDevSessions,
  integrations: GitHubService.method.listGitHubInstallations,
  profiles: RunnerProfileService.method.listRunnerProfiles,
  requests: WorkService.method.listRequests,
  runners: WorkService.method.listRunners,
};
const writes = new Set([
  "CancelRequest",
  "DeleteDevSession",
  "DeleteRunner",
  "DeleteRunnerProfile",
  "UnlinkGitHubInstallation",
  "UpdateGitHubInstallation",
  "UpdateRunnerProfile",
]);

const params = new URLSearchParams(window.location.search);
const route = params.get("page");
if (route === null || !Object.hasOwn(reads, route)) {
  throw new Error("Missing fixture page");
}
const page = route as keyof typeof reads;
const read: DescMethodUnary = reads[page];
const queryClient = createQueryClient();
let seededRequests: Request[] = [];
const mock = createMockTransport({
  onSeededRequests(organizationId, requests) {
    if (organizationId === MOCK_IDS.acme) seededRequests = requests;
  },
});
function queuedRequest() {
  const request = seededRequests.find(
    ({ requestId }) => requestId === MOCK_IDS.queuedJob,
  );
  if (request === undefined) throw new Error("Missing queued request");
  return request;
}
const mutations: string[] = [];
const cancelAttempts: number[] = [];
let error: Code | undefined;
let replacementOrg: string | undefined;
let listGate: Promise<void> | undefined;
let releaseGate: (() => void) | undefined;
function holdList() {
  listGate = new Promise((resolve) => {
    releaseGate = resolve;
  });
}
if (params.has("hold-list")) holdList();

const transport: Transport = {
  ...mock,
  async unary(method, ...args) {
    if (writes.has(method.name)) mutations.push(method.name);
    if (method.name === WorkService.method.cancelRequest.name) {
      const input = args[3] as CancelRequestRequest;
      // -1 marks a confirmation that sent no expected attempt.
      cancelAttempts.push(input.expectedStartAttempts ?? -1);
    }
    if (method.name !== read.name) return mock.unary(method, ...args);
    if (listGate !== undefined) await listGate;
    if (error !== undefined)
      throw new ConnectError("Fixture read failed", error);
    const response = await mock.unary(method, ...args);
    if (page === "overview" && replacementOrg !== undefined) {
      const message = response.message as GetOwnSandLinkResponse;
      if (message.link !== undefined) {
        message.link = {
          ...message.link,
          ownsandOrganizationId: replacementOrg,
        };
      }
    }
    return response;
  },
};

const queryKey = createConnectQueryKey({
  schema: read,
  cardinality: undefined,
});
const fixture = {
  async refresh(code?: Code, confirmLabel?: string) {
    error = code;
    let clicked = false;
    const unsubscribe = queryClient.getQueryCache().subscribe((event) => {
      if (
        confirmLabel === undefined ||
        clicked ||
        event.type !== "updated" ||
        event.action.type !== "error" ||
        !matchQuery({ queryKey }, event.query)
      ) {
        return;
      }
      // Exercise the original submit handler before React observes the error.
      const button = Array.from(
        document.querySelectorAll<HTMLButtonElement>(
          '[role="alertdialog"] button, [role="dialog"] button',
        ),
      ).find((candidate) => candidate.textContent?.trim() === confirmLabel);
      if (button) {
        clicked = true;
        button.click();
      }
    });
    try {
      await queryClient.refetchQueries({ queryKey, type: "active" });
    } finally {
      unsubscribe();
    }
    return clicked;
  },
  recover(nextOrganization?: string) {
    error = undefined;
    replacementOrg = nextOrganization;
  },
  resetRequests() {
    holdList();
    void resetWorkLists(queryClient, transport, MOCK_IDS.acme);
  },
  releaseList() {
    releaseGate?.();
    releaseGate = undefined;
    listGate = undefined;
  },
  /** Requeues the stored request, so the mock checks the new attempt. */
  async advanceRequestAttempt() {
    queuedRequest().startAttempts = 1;
    await queryClient.refetchQueries({ queryKey, type: "active" });
  },
  queuedRequestCanceled: () => queuedRequest().state === RequestState.CANCELED,
  cancelAttempts,
  mutations,
};

declare global {
  interface Window {
    sandrunCachedListActions: typeof fixture;
  }
}

window.sandrunCachedListActions = fixture;
const orgPath = `/orgs/${MOCK_IDS.acme}`;
window.history.replaceState(
  null,
  "",
  page === "overview" ? orgPath : `${orgPath}/${page}`,
);
createRoot(document.getElementById("root")!).render(
  <MockAuthProvider>
    <Console
      config={{
        apiOrigin: API_RESOURCE,
        authMode: AuthMode.Mock,
        logto: undefined,
      }}
      queryClient={queryClient}
      transport={transport}
    />
  </MockAuthProvider>,
);
