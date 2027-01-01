// SPDX-License-Identifier: Apache-2.0
// A failed first-page refresh of the Runners list must stay visible while a
// continuation runs and after it succeeds, until a refresh of the loaded pages
// succeeds.
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { AuditService } from "@delino/sandrun-protos/v1/audit_pb";
import {
  GuestOs,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { afterEach, beforeEach, expect, rstest, test } from "@rstest/core";
import { act, screen, within } from "@testing-library/react";
import { createMockTransport, MOCK_IDS } from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  click,
  renderConsole,
  settle,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);

afterEach(async () => {
  rstest.useRealTimers();
  await afterEachConsoleTest();
});

const at = timestampFromMs(Date.UTC(2026, 11, 28, 12, 0));
const refreshNotice = /The last refresh failed/;

const runner = (runnerId: string) => ({
  runnerId,
  runnerProfileId: MOCK_IDS.linuxProfile,
  kind: WorkloadKind.GITHUB_JOB,
  guestOs: GuestOs.LINUX,
  state: RunnerState.WARM,
  createdAt: at,
});

function runnerListFixture() {
  const mock = createMockTransport();
  const pageTokens: string[] = [];
  const rows = Array.from({ length: 50 }, (_, index) =>
    runner(`runner-${String(index).padStart(2, "0")}`),
  );
  const additional = runner("runner-additional");
  let firstEnded = false;
  let additionalAvailable = false;
  let failRefresh = false;
  let continuationGate: Promise<void> | undefined;
  const router = createRouterTransport((routes) => {
    routes.service(WorkService, {
      listRunners(request) {
        pageTokens.push(request.pageToken);
        if (request.pageToken === "") {
          if (failRefresh) {
            throw new ConnectError("refresh failed", Code.Internal);
          }
          const active = [...(firstEnded ? rows.slice(1) : rows)];
          if (additionalAvailable) active.push(additional);
          return {
            runners: active,
            // The list has a next page while the first runner is still in it.
            nextPageToken:
              firstEnded && additionalAvailable ? "" : "after-first-page",
          };
        }
        if (request.pageToken === "after-first-page") {
          if (continuationGate !== undefined) {
            return continuationGate.then(() => ({
              runners: additionalAvailable ? [additional] : [],
              nextPageToken: "",
            }));
          }
          return {
            runners: additionalAvailable ? [additional] : [],
            nextPageToken: "",
          };
        }
        throw new ConnectError("Unexpected page token", Code.InvalidArgument);
      },
      getCapacity() {
        return { devices: [] };
      },
    });
    routes.service(RunnerProfileService, {
      listRunnerProfiles() {
        return {
          profiles: [
            {
              runnerProfileId: MOCK_IDS.linuxProfile,
              name: "linux-build",
              workloadKind: WorkloadKind.GITHUB_JOB,
              guestOs: GuestOs.LINUX,
            },
          ],
          nextPageToken: "",
        };
      },
    });
    routes.service(AuditService, {
      listAuditEvents() {
        return { events: [], nextPageToken: "" };
      },
    });
  });
  const handled = new Set([
    WorkService.method.listRunners.name,
    WorkService.method.getCapacity.name,
    RunnerProfileService.method.listRunnerProfiles.name,
    AuditService.method.listAuditEvents.name,
  ]);
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (handled.has(method.name) ? router : mock).unary(method, ...args),
  };
  return {
    transport,
    pageTokens,
    endFirstRunnerAndAddNextPage() {
      firstEnded = true;
      additionalAvailable = true;
    },
    setFailure(failed: boolean) {
      failRefresh = failed;
    },
    holdContinuation() {
      let resolve = () => {};
      // Workaround: the console tsconfig lib is ES2023, which lacks Promise.withResolvers.
      continuationGate = new Promise<void>((settled) => {
        resolve = settled;
      });
      const gate = continuationGate;
      return async () => {
        await act(async () => {
          resolve();
          await gate;
        });
        await settle();
      };
    },
  };
}

async function navigate(path: string, title: string) {
  await act(async () => {
    window.history.pushState(null, "", path);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  await screen.findByRole("heading", { name: title, level: 1 });
}

const deleteButtons = () =>
  screen.getAllByRole("button", { name: /^Delete runner / });

test("keeps a failed refresh warning while loading more runners", async () => {
  const org = `/orgs/${MOCK_IDS.acme}`;
  const fixture = runnerListFixture();
  renderConsole(`${org}/runners`, {
    transport: fixture.transport,
    staleTime: 10_000,
  });
  await screen.findByRole("table", { name: "Runners" });
  expect(deleteButtons()).toHaveLength(50);
  expect(fixture.pageTokens).toEqual([""]);

  await navigate(`${org}/audit`, "Audit events");
  fixture.endFirstRunnerAndAddNextPage();
  fixture.setFailure(true);
  rstest.useFakeTimers({ toFake: ["Date"] });
  rstest.setSystemTime(Date.now() + 10_000);

  await navigate(`${org}/runners`, "Runners");
  await screen.findByText(refreshNotice);
  expect(fixture.pageTokens).toEqual(["", ""]);
  expect(deleteButtons()).toHaveLength(50);
  expect(
    screen.getByRole("button", { name: "Delete runner runner-00" }),
  ).toBeTruthy();

  const releaseContinuation = fixture.holdContinuation();
  await click(screen.getByRole("button", { name: "Show more" }));
  // The pending continuation does not hide the failed refresh of the loaded
  // rows or its retry.
  expect(screen.getByText(refreshNotice)).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();

  await releaseContinuation();
  const table = screen.getByRole("table", { name: "Runners" });
  expect(within(table).getAllByRole("row")).toHaveLength(52);
  expect(deleteButtons()).toHaveLength(51);
  expect(
    screen.getByRole("button", { name: "Delete runner runner-additional" }),
  ).toBeTruthy();
  // A continuation does not prove that the stale first page still belongs in
  // the list: the warning and retry remain.
  expect(screen.getByText(refreshNotice)).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();

  // The successful continuation made the cached list fresh, so revisiting the
  // route keeps the same rows without a first-page read.
  await navigate(`${org}/audit`, "Audit events");
  await navigate(`${org}/runners`, "Runners");
  expect(fixture.pageTokens).toEqual(["", "", "after-first-page"]);
  expect(deleteButtons()).toHaveLength(51);
  expect(screen.getByText(refreshNotice)).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();

  fixture.setFailure(false);
  await click(screen.getByRole("button", { name: "Try again" }));
  expect(fixture.pageTokens).toEqual(["", "", "after-first-page", ""]);
  expect(screen.queryByText(refreshNotice)).toBeNull();
  expect(deleteButtons()).toHaveLength(50);
  expect(
    screen.queryByRole("button", { name: "Delete runner runner-00" }),
  ).toBeNull();
  expect(
    screen.getByRole("button", { name: "Delete runner runner-additional" }),
  ).toBeTruthy();
});
