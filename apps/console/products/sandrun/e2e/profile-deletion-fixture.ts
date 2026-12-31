// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { RunnerState, WorkloadKind } from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const PROFILE_DELETION_FIXTURE = "sandrun-e2e-profile-deletion";
export const PROFILE_DELETION_READ_ERROR = "Work list read failed.";
export const PROFILE_DELETION_WRITE_ERROR = "Profile deletion failed.";

export const PROFILE_DELETION_PENDING_RUNNERS = [
  { runnerId: "creating-run", state: RunnerState.CREATING, label: "Creating" },
  {
    runnerId: "preparing-run",
    state: RunnerState.PREPARING,
    label: "Preparing",
  },
] as const;

export const PROFILE_DELETION_CASES = [
  {
    route: "requests",
    page: "Requests",
    profile: "linux-build",
    row: "0193b000…00e1",
    action: "Cancel request 0193b000…00e1",
    ended: "Canceled",
    reason: "Profile deleted",
    method: WorkService.method.listRequests.name,
  },
  {
    route: "runners",
    page: "Runners",
    profile: "linux-build",
    row: "0193b000…00f2",
    action: "Delete runner 0193b000…00f2",
    ended: "Deleted",
    reason: "Clean up",
    method: WorkService.method.listRunners.name,
  },
  {
    route: "dev-sessions",
    page: "Dev sessions",
    profile: "windows-dev",
    row: "msvc build",
    action: "Delete",
    ended: "Canceled",
    reason: "Profile deleted",
    method: DevSessionService.method.listDevSessions.name,
  },
] as const;

export function profileDeletionFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  options?: MockTransportOptions,
) {
  const mock = createMock({
    ...options,
    workFixtures: [
      ...(options?.workFixtures ?? []),
      {
        organizationId: MOCK_IDS.acme,
        runners: PROFILE_DELETION_PENDING_RUNNERS.map(
          ({ runnerId, state }) => ({
            runnerId,
            state,
            runnerProfileId: MOCK_IDS.linuxProfile,
            kind: WorkloadKind.GITHUB_JOB,
          }),
        ),
      },
    ],
  });
  let deletedOrganizationId: string | undefined;
  let releaseRead: ((fail: boolean) => void) | undefined;
  let heldRead: Promise<boolean> | undefined;
  const reads: {
    method: string;
    organizationId: string;
    includeEnded: boolean;
  }[] = [];
  const fixture = {
    reads,
    rejectDeletion: false,
    get readPending() {
      return releaseRead !== undefined;
    },
    releaseRead(fail = false) {
      const release = releaseRead;
      releaseRead = undefined;
      release?.(fail);
    },
  };
  const transport: Transport = {
    ...mock,
    async unary(method, ...args) {
      if (
        method.name === RunnerProfileService.method.deleteRunnerProfile.name
      ) {
        if (fixture.rejectDeletion) {
          throw new ConnectError(
            PROFILE_DELETION_WRITE_ERROR,
            Code.FailedPrecondition,
          );
        }
        const response = await mock.unary(method, ...args);
        deletedOrganizationId = (args[3] as { organizationId: string })
          .organizationId;
        return response;
      }
      if (
        PROFILE_DELETION_CASES.some(
          (scenario) => scenario.method === method.name,
        )
      ) {
        const { organizationId, includeEnded } = args[3] as {
          organizationId: string;
          includeEnded: boolean;
        };
        const [signal] = args;
        try {
          if (organizationId === deletedOrganizationId) {
            heldRead ??= new Promise<boolean>((resolve) => {
              releaseRead = resolve;
            });
            if (releaseRead !== undefined) {
              const fail = await heldRead;
              signal?.throwIfAborted();
              if (fail) {
                throw new ConnectError(
                  PROFILE_DELETION_READ_ERROR,
                  Code.FailedPrecondition,
                );
              }
            }
          }
          return await mock.unary(method, ...args);
        } finally {
          // Strict Mode can abort a read and start it again on mount.
          if (!signal?.aborted) {
            reads.push({ method: method.name, organizationId, includeEnded });
          }
        }
      }
      return mock.unary(method, ...args);
    },
  };
  return { transport, fixture };
}
