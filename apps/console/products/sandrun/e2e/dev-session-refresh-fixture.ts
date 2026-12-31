// SPDX-License-Identifier: Apache-2.0
import { timestampNow } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  GuestOs,
  RequestState,
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import {
  MOCK_IDS,
  MOCK_USER,
  type MockTransportOptions,
} from "../src/mock/mock-api.ts";
import { createRequestHolds } from "./request-holds.ts";

export const DEV_SESSION_REFRESH_FIXTURE = "sandrun-e2e-dev-session-refresh";
const devSessionId = "0193b000-0000-7000-8000-0000000000e6";
const runnerId = "0193b000-0000-7000-8000-0000000000f4";
export const DEV_SESSION_REFRESH_SESSION_ID = devSessionId;
export const DEV_SESSION_REFRESH_CASES = [
  {
    page: "Requests",
    workRow: "0193b000…00e3",
    action: "Cancel",
    dialog: `Cancel request ${MOCK_USER} (${MOCK_IDS.queuedDev})?`,
    confirm: "Cancel request",
    session: "msvc build",
    activeState: "Queued",
    endedState: "Canceled",
    reason: "Canceled by user",
    failureMode: "fail-cancel",
    error: "SandRun is not available right now. Try again in a moment.",
    screenshot: "canceled-request",
  },
  {
    page: "Runners",
    workRow: "0193b000…00f4",
    action: "Delete",
    dialog: `Delete runner ${runnerId}?`,
    confirm: "Delete runner",
    session: "active compiler session",
    activeState: "Running",
    endedState: "Ended",
    reason: "Session deleted",
    failureMode: "fail-delete",
    error: "Fixture rejected deletion.",
    screenshot: "deleted-runner",
  },
] as const;
/**
 * `hold-read` and `fail-read` let the work mutation succeed and then hold or
 * fail (with a transient `Unavailable` error) every Dev Sessions read of the
 * organization until the test settles them,
 * so the lists show what the console caches while the replacement read is
 * pending or has failed.
 */
export const DEV_SESSION_READ_MODES = ["hold-read", "fail-read"] as const;
/**
 * `failed-runner` holds the Dev Sessions reads like `hold-read`. Its runner
 * deletion answers with the stored `FAILED` runner that a dev session
 * runner gets when its sandbox ended on its own (`SANDBOX_ENDED`).
 */
export type DevSessionRefreshMode =
  | "success"
  | "failed-runner"
  | "fail-cancel"
  | "fail-delete"
  | (typeof DEV_SESSION_READ_MODES)[number];

function devSessionRefreshWork(): NonNullable<
  MockTransportOptions["workFixtures"]
>[number] {
  const startedAt = timestampNow();
  const profile = {
    runnerProfileId: MOCK_IDS.devProfile,
    guestOs: GuestOs.WINDOWS,
  };
  return {
    organizationId: MOCK_IDS.acme,
    requests: [
      {
        ...profile,
        requestId: devSessionId,
        runnerId,
        ownerUserId: MOCK_USER,
        kind: WorkloadKind.DEV_SESSION,
        state: RequestState.RUNNING,
        queuedAt: startedAt,
        startedAt,
      },
    ],
    runners: [
      {
        ...profile,
        runnerId,
        requestId: devSessionId,
        kind: WorkloadKind.DEV_SESSION,
        state: RunnerState.BUSY,
        createdAt: startedAt,
      },
    ],
    devSessions: [
      {
        ...profile,
        devSessionId,
        runnerId,
        runnerProfileName: "windows-dev",
        ownerUserId: MOCK_USER,
        label: DEV_SESSION_REFRESH_CASES[1].session,
        state: RequestState.RUNNING,
        queuedAt: startedAt,
        startedAt,
      },
    ],
  };
}

export function devSessionRefreshFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  mode: DevSessionRefreshMode,
  options?: MockTransportOptions,
) {
  const mock = createMock({
    ...options,
    workFixtures: [...(options?.workFixtures ?? []), devSessionRefreshWork()],
  });
  const work = createClient(WorkService, mock);
  const sessions = createClient(DevSessionService, mock);
  const reads: boolean[] = [];
  const pending = createRequestHolds();
  // Set when the work mutation succeeded; only then do reads hold or fail.
  let mutated = false;
  // Set by `settleReads`; `fail-read` reads succeed again from then on.
  let recovered = false;
  // Set by `holdStaleReads`; later reads answer with the state they saw.
  let holdStale = false;
  const fixture = createRouterTransport((router) => {
    router.rpc(
      DevSessionService.method.listDevSessions,
      async (req, { signal }) => {
        if (req.organizationId === MOCK_IDS.acme) {
          reads.push(req.includeEnded);
          if (holdStale && !mutated) {
            const response = await sessions.listDevSessions(req, { signal });
            // Ignore the abort signal, so that the old response still
            // arrives after the console canceled the read.
            await pending.hold("stale-read", undefined);
            return response;
          }
          if (mutated && mode === "fail-read" && !recovered) {
            throw new ConnectError(
              "Fixture rejected the Dev Sessions read.",
              Code.Unavailable,
            );
          } else if (
            mutated &&
            (mode === "hold-read" || mode === "failed-runner") &&
            !recovered
          ) {
            await pending.hold("hold-read", signal);
          }
        }
        return sessions.listDevSessions(req, { signal });
      },
    );
    router.rpc(DevSessionService.method.deleteDevSession, (req, context) => {
      if (mode === "fail-delete" && req.devSessionId === devSessionId) {
        throw new ConnectError(
          "Fixture rejected deletion.",
          Code.FailedPrecondition,
        );
      }
      return sessions
        .deleteDevSession(req, { signal: context.signal })
        .then((response) => {
          mutated = true;
          return response;
        });
    });
    router.service(WorkService, {
      cancelRequest(req) {
        if (mode === "fail-cancel" && req.requestId === MOCK_IDS.queuedDev) {
          throw new ConnectError(
            "Fixture rejected cancellation.",
            Code.Unavailable,
          );
        }
        return work.cancelRequest(req).then((response) => {
          mutated = true;
          return response;
        });
      },
      deleteRunner(req) {
        if (mode === "fail-delete" && req.runnerId === runnerId) {
          throw new ConnectError(
            "Fixture rejected deletion.",
            Code.FailedPrecondition,
          );
        }
        if (mode === "failed-runner" && req.runnerId === runnerId) {
          return work
            .listRunners({ organizationId: req.organizationId })
            .then(({ runners }) => {
              const stored = runners.find(
                (runner) => runner.runnerId === req.runnerId,
              );
              if (stored === undefined) {
                throw new ConnectError("runner not found", Code.NotFound);
              }
              mutated = true;
              return {
                runner: {
                  ...stored,
                  state: RunnerState.FAILED,
                  endReason: RunnerEndReason.SANDBOX_ENDED,
                  endedAt: timestampNow(),
                },
              };
            });
        }
        return work.deleteRunner(req).then((response) => {
          mutated = true;
          return response;
        });
      },
    });
  });
  const methods = new Set([
    DevSessionService.method.listDevSessions.name,
    DevSessionService.method.deleteDevSession.name,
    WorkService.method.cancelRequest.name,
    WorkService.method.deleteRunner.name,
  ]);
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (methods.has(method.name) ? fixture : mock).unary(method, ...args),
  };
  return {
    transport,
    reads,
    control: {
      /** Dev Sessions reads that wait for the test to settle them. */
      pendingReads: pending.active,
      /** Holds later reads, which answer with the state from before. */
      holdStaleReads() {
        holdStale = true;
      },
      /** Completes the held reads with their old responses. */
      releaseStaleReads() {
        holdStale = false;
        for (const { id, key } of pending.active()) {
          if (key === "stale-read") pending.release(id);
        }
      },
      /**
       * Lets the Dev Sessions reads succeed: it completes every held read and
       * stops failing the reads of `fail-read` mode.
       */
      settleReads() {
        recovered = true;
        for (const { id } of pending.active()) pending.release(id);
      },
    },
  };
}
