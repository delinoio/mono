// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, createClient } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { GitHubService } from "@delino/sandrun-protos/v1/github_pb";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
import { MockAuthProvider } from "../src/auth.tsx";
import { API_RESOURCE, AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";
import { runnerGroupFixture } from "./runner-group-transport.ts";

const queryClient = createQueryClient();
const mock = createMockTransport();
const fixture = runnerGroupFixture(mock);
const queryKey = createConnectQueryKey({
  schema: GitHubService.method.listGitHubRunnerGroups,
  cardinality: undefined,
});

function holdRefresh() {
  const hold = fixture.holdLists();
  const refreshed = queryClient.refetchQueries({ queryKey, type: "active" });
  return async (result?: "default-only" | "failure" | "permission-denied") => {
    if (result === "default-only") fixture.setGroups([1n]);
    if (result === "failure") fixture.fail(Code.Internal);
    if (result === "permission-denied") fixture.fail(Code.PermissionDenied);
    await hold.release();
    await refreshed;
    fixture.fail();
  };
}

/** Applies a change that another administrator made, then refreshes the page. */
async function refreshAfter(change: () => Promise<unknown> | void) {
  await change();
  await queryClient.refetchQueries({ type: "active" });
}

declare global {
  interface Window {
    sandrunRunnerGroupFixture: {
      holdLists: typeof fixture.holdLists;
      listHold?: ReturnType<typeof fixture.holdLists>;
      holdRefresh: typeof holdRefresh;
      releaseRefresh?: ReturnType<typeof holdRefresh>;
      updates: typeof fixture.updates;
      setGroups: (ids?: readonly bigint[]) => Promise<void>;
      setCurrentGroup: (groupId: bigint) => Promise<void>;
      renameLogin: (login: string) => Promise<void>;
    };
  }
}
window.sandrunRunnerGroupFixture = {
  holdLists: fixture.holdLists,
  holdRefresh,
  updates: fixture.updates,
  // The server no longer has these groups, but cached lists still offer them.
  async setGroups(ids) {
    fixture.setGroups(ids);
  },
  // Another administrator sets the installation's group, then the page refreshes.
  setCurrentGroup: (groupId) =>
    refreshAfter(() =>
      createClient(GitHubService, mock).updateGitHubInstallation({
        organizationId: MOCK_IDS.acme,
        installationId: MOCK_IDS.installation,
        githubRunnerGroupId: groupId,
      }),
    ),
  // GitHub renames the organization, then the page refreshes.
  renameLogin: (login) =>
    refreshAfter(() => fixture.renameLogin(MOCK_IDS.installation, login)),
};

window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/integrations`);
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <MockAuthProvider>
      <Console
        config={{
          apiOrigin: API_RESOURCE,
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        queryClient={queryClient}
        transport={fixture.transport}
      />
    </MockAuthProvider>
  </StrictMode>,
);
