// SPDX-License-Identifier: Apache-2.0
import { create, isMessage } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  GitHubInstallationState,
  Role,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  GitHubInstallationSchema,
  GitHubService,
  ListGitHubInstallationsResponseSchema,
  type UnlinkGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";
import {
  GetOrganizationResponseSchema,
  OrganizationService,
} from "@delino/sandrun-protos/v1/organization_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

const DELETED_INSTALLATION_ID = "0193b000-0000-7000-8000-000000000201";
const ACTIVE_INSTALLATION_ID = "0193b000-0000-7000-8000-000000000202";
const ACCOUNT_LOGIN = "acme-robotics";
const UNLINK_FAILURE = "Simulated unlink failure";

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

function renderIntegrations(transport: Transport) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  queryClient = client;
  const auth: Auth = {
    isAuthenticated: true,
    isLoading: false,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/integrations`);
  render(
    <AuthContextProvider value={auth}>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={client}
      />
    </AuthContextProvider>,
  );
}

function unlinkTransport() {
  const mock = createMockTransport();
  const unlinkRequests: UnlinkGitHubInstallationRequest[] = [];
  const installations = [
    create(GitHubInstallationSchema, {
      installationId: DELETED_INSTALLATION_ID,
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 41_000_001n,
      githubAccountLogin: ACCOUNT_LOGIN,
      githubAccountId: 9_000_001n,
      state: GitHubInstallationState.DELETED,
      githubRunnerGroupId: 1n,
      runnerGroupName: "Default",
      createTime: timestampFromMs(Date.UTC(2026, 11, 20, 9, 0)),
    }),
    create(GitHubInstallationSchema, {
      installationId: ACTIVE_INSTALLATION_ID,
      organizationId: MOCK_IDS.acme,
      githubInstallationId: 41_000_002n,
      githubAccountLogin: ACCOUNT_LOGIN,
      githubAccountId: 9_000_001n,
      state: GitHubInstallationState.ACTIVE,
      githubRunnerGroupId: 1n,
      runnerGroupName: "Default",
      createTime: timestampFromMs(Date.UTC(2026, 11, 21, 9, 0)),
    }),
  ];
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (method.name === OrganizationService.method.getOrganization.name) {
        const response = await mock.unary(method, ...args);
        if (
          isMessage(response.message, GetOrganizationResponseSchema) &&
          response.message.organization !== undefined
        ) {
          response.message.organization.callerRole = Role.OWNER;
        }
        return response;
      }
      if (method.name === GitHubService.method.listGitHubInstallations.name) {
        return {
          stream: false,
          service: GitHubService,
          method,
          header: new Headers(),
          trailer: new Headers(),
          message: create(ListGitHubInstallationsResponseSchema, {
            installations,
            nextPageToken: "",
          }),
        } as never;
      }
      if (method.name === GitHubService.method.unlinkGitHubInstallation.name) {
        unlinkRequests.push(args[3] as UnlinkGitHubInstallationRequest);
        throw new ConnectError(UNLINK_FAILURE, Code.FailedPrecondition);
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, unlinkRequests };
}

describe("GitHub unlink confirmation", () => {
  test("distinguishes a deleted installation from an active replacement with the same login", async () => {
    const { transport, unlinkRequests } = unlinkTransport();
    renderIntegrations(transport);

    const deletedRow = (
      await screen.findByText(`${ACCOUNT_LOGIN} · Deleted`)
    ).closest("li")!;
    const activeRow = screen
      .getByText(`${ACCOUNT_LOGIN} · Active`)
      .closest("li")!;
    expect(deletedRow).not.toBe(activeRow);

    await act(async () => {
      fireEvent.click(
        within(deletedRow).getByRole("button", { name: "Unlink" }),
      );
    });
    const deletedDialog = await screen.findByRole("alertdialog", {
      name: `Unlink ${ACCOUNT_LOGIN} (Deleted)?`,
    });
    const deletedText = deletedDialog.textContent ?? "";
    expect(deletedText).toContain(DELETED_INSTALLATION_ID);
    expect(deletedText).not.toContain(ACTIVE_INSTALLATION_ID);
    expect(
      within(deletedDialog).getByRole("button", { name: "Unlink" }),
    ).toBeTruthy();
    expect(
      within(deletedDialog).getByRole("button", { name: "Cancel" }),
    ).toBeTruthy();

    await act(async () => {
      fireEvent.click(
        within(deletedDialog).getByRole("button", { name: "Unlink" }),
      );
    });
    expect(await within(deletedDialog).findByText(UNLINK_FAILURE)).toBeTruthy();
    expect(unlinkRequests).toEqual([
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        installationId: DELETED_INSTALLATION_ID,
      }),
    ]);

    await act(async () => {
      fireEvent.click(
        within(deletedDialog).getByRole("button", { name: "Cancel" }),
      );
    });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

    await act(async () => {
      fireEvent.click(
        within(activeRow).getByRole("button", { name: "Unlink" }),
      );
    });
    const activeDialog = await screen.findByRole("alertdialog", {
      name: `Unlink ${ACCOUNT_LOGIN} (Active)?`,
    });
    const activeText = activeDialog.textContent ?? "";
    expect(activeText).toContain(ACTIVE_INSTALLATION_ID);
    expect(activeText).not.toContain(DELETED_INSTALLATION_ID);
    expect(activeText).not.toBe(deletedText);
    expect(
      within(activeDialog).getByRole("button", { name: "Unlink" }),
    ).toBeTruthy();
    expect(
      within(activeDialog).getByRole("button", { name: "Cancel" }),
    ).toBeTruthy();

    await act(async () => {
      fireEvent.click(
        within(activeDialog).getByRole("button", { name: "Unlink" }),
      );
    });
    expect(await within(activeDialog).findByText(UNLINK_FAILURE)).toBeTruthy();
    expect(unlinkRequests).toEqual([
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        installationId: DELETED_INSTALLATION_ID,
      }),
      expect.objectContaining({
        organizationId: MOCK_IDS.acme,
        installationId: ACTIVE_INSTALLATION_ID,
      }),
    ]);
  });
});
