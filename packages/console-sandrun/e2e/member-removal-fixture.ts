// SPDX-License-Identifier: Apache-2.0
import type { DescMethodUnary } from "@bufbuild/protobuf";
import { timestampNow } from "@bufbuild/protobuf/wkt";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  ApiKeyState,
  GuestOs,
  RequestState,
  WorkloadKind,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

export const MEMBER_REMOVAL_FIXTURE = "sandrun-e2e-member-removal";
export const REMOVED_MEMBER_ID = "mock-user-lin";
export const MEMBER_SESSION_LABEL = "member build";
export const REMOVED_MEMBER_KEY_ID = "0193b000-0000-7000-8000-000000000092";

export function memberRemovalFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  rejectRemoval: boolean,
  options?: MockTransportOptions,
) {
  const sessionId = "0193b000-0000-7000-8000-0000000000a3";
  const queued = {
    runnerProfileId: MOCK_IDS.devProfile,
    ownerUserId: REMOVED_MEMBER_ID,
    guestOs: GuestOs.WINDOWS,
    state: RequestState.QUEUED,
    queuedAt: timestampNow(),
  };
  const mock = createMock({
    ...options,
    apiKeyFixtures: [
      ...(options?.apiKeyFixtures ?? []),
      {
        organizationId: MOCK_IDS.acme,
        userId: REMOVED_MEMBER_ID,
        apiKeyId: REMOVED_MEMBER_KEY_ID,
        name: "member fixture key",
        state: ApiKeyState.ACTIVE,
        createdAt: queued.queuedAt,
      },
    ],
    workFixtures: [
      ...(options?.workFixtures ?? []),
      {
        organizationId: MOCK_IDS.acme,
        requests: [
          { ...queued, requestId: sessionId, kind: WorkloadKind.DEV_SESSION },
        ],
        devSessions: [
          {
            ...queued,
            devSessionId: sessionId,
            label: MEMBER_SESSION_LABEL,
            runnerProfileName: "windows-dev",
          },
        ],
      },
    ],
  });
  const members = createClient(MemberService, mock);
  const sessions = createClient(DevSessionService, mock);
  let finishRemoval!: () => void;
  let resolveRead!: (fail: boolean) => void;
  const removal = new Promise<void>((resolve) => {
    finishRemoval = resolve;
  });
  const read = new Promise<boolean>((resolve) => {
    resolveRead = resolve;
  });
  const reads: { organizationId: string; includeEnded: boolean }[] = [];
  let removed = false;
  let holdRead = true;
  const state = { removalPending: false, readPending: false };
  const fixture = createRouterTransport((router) => {
    router.rpc(MemberService.method.listMembers, async (request) => {
      if (request.organizationId !== MOCK_IDS.acme) {
        return members.listMembers(request);
      }
      // This fixture needs only the owner, admin and removable member.
      const response = await members.listMembers({ ...request, pageSize: 3 });
      return { members: response.members, nextPageToken: "" };
    });
    router.rpc(MemberService.method.removeMember, async (request) => {
      if (rejectRemoval) {
        throw new ConnectError(
          "Fixture rejected member removal.",
          Code.FailedPrecondition,
        );
      }
      state.removalPending = true;
      await removal;
      const response = await members.removeMember(request);
      removed = true;
      state.removalPending = false;
      return response;
    });
    router.rpc(DevSessionService.method.listDevSessions, async (request) => {
      const { organizationId, includeEnded } = request;
      reads.push({ organizationId, includeEnded });
      if (
        removed &&
        organizationId === MOCK_IDS.acme &&
        !includeEnded &&
        holdRead
      ) {
        state.readPending = true;
        if (await read) {
          throw new ConnectError(
            "Fixture rejected the session read.",
            Code.FailedPrecondition,
          );
        }
      }
      return sessions.listDevSessions(request);
    });
  });
  const methods = new Set<DescMethodUnary>([
    MemberService.method.listMembers,
    MemberService.method.removeMember,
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
    state,
    finishRemoval,
    finishRead(fail: boolean) {
      holdRead = false;
      state.readPending = false;
      resolveRead(fail);
    },
  };
}
