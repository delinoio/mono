// SPDX-License-Identifier: Apache-2.0
// Protobuf enums are open: a newer control plane can send a number that this
// console does not know. These tests decode such numbers and check that every
// enum label falls back to the localized unknown label.
import {
  create,
  fromBinary,
  type MessageShape,
  toBinary,
} from "@bufbuild/protobuf";
import type { Transport } from "@connectrpc/connect";
import { type ListApiKeysResponseSchema } from "@delino/sandrun-protos/v1/api_key_pb";
import {
  AuditAction,
  AuditEventSchema,
  AuditTargetKind,
  type ListAuditEventsResponseSchema,
} from "@delino/sandrun-protos/v1/audit_pb";
import {
  ApiKeyState,
  type DeviceState,
  type GitHubInstallationState,
  type OwnSandLinkState,
  type Priority,
  RequestEndReason,
  RequestState,
  type Role,
  type RunnerEndReason,
  RunnerState,
  type WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  DevSessionSchema,
  type ListDevSessionsResponseSchema,
} from "@delino/sandrun-protos/v1/dev_session_pb";
import { type ListGitHubInstallationsResponseSchema } from "@delino/sandrun-protos/v1/github_pb";
import {
  type ListInvitationsResponseSchema,
  type ListMembersResponseSchema,
} from "@delino/sandrun-protos/v1/member_pb";
import { type ListOrganizationsResponseSchema } from "@delino/sandrun-protos/v1/organization_pb";
import { type GetOwnSandLinkResponseSchema } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { type ListRunnerProfilesResponseSchema } from "@delino/sandrun-protos/v1/runner_profile_pb";
import {
  type GetCapacityResponseSchema,
  type ListRequestsResponseSchema,
  type ListRunnersResponseSchema,
  RequestSchema,
  RunnerSchema,
  type WatchQueueResponseSchema,
} from "@delino/sandrun-protos/v1/work_pb";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";

import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { enumLabel, labels } from "./format.ts";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

/** A number that no enum of this console defines, as a newer server can send. */
const NEWER = 99;
const NEWER_PRIORITY = 88;

const LANGUAGES = [
  {
    lang: "en",
    unknown: "Unknown",
    ended: "Ended",
    completed: "Completed",
    unknownPriority: "unknown priority",
    workloadKind: "Workload kind",
    priority: "Priority",
    edit: "Edit",
  },
  {
    lang: "ko",
    unknown: "알 수 없음",
    ended: "종료됨",
    completed: "완료",
    unknownPriority: "우선순위: 알 수 없음",
    workloadKind: "워크로드 유형",
    priority: "우선순위",
    edit: "편집",
  },
] as const;

type Rewrites = Record<string, (message: never) => void>;

/**
 * The mock API, with the responses of the named methods changed. A changed
 * message is encoded and decoded again, so the console receives the unknown
 * numbers the same way as from a newer server.
 */
function newerServerTransport(rewrites: Rewrites): Transport {
  const mock = createMockTransport();
  return {
    ...mock,
    async unary(method, ...args) {
      const response = await mock.unary(method, ...args);
      const rewrite = rewrites[method.localName];
      if (rewrite === undefined) return response;
      rewrite(response.message as never);
      return {
        ...response,
        message: fromBinary(
          method.output,
          toBinary(method.output, response.message),
        ),
      };
    },
    async stream(method, ...args) {
      const response = await mock.stream(method, ...args);
      const rewrite = rewrites[method.localName];
      if (rewrite === undefined) return response;
      const messages = response.message;
      return {
        ...response,
        message: (async function* () {
          for await (const message of messages) {
            rewrite(message as never);
            yield fromBinary(method.output, toBinary(method.output, message));
          }
        })(),
      };
    },
  };
}

async function renderConsole(
  path: string,
  lang: string,
  rewrites: Rewrites,
): Promise<void> {
  window.history.replaceState(null, "", path);
  const auth: Auth = {
    isLoading: false,
    isAuthenticated: true,
    userId: MOCK_USER,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
  render(
    <I18nProvider initial={await loadInitialLanguage([lang])}>
      <AuthContextProvider value={auth}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={newerServerTransport(rewrites)}
          queryClient={
            new QueryClient({
              defaultOptions: {
                queries: { retry: false, gcTime: Infinity },
                mutations: { retry: false, gcTime: Infinity },
              },
            })
          }
        />
      </AuthContextProvider>
    </I18nProvider>,
  );
}

const acmePath = (section: string) => `/orgs/${MOCK_IDS.acme}/${section}`;

/** The cell texts of every body row of a table. */
function bodyRows(table: HTMLElement): HTMLElement[][] {
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).queryAllByRole("cell"));
}

function texts(cells: readonly HTMLElement[], ...columns: number[]) {
  return columns.map((column) => cells[column]!.textContent);
}

let consoleError: ReturnType<typeof rs.spyOn>;

beforeEach(() => {
  consoleError = rs.spyOn(console, "error");
});

afterEach(() => {
  cleanup();
  localStorage.clear();
  const missingKeys = consoleError.mock.calls.filter(
    (call: unknown[]) => call[0] === "i18n_missing_key",
  );
  consoleError.mockRestore();
  expect(missingKeys).toEqual([]);
});

test("returns the unknown key only for a value without a label", () => {
  expect(enumLabel(labels.requestState, RequestState.QUEUED)).toBe(
    "enum.requestState.queued",
  );
  expect(enumLabel(labels.requestState, RequestState.UNSPECIFIED)).toBe(
    "enum.unknown",
  );
  expect(enumLabel(labels.requestState, NEWER)).toBe("enum.unknown");
});

describe.each(LANGUAGES)(
  "enum values from a newer server in $lang",
  ({
    lang,
    unknown,
    ended,
    completed,
    unknownPriority,
    workloadKind,
    priority,
    edit,
  }) => {
    test("labels request states, end reasons, kinds and priorities", async () => {
      await renderConsole(acmePath("requests"), lang, {
        listRequests(
          response: MessageShape<typeof ListRequestsResponseSchema>,
        ) {
          const base = response.requests[0]!;
          response.requests = [
            create(RequestSchema, {
              ...base,
              requestId: "newer-state",
              kind: NEWER as WorkloadKind,
              state: NEWER as RequestState,
              endReason: NEWER as RequestEndReason,
              priority: NEWER as Priority,
            }),
            create(RequestSchema, {
              ...base,
              requestId: "newer-reason",
              state: RequestState.ENDED,
              endReason: NEWER as RequestEndReason,
            }),
            create(RequestSchema, {
              ...base,
              requestId: "known",
              state: RequestState.ENDED,
              endReason: RequestEndReason.COMPLETED,
            }),
          ];
          response.nextPageToken = "";
        },
      });

      const rows = bodyRows(await screen.findByRole("table"));
      expect(texts(rows[0]!, 1, 4, 5, 6)).toEqual([
        unknown,
        unknown,
        // An unknown state is not a known terminal state.
        "—",
        unknown,
      ]);
      // Cancel stays limited to the queued state.
      expect(within(rows[0]!.at(-1)!).queryByRole("button")).toBeNull();
      expect(texts(rows[1]!, 4, 5)).toEqual([ended, unknown]);
      expect(texts(rows[2]!, 4, 5)).toEqual([ended, completed]);
    });

    test("labels runner states and end reasons", async () => {
      await renderConsole(acmePath("runners"), lang, {
        listRunners(response: MessageShape<typeof ListRunnersResponseSchema>) {
          const base = response.runners[0]!;
          response.runners = [
            create(RunnerSchema, {
              ...base,
              runnerId: "newer-state",
              kind: NEWER as WorkloadKind,
              state: NEWER as RunnerState,
            }),
            create(RunnerSchema, {
              ...base,
              runnerId: "newer-reason",
              state: RunnerState.FAILED,
              endReason: NEWER as RunnerEndReason,
              ownsandEndReason: "",
            }),
            create(RunnerSchema, {
              ...base,
              runnerId: "newer-reason-detail",
              state: RunnerState.FAILED,
              endReason: NEWER as RunnerEndReason,
              ownsandEndReason: "host detail",
            }),
            create(RunnerSchema, {
              ...base,
              runnerId: "unspecified-state",
              state: RunnerState.UNSPECIFIED,
            }),
            create(RunnerSchema, {
              ...base,
              runnerId: "warm",
              state: RunnerState.WARM,
            }),
          ];
          response.nextPageToken = "";
        },
      });

      const rows = bodyRows(await screen.findByRole("table"));
      expect(rows[0]![2]!.textContent).toContain(`${unknown} · `);
      expect(texts(rows[0]!, 5, 6)).toEqual([unknown, "—"]);
      expect(within(rows[0]!.at(-1)!).queryByRole("button")).toBeNull();
      expect(rows[1]![6]!.textContent).toBe(unknown);
      expect(rows[2]![6]!.textContent).toContain(unknown);
      expect(rows[2]![6]!.textContent).toContain("host detail");
      expect(within(rows[3]!.at(-1)!).queryByRole("button")).toBeNull();
      expect(within(rows[4]!.at(-1)!).getByRole("button")).toBeTruthy();
    });

    test("labels dev session states and end reasons", async () => {
      await renderConsole(acmePath("dev-sessions"), lang, {
        listDevSessions(
          response: MessageShape<typeof ListDevSessionsResponseSchema>,
        ) {
          const base = response.devSessions[0]!;
          response.devSessions = [
            create(DevSessionSchema, {
              ...base,
              devSessionId: "newer-state",
              state: NEWER as RequestState,
            }),
            create(DevSessionSchema, {
              ...base,
              devSessionId: "newer-reason",
              state: RequestState.ENDED,
              endReason: NEWER as RequestEndReason,
            }),
            create(DevSessionSchema, {
              ...base,
              devSessionId: "unspecified-state",
              state: RequestState.UNSPECIFIED,
            }),
            create(DevSessionSchema, {
              ...base,
              devSessionId: "queued",
              state: RequestState.QUEUED,
            }),
          ];
          response.nextPageToken = "";
        },
      });

      const rows = bodyRows(await screen.findByRole("table"));
      expect(texts(rows[0]!, 4, 5)).toEqual([unknown, "—"]);
      expect(texts(rows[1]!, 4, 5)).toEqual([ended, unknown]);
      expect(within(rows[0]!.at(-1)!).queryByRole("button")).toBeNull();
      expect(within(rows[2]!.at(-1)!).queryByRole("button")).toBeNull();
      expect(within(rows[3]!.at(-1)!).getByRole("button")).toBeTruthy();
    });

    test("labels audit actions and target kinds", async () => {
      await renderConsole(acmePath("audit"), lang, {
        listAuditEvents(
          response: MessageShape<typeof ListAuditEventsResponseSchema>,
        ) {
          const base = response.events[0]!;
          response.events = [
            create(AuditEventSchema, {
              ...base,
              auditEventId: "newer",
              action: NEWER as AuditAction,
              targetKind: NEWER as AuditTargetKind,
            }),
            create(AuditEventSchema, {
              ...base,
              auditEventId: "unspecified",
              action: AuditAction.UNSPECIFIED,
              targetKind: AuditTargetKind.UNSPECIFIED,
            }),
          ];
          response.nextPageToken = "";
        },
      });

      const rows = bodyRows(await screen.findByRole("table"));
      for (const row of rows) {
        expect(row[1]!.textContent).toBe(unknown);
        expect(row[3]!.textContent!.startsWith(`${unknown} `)).toBe(true);
      }
    });

    test("labels API key states", async () => {
      await renderConsole(acmePath("api-keys"), lang, {
        listApiKeys(response: MessageShape<typeof ListApiKeysResponseSchema>) {
          response.apiKeys[0]!.state = NEWER as ApiKeyState;
        },
      });

      const key = await screen.findByText((_, element) =>
        Boolean(
          element?.classList.contains("api-key-title") &&
          element.textContent?.endsWith(` · ${unknown}`),
        ),
      );
      expect(key.closest("li")!.dataset.keyState).toBe(String(NEWER));
    });

    test("labels the Overview queue and devices", async () => {
      await renderConsole(`/orgs/${MOCK_IDS.acme}`, lang, {
        watchQueue(response: MessageShape<typeof WatchQueueResponseSchema>) {
          if (response.event.case === "runner") {
            response.event.value.state = NEWER as RunnerState;
            return;
          }
          if (response.event.case !== "request") return;
          response.event.value.kind = NEWER as WorkloadKind;
          response.event.value.priority = NEWER as Priority;
        },
        getCapacity(response: MessageShape<typeof GetCapacityResponseSchema>) {
          const device = response.devices[0]!;
          device.state = NEWER as DeviceState;
          device.runners[0]!.state = NEWER as RunnerState;
        },
      });

      const queue = await screen.findByRole("table", {
        name: lang === "en" ? "Waiting requests" : "대기 중인 요청",
      });
      for (const row of bodyRows(queue)) {
        expect(texts(row, 2, 4)).toEqual([unknown, unknown]);
      }
      const devices = await screen.findByRole("table", {
        name: lang === "en" ? "Devices" : "기기",
      });
      const [first] = bodyRows(devices);
      expect(first![1]!.textContent).toBe(unknown);
      expect(first!.at(-1)!.textContent).toContain(unknown);
    });

    test("counts an unfamiliar runner state in the Overview summary", async () => {
      await renderConsole(`/orgs/${MOCK_IDS.acme}`, lang, {
        watchQueue(response: MessageShape<typeof WatchQueueResponseSchema>) {
          if (
            response.event.case === "runner" &&
            response.event.value.runnerId === MOCK_IDS.busyRunner
          ) {
            response.event.value.state = NEWER as RunnerState;
          }
        },
      });

      const summary = (
        await screen.findByRole("heading", {
          name: lang === "en" ? "Runners by state" : "상태별 러너",
        })
      ).closest("section");
      expect(summary).not.toBeNull();
      const unknownCard = await within(summary!).findByText(unknown, {
        selector: "dt",
      });
      expect(unknownCard.nextElementSibling?.textContent).toBe("1");
    });

    test("labels runner profile kinds and priorities", async () => {
      await renderConsole(acmePath("profiles"), lang, {
        listRunnerProfiles(
          response: MessageShape<typeof ListRunnerProfilesResponseSchema>,
        ) {
          for (const profile of response.profiles) {
            profile.workloadKind = NEWER as WorkloadKind;
            profile.priority = NEWER as Priority;
          }
        },
      });

      const [first] = await screen.findAllByText((_, element) =>
        Boolean(element?.classList.contains("profile-card")),
      );
      expect(first!.querySelector(".profile-title")!.textContent).toContain(
        `· ${unknown} ·`,
      );
      expect(first!.textContent).toContain(unknownPriority);
    });

    test("labels runner profile editor kinds and priorities", async () => {
      await renderConsole(acmePath("profiles"), lang, {
        listRunnerProfiles(
          response: MessageShape<typeof ListRunnerProfilesResponseSchema>,
        ) {
          for (const profile of response.profiles) {
            profile.workloadKind = NEWER as WorkloadKind;
            profile.priority = NEWER_PRIORITY as Priority;
          }
        },
      });

      const edits = await screen.findAllByRole("button", {
        name: new RegExp(edit),
      });
      await act(async () => {
        fireEvent.click(edits[0]!);
      });
      const dialog = await screen.findByRole("dialog");
      const form = within(dialog);
      // The workload kind of an existing profile is fixed, so its picker is
      // closed. Both pickers still show the unknown label of their value
      // instead of its number.
      const kind = form.getByRole<HTMLButtonElement>("combobox", {
        name: workloadKind,
      });
      expect(kind.disabled).toBe(true);
      expect(kind.textContent).toBe(unknown);
      expect(form.getByRole("combobox", { name: priority }).textContent).toBe(
        unknown,
      );
      await act(async () => {
        fireEvent.click(form.getByRole("combobox", { name: priority }));
      });
      const unknownOption = await screen.findByRole("option", {
        name: unknown,
      });
      expect(unknownOption.getAttribute("aria-disabled")).toBe("true");
      expect(
        screen.queryByRole("option", { name: String(NEWER_PRIORITY) }),
      ).toBeNull();
    });

    test("labels member and invitation roles", async () => {
      await renderConsole(acmePath("members"), lang, {
        listMembers(response: MessageShape<typeof ListMembersResponseSchema>) {
          // The owner row shows its role as text, not as a select.
          response.members.find((member) => member.userId !== MOCK_USER)!.role =
            NEWER as Role;
          response.members.find((member) => member.userId === MOCK_USER)!.role =
            NEWER as Role;
        },
        listInvitations(
          response: MessageShape<typeof ListInvitationsResponseSchema>,
        ) {
          response.invitations[0]!.role = NEWER as Role;
        },
      });

      // An owner sees a role select for a member who is not the owner, and it
      // shows the unknown label instead of the number.
      const selects = await screen.findAllByRole("combobox", {
        name: /Ada Park/,
      });
      expect(selects[0]!.textContent).toBe(unknown);
      expect(
        screen.getAllByText(unknown, { selector: ".role" }).length,
      ).toBeGreaterThan(0);
    });

    test("labels the organization role", async () => {
      await renderConsole("/", lang, {
        listOrganizations(
          response: MessageShape<typeof ListOrganizationsResponseSchema>,
        ) {
          for (const organization of response.organizations) {
            organization.callerRole = NEWER as Role;
          }
        },
      });

      expect((await screen.findAllByText(unknown)).length).toBeGreaterThan(0);
    });

    test("labels integration states", async () => {
      await renderConsole(acmePath("integrations"), lang, {
        getOwnSandLink(
          response: MessageShape<typeof GetOwnSandLinkResponseSchema>,
        ) {
          response.link!.state = NEWER as OwnSandLinkState;
        },
        listGitHubInstallations(
          response: MessageShape<typeof ListGitHubInstallationsResponseSchema>,
        ) {
          response.installations[0]!.state = NEWER as GitHubInstallationState;
        },
      });

      const installation = await screen.findByText((_, element) =>
        Boolean(
          element?.classList.contains("github-installation-title") &&
          element.textContent?.endsWith(` · ${unknown}`),
        ),
      );
      expect(installation).toBeTruthy();
    });
  },
);
