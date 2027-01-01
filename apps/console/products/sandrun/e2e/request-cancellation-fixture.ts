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
  Priority,
  RequestEndReason,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { type Request, WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const REQUEST_CANCELLATION_FIXTURE = "sandrun-e2e-request-cancellation";

export const REQUEST_CANCELLATION_LONG_LIST_FIXTURE =
  "sandrun-e2e-request-cancellation-long-list";
export const LONG_LIST_CANCELLATION_TARGET =
  "0193b000-0000-7000-8000-000000009999";

type Outcome = "running" | "ended" | "requeued" | "unavailable";

export function requestCancellationFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  options?: MockTransportOptions,
) {
  let acmeRequests: Request[] = [];
  const mock = createMock({
    ...options,
    onSeededRequests(organizationId, requests) {
      options?.onSeededRequests?.(organizationId, requests);
      if (organizationId === MOCK_IDS.acme) acmeRequests = requests;
    },
  });
  const work = createClient(WorkService, mock);
  let completeCancellation!: (outcome: Outcome) => void;
  const cancel = new Promise<Outcome>((resolve) => {
    completeCancellation = resolve;
  });
  let releaseRefresh!: () => void;
  const refresh = new Promise<void>((resolve) => {
    releaseRefresh = resolve;
  });
  const state = {
    cancellations: [] as string[],
    // -1 records an omitted count, because the page reads this as JSON.
    expectedStartAttempts: [] as number[],
    refreshCalls: 0,
  };
  let transitioned = false;
  let failRefresh = false;
  let firstJobCancellation = true;

  const fixture = createRouterTransport((router) => {
    router.service(WorkService, {
      async cancelRequest(request) {
        state.cancellations.push(request.requestId);
        state.expectedStartAttempts.push(request.expectedStartAttempts ?? -1);
        if (
          request.organizationId !== MOCK_IDS.acme ||
          request.requestId !== MOCK_IDS.queuedJob ||
          !firstJobCancellation
        ) {
          return work.cancelRequest(request);
        }
        firstJobCancellation = false;
        const outcome = await cancel;
        if (outcome === "unavailable") {
          throw new ConnectError(
            "Cancel temporarily unavailable",
            Code.Unavailable,
          );
        }

        const index = acmeRequests.findIndex(
          (row) => row.requestId === request.requestId,
        );
        const row = acmeRequests[index];
        if (row === undefined) throw new Error("Missing seeded queued request");
        const next = {
          ...row,
          state: {
            running: RequestState.RUNNING,
            ended: RequestState.ENDED,
            requeued: RequestState.QUEUED,
          }[outcome],
          startAttempts: row.startAttempts + 1,
        };
        if (outcome === "running") next.startedAt = timestampNow();
        if (outcome === "ended") {
          next.endedAt = timestampNow();
          next.endReason = RequestEndReason.COMPLETED;
        }
        // Keep rows from earlier list responses intact while refresh is held.
        acmeRequests[index] = next;
        transitioned = true;
        throw new ConnectError(
          "only a QUEUED request can be canceled",
          Code.FailedPrecondition,
        );
      },
      async listRequests(request, { signal }) {
        const response = await work.listRequests(request, { signal });
        if (!transitioned) return response;
        state.refreshCalls += 1;
        await refresh;
        if (failRefresh) {
          throw new ConnectError(
            "List temporarily unavailable",
            Code.Unavailable,
          );
        }
        return response;
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary(method, ...args) {
      const selected =
        method.name === "CancelRequest" || method.name === "ListRequests"
          ? fixture
          : mock;
      return selected.unary(method, ...args);
    },
  };
  return {
    transport,
    state,
    completeCancellation,
    completeRefresh(fail = false) {
      failRefresh = fail;
      releaseRefresh();
    },
  };
}

export interface RequestCancellationLongListFixture {
  state: {
    cancellations: string[];
    expectedStartAttempts: number[];
    refreshCalls: number;
  };
  completeCancellation: () => void;
  completeRefresh: () => void;
}

/**
 * Serves thirty queued GitHub jobs and rejects cancellation of the final job
 * with `FailedPrecondition`. The next list read omits that job.
 */
export function requestCancellationLongListFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  options?: MockTransportOptions,
): RequestCancellationLongListFixture & { transport: Transport } {
  const mock = createMock(options);
  const queuedAt = timestampNow();
  let jobs = Array.from({ length: 30 }, (_, index) => ({
    requestId:
      index === 29
        ? LONG_LIST_CANCELLATION_TARGET
        : `0193b000-0000-7000-8000-000000009${String(index + 1).padStart(3, "0")}`,
    runnerProfileId: MOCK_IDS.linuxProfile,
    kind: WorkloadKind.GITHUB_JOB,
    sourceKey: String(31_900_000 + index),
    state: RequestState.QUEUED,
    priority: Priority.NORMAL,
    queuedAt,
    githubJob: {
      githubInstallationId: 41_000_001n,
      repositoryFullName: "acme-robotics/firmware",
      githubWorkflowRunId: 77_900n + BigInt(index),
      jobName: `job ${index + 1}`,
      githubJobId: 31_900_000n + BigInt(index),
    },
  }));
  let completeCancellation!: () => void;
  const cancellation = new Promise<void>((resolve) => {
    completeCancellation = resolve;
  });
  let completeRefresh!: () => void;
  const refresh = new Promise<void>((resolve) => {
    completeRefresh = resolve;
  });
  let rejected = false;
  const state = {
    cancellations: [] as string[],
    expectedStartAttempts: [] as number[],
    refreshCalls: 0,
  };
  const fixture = createRouterTransport((router) => {
    router.service(WorkService, {
      async cancelRequest(request) {
        state.cancellations.push(request.requestId);
        state.expectedStartAttempts.push(request.expectedStartAttempts ?? -1);
        await cancellation;
        jobs = jobs.filter((job) => job.requestId !== request.requestId);
        rejected = true;
        throw new ConnectError(
          "only a QUEUED request can be canceled",
          Code.FailedPrecondition,
        );
      },
      async listRequests() {
        if (rejected) {
          state.refreshCalls += 1;
          await refresh;
        }
        return { requests: jobs, nextPageToken: "" };
      },
    });
  });
  const transport: Transport = {
    ...mock,
    unary(method, ...args) {
      const selected =
        method.name === "CancelRequest" || method.name === "ListRequests"
          ? fixture
          : mock;
      return selected.unary(method, ...args);
    },
  };
  return { transport, state, completeCancellation, completeRefresh };
}
