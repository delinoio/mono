// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  AuditAction,
  AuditEventSchema,
  AuditService,
  AuditTargetKind,
} from "@delino/sandrun-protos/v1/audit_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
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
import { toast } from "delino-ui/toast";
import { PAGE_SIZE, QUERY_STALE_TIME_MS } from "./api.ts";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";

let queryClient: QueryClient | undefined;

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  // Real toasts outlive a test and would appear in later tests.
  rs.spyOn(toast, "success").mockReturnValue("fixture-toast");
  rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
});

afterEach(async () => {
  cleanup();
  rs.restoreAllMocks();
  await queryClient?.cancelQueries();
  queryClient?.clear();
  queryClient = undefined;
});

async function settle() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 40));
  });
}

async function click(element: HTMLElement) {
  await act(async () => {
    fireEvent.click(element);
  });
  await settle();
}

async function open(page: string) {
  await act(async () => {
    window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/${page}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await settle();
}

function auditEvent(
  auditEventId: string,
  action: AuditAction = AuditAction.DEV_SESSION_CREATED,
  targetId = auditEventId,
) {
  return create(AuditEventSchema, {
    auditEventId,
    organizationId: MOCK_IDS.acme,
    action,
    actorUserId: MOCK_USER,
    targetKind:
      action === AuditAction.RUNNER_DELETED
        ? AuditTargetKind.RUNNER
        : AuditTargetKind.DEV_SESSION,
    targetId,
    subjectUserId: MOCK_USER,
    createTime: timestampFromMs(Date.UTC(2027, 0, 1, 12, 0)),
  });
}

/**
 * A first Audit page of 50 events with a continuation that fails once, and a
 * mock API that prepends the deleted runner's event to the first page.
 */
function deletionAuditFixture() {
  const base = createMockTransport({
    fillAcmeRoster: false,
    failFirstAcmeMemberContinuation: false,
  });
  const seeded = Array.from({ length: PAGE_SIZE }, (_, index) =>
    auditEvent(`audit-${String(index + 1).padStart(2, "0")}`),
  );
  const older = auditEvent("audit-older");
  let firstPage = seeded;
  let continuationFails = true;
  let deleteCalls = 0;
  const pageTokens: string[] = [];
  const audit = createRouterTransport((router) => {
    router.service(AuditService, {
      listAuditEvents(req) {
        pageTokens.push(req.pageToken);
        if (req.pageToken === "") {
          return { events: firstPage, nextPageToken: "cursor-1" };
        }
        if (req.pageToken === "cursor-1") {
          if (continuationFails) {
            continuationFails = false;
            throw new ConnectError("Audit continuation failed", Code.Internal);
          }
          return { events: [older], nextPageToken: "" };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      },
    });
  });
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name === AuditService.method.listAuditEvents.name) {
        return audit.unary(method, ...args);
      }
      const response = await base.unary(method, ...args);
      if (method.name === WorkService.method.deleteRunner.name) {
        deleteCalls += 1;
        firstPage = [
          auditEvent(
            "audit-deleted",
            AuditAction.RUNNER_DELETED,
            MOCK_IDS.warmRunner,
          ),
          ...firstPage,
        ];
      }
      return response;
    },
  };
  return { transport, pageTokens, deleteCalls: () => deleteCalls };
}

function renderConsole(transport: Transport) {
  window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/audit`);
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: QUERY_STALE_TIME_MS },
      mutations: { retry: false },
    },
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

function auditActions() {
  const table = screen.getByRole("table", { name: "Audit events" });
  return within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) => within(row).getAllByRole("cell")[1]!.textContent);
}

test("refreshes Audit after deleting a runner when a previous page load failed", async () => {
  const { transport, pageTokens, deleteCalls } = deletionAuditFixture();
  renderConsole(transport);

  const initial = await screen.findByRole("table", { name: "Audit events" });
  expect(within(initial).getAllByRole("row")).toHaveLength(PAGE_SIZE + 1);
  expect(auditActions()).toHaveLength(PAGE_SIZE);

  await click(screen.getByRole("button", { name: "Show more" }));
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy(),
  );
  expect(pageTokens).toEqual(["", "cursor-1"]);
  expect(auditActions()).toHaveLength(PAGE_SIZE);

  await open("runners");
  const runnerRow = await screen.findByRole("row", {
    name: /0193b000…00f2/,
  });
  await click(
    within(runnerRow).getByRole("button", { name: /^Delete runner / }),
  );
  const dialog = await screen.findByRole("alertdialog", {
    name: "Delete this runner?",
  });
  await click(within(dialog).getByRole("button", { name: "Delete runner" }));
  await waitFor(() => expect(deleteCalls()).toBe(1));
  await waitFor(() => expect(pageTokens).toEqual(["", "cursor-1", ""]));
  await waitFor(() =>
    expect(screen.queryByRole("row", { name: /0193b000…00f2/ })).toBeNull(),
  );

  await open("audit");
  const refreshed = await screen.findByRole("table", { name: "Audit events" });
  await waitFor(() =>
    expect(within(refreshed).getAllByRole("row")).toHaveLength(PAGE_SIZE + 2),
  );
  expect(auditActions()[0]).toBe("Runner deleted");
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();

  await click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(auditActions()).toHaveLength(PAGE_SIZE + 2));
  expect(auditActions()[0]).toBe("Runner deleted");
  expect(
    auditActions()
      .slice(1)
      .every((action) => action === "Dev session created"),
  ).toBe(true);
  expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  expect(pageTokens).toEqual(["", "cursor-1", "", "cursor-1"]);
  expect(
    screen.getByRole("table", { name: "Audit events" }).textContent,
  ).toContain("audit-older");
});
