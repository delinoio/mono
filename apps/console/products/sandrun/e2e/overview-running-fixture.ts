// SPDX-License-Identifier: Apache-2.0
import type { MessageInitShape } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import {
  Priority,
  RequestState,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import {
  type WatchQueueResponseSchema,
  WorkService,
} from "@delino/sandrun-protos/v1/work_pb";

export const OVERVIEW_RUNNING_FIXTURE = "sandrun-e2e-overview-running";

export enum OverviewRunningScenario {
  Paused = "paused",
  ResumeQueued = "resume-queued",
  Mixed = "mixed",
}

declare global {
  interface Window {
    setSandRunQueueSessionState?: (state: RequestState) => void;
  }
}

export function overviewRunningFixture(
  base: Transport,
  scenario: OverviewRunningScenario,
): Transport {
  const runnerId = "dev-runner";
  const devSession = {
    requestId: "dev-session",
    runnerId,
    priority: Priority.NORMAL,
    kind: WorkloadKind.DEV_SESSION,
    state:
      scenario === OverviewRunningScenario.ResumeQueued
        ? RequestState.RESUME_QUEUED
        : RequestState.PAUSED,
  };
  const otherRequests =
    scenario === OverviewRunningScenario.Mixed
      ? [
          {
            ...devSession,
            requestId: "resuming-session",
            runnerId: "resume-runner",
            state: RequestState.RESUME_QUEUED,
          },
          {
            requestId: "running-job",
            kind: WorkloadKind.GITHUB_JOB,
            priority: Priority.HIGH,
            state: RequestState.RUNNING,
          },
          {
            requestId: "queued-job",
            kind: WorkloadKind.GITHUB_JOB,
            priority: Priority.HIGH,
            state: RequestState.QUEUED,
          },
        ]
      : [];
  const fixture = createRouterTransport((router) => {
    router.service(WorkService, {
      listRequests: () => ({ requests: [devSession, ...otherRequests] }),
      async *watchQueue(
        _request,
        { signal },
      ): AsyncIterable<MessageInitShape<typeof WatchQueueResponseSchema>> {
        let wake: (() => void) | undefined;
        const updates: RequestState[] = [];
        const onState = (state: RequestState) => {
          devSession.state = state;
          updates.push(state);
          wake?.();
        };
        window.setSandRunQueueSessionState = onState;
        const onAbort = () => wake?.();
        signal.addEventListener("abort", onAbort, { once: true });
        try {
          for (const request of [devSession, ...otherRequests]) {
            yield { event: { case: "request", value: request } };
          }
          yield {
            event: {
              case: "runner",
              value: { runnerId, state: RunnerState.BUSY },
            },
          };
          yield { event: { case: "snapshotComplete", value: {} } };
          while (!signal.aborted) {
            const state = updates.shift();
            if (state === undefined) {
              await new Promise<void>((resolve) => {
                wake = resolve;
              });
              wake = undefined;
            } else {
              yield {
                event: { case: "request", value: { ...devSession, state } },
              };
            }
          }
        } finally {
          signal.removeEventListener("abort", onAbort);
          if (window.setSandRunQueueSessionState === onState) {
            delete window.setSandRunQueueSessionState;
          }
        }
      },
    });
  });
  return {
    unary: (method, ...args) =>
      (method.parent === WorkService &&
      method.name === WorkService.method.listRequests.name
        ? fixture
        : base
      ).unary(method, ...args),
    stream: (method, ...args) =>
      (method.parent === WorkService &&
      method.name === WorkService.method.watchQueue.name
        ? fixture
        : base
      ).stream(method, ...args),
  };
}
