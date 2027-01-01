// SPDX-License-Identifier: Apache-2.0
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { Transport } from "@connectrpc/connect";
import {
  GuestOs,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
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

const SESSION_A = "0193b000-0000-7000-8000-0000000000c1";
const SESSION_B = "0193b000-0000-7000-8000-0000000000c2";
const SESSION_LABEL_A = "QA Session 1";
const SESSION_LABEL_B = "QA Session 2";
const RUNNER_A = "0193b000-0000-7000-8000-0000000000c5";
const RUNNER_B = "0193b000-0000-7000-8000-0000000000c6";
const RUNNER_PROFILE_A = "linux-build";
const RUNNER_PROFILE_B = "linux-check";
const at = timestampFromMs(Date.UTC(2026, 11, 24, 9, 30));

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

function renderTransport(transport: Transport, path: string) {
  window.history.replaceState(null, "", path);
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

function workFixtureTransport() {
  return createMockTransport({
    workFixtures: [
      {
        organizationId: MOCK_IDS.acme,
        devSessions: [
          {
            devSessionId: SESSION_A,
            runnerProfileId: MOCK_IDS.linuxDevProfile,
            ownerUserId: MOCK_USER,
            label: SESSION_LABEL_A,
            guestOs: GuestOs.LINUX,
            state: RequestState.RUNNING,
            queuedAt: at,
            startedAt: at,
          },
          {
            devSessionId: SESSION_B,
            runnerProfileId: MOCK_IDS.linuxDevProfile,
            label: SESSION_LABEL_B,
            guestOs: GuestOs.LINUX,
            state: RequestState.RUNNING,
            queuedAt: at,
            startedAt: at,
          },
        ],
        runners: [
          {
            runnerId: RUNNER_A,
            runnerProfileId: MOCK_IDS.linuxProfile,
            kind: WorkloadKind.GITHUB_JOB,
            state: RunnerState.BUSY,
            ownsandDeviceId: MOCK_IDS.linuxDevice,
            guestOs: GuestOs.LINUX,
            createdAt: at,
          },
          {
            runnerId: RUNNER_B,
            runnerProfileId: MOCK_IDS.linuxDevProfile,
            kind: WorkloadKind.DEV_SESSION,
            state: RunnerState.BUSY,
            ownsandDeviceId: MOCK_IDS.linuxDevice,
            guestOs: GuestOs.LINUX,
            createdAt: at,
          },
        ],
      },
    ],
  });
}

async function dismissDialog(dialog: HTMLElement) {
  await act(async () => fireEvent.keyDown(dialog, { key: "Escape" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
}

describe("destructive confirmation targets", () => {
  test("identifies the selected dev session by label and ID", async () => {
    renderTransport(
      workFixtureTransport(),
      `/orgs/${MOCK_IDS.acme}/dev-sessions`,
    );
    const firstRow = await screen.findByRole("row", {
      name: new RegExp(SESSION_LABEL_A),
    });
    const secondRow = screen.getByRole("row", {
      name: new RegExp(SESSION_LABEL_B),
    });

    await act(async () => {
      fireEvent.click(within(firstRow).getByRole("button", { name: "Delete" }));
    });
    const firstDialog = await screen.findByRole("alertdialog", {
      name: "Delete this dev session?",
    });
    const firstText = firstDialog.textContent ?? "";
    expect(firstText).toContain(SESSION_A);
    expect(firstText).toContain(SESSION_LABEL_A);
    expect(firstText).not.toContain(SESSION_B);
    expect(firstText).not.toContain(SESSION_LABEL_B);

    await dismissDialog(firstDialog);

    await act(async () => {
      fireEvent.click(
        within(secondRow).getByRole("button", { name: "Delete" }),
      );
    });
    const secondDialog = await screen.findByRole("alertdialog", {
      name: "Delete this dev session?",
    });
    const secondText = secondDialog.textContent ?? "";
    expect(secondText).toContain(SESSION_B);
    expect(secondText).toContain(SESSION_LABEL_B);
    expect(secondText).not.toContain(SESSION_A);
    expect(secondText).not.toContain(SESSION_LABEL_A);
    expect(secondText).not.toBe(firstText);
  });

  test("identifies the selected runner by ID and profile name", async () => {
    renderTransport(workFixtureTransport(), `/orgs/${MOCK_IDS.acme}/runners`);
    const table = await screen.findByRole("table", { name: "Runners" });
    const firstRow = await within(table).findByRole("row", {
      name: new RegExp("00c5"),
    });
    const secondRow = within(table).getByRole("row", {
      name: new RegExp("00c6"),
    });
    await waitFor(() => {
      expect(firstRow.textContent).toContain(RUNNER_PROFILE_A);
      expect(secondRow.textContent).toContain(RUNNER_PROFILE_B);
    });

    await act(async () => {
      fireEvent.click(
        within(firstRow).getByRole("button", {
          name: `Delete runner ${RUNNER_A}`,
        }),
      );
    });
    const firstDialog = await screen.findByRole("alertdialog", {
      name: "Delete this runner?",
    });
    const firstText = firstDialog.textContent ?? "";
    expect(firstText).toContain(RUNNER_A);
    expect(firstText).toContain(RUNNER_PROFILE_A);
    expect(firstText).not.toContain(RUNNER_B);
    expect(firstText).not.toContain(RUNNER_PROFILE_B);

    await dismissDialog(firstDialog);

    await act(async () => {
      fireEvent.click(
        within(secondRow).getByRole("button", {
          name: `Delete runner ${RUNNER_B}`,
        }),
      );
    });
    const secondDialog = await screen.findByRole("alertdialog", {
      name: "Delete this runner?",
    });
    const secondText = secondDialog.textContent ?? "";
    expect(secondText).toContain(RUNNER_B);
    expect(secondText).toContain(RUNNER_PROFILE_B);
    expect(secondText).not.toContain(RUNNER_A);
    expect(secondText).not.toContain(RUNNER_PROFILE_A);
    expect(secondText).not.toBe(firstText);
  });
});
