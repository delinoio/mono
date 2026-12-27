// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  RunnerEndReason,
  RunnerState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { OwnSandLinkService } from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";
import { devSessionDeletionFixtures } from "./dev-session-deletion-fixture.ts";
import { createRequestHolds } from "./request-holds.ts";

export const OWNSAND_REMOVAL_FIXTURE = "sandrun-e2e-ownsand-removal";
export const DELETING_RUNNER_ID = "deleting-old";

export function ownSandRemovalFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  rejectRemoval: boolean,
  options?: MockTransportOptions,
) {
  const mock = createMock({
    ...options,
    workFixtures: [
      ...(options?.workFixtures ?? []),
      ...(devSessionDeletionFixtures("running") ?? []),
      {
        organizationId: MOCK_IDS.acme,
        runners: [
          {
            runnerId: DELETING_RUNNER_ID,
            runnerProfileId: MOCK_IDS.devProfile,
            kind: WorkloadKind.DEV_SESSION,
            state: RunnerState.DELETING,
            endReason: RunnerEndReason.DELETED_BY_USER,
          },
        ],
      },
    ],
  });
  const link = createClient(OwnSandLinkService, mock);
  const work = createClient(WorkService, mock);
  const sessions = createClient(DevSessionService, mock);
  const reads: {
    list: string;
    organizationId: string;
    includeEnded: boolean;
  }[] = [];
  const pending = createRequestHolds();
  let removed = false;

  async function read(
    list: string,
    {
      organizationId,
      includeEnded,
    }: { organizationId: string; includeEnded: boolean },
    signal: AbortSignal,
  ) {
    reads.push({ list, organizationId, includeEnded });
    if (removed && organizationId === MOCK_IDS.acme && !includeEnded) {
      const fail = await pending.hold(list, signal);
      if (fail) {
        throw new ConnectError(
          "Fixture rejected the work read.",
          Code.FailedPrecondition,
        );
      }
    }
  }

  const fixture = createRouterTransport((router) => {
    router.rpc(OwnSandLinkService.method.removeOwnSandLink, async (request) => {
      if (rejectRemoval) {
        throw new ConnectError(
          "Fixture rejected link removal.",
          Code.FailedPrecondition,
        );
      }
      const response = await link.removeOwnSandLink(request);
      removed = true;
      return response;
    });
    router.rpc(WorkService.method.listRequests, async (request, { signal }) => {
      await read("Requests", request, signal);
      return work.listRequests(request, { signal });
    });
    router.rpc(WorkService.method.listRunners, async (request, { signal }) => {
      await read("Runners", request, signal);
      return work.listRunners(request, { signal });
    });
    router.rpc(
      DevSessionService.method.listDevSessions,
      async (request, { signal }) => {
        await read("Dev sessions", request, signal);
        return sessions.listDevSessions(request, { signal });
      },
    );
  });

  const methods = new Set<DescMethodUnary>([
    OwnSandLinkService.method.removeOwnSandLink,
    WorkService.method.listRequests,
    WorkService.method.listRunners,
    DevSessionService.method.listDevSessions,
  ]);
  const transport: Transport = {
    ...mock,
    unary: (method, ...args) =>
      (methods.has(method) ? fixture : mock).unary(method, ...args),
  };
  return {
    transport,
    reads,
    pendingReads: pending.active,
    finishRead(list: string, fail: boolean) {
      const hold = pending.active().findLast(({ key }) => key === list);
      if (hold === undefined) throw new Error(`No pending read for ${list}.`);
      pending.release(hold.id, fail);
    },
  };
}
