// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS, type MockTransportOptions } from "../src/mock/mock-api.ts";

/** Session storage key that selects this fixture. */
export const LEAVE_WORK_LISTS_FIXTURE = "sandrun-e2e-leave-work-lists";

const WORK_LIST_METHODS = [
  WorkService.method.listRequests,
  WorkService.method.listRunners,
  DevSessionService.method.listDevSessions,
] as const;

/**
 * Wraps the mock API for the leave-and-rejoin cases. The fixture holds every
 * leave response until the test releases it, fails the leave on request and
 * can hold the work list reads of the Acme organization, so a test sees what
 * the console shows while a fresh read is pending. It records every work list
 * read.
 */
export function leaveWorkListsFixture(
  createMock: (options?: MockTransportOptions) => Transport,
  options?: MockTransportOptions,
) {
  const mock = createMock(options);
  const members = createClient(MemberService, mock);
  const state = {
    leavePending: false,
    readsPending: 0,
    reads: [] as { method: string; organizationId: string }[],
  };
  let finishLeave!: (fail: boolean) => void;
  const leave = new Promise<boolean>((resolve) => {
    finishLeave = resolve;
  });
  let holdReads = false;
  let finishReads!: () => void;
  const heldReads = new Promise<void>((resolve) => {
    finishReads = resolve;
  });
  const fixture = createRouterTransport((router) => {
    router.rpc(MemberService.method.removeMember, async (request) => {
      state.leavePending = true;
      const fail = await leave;
      state.leavePending = false;
      if (fail) {
        throw new ConnectError(
          "Fixture rejected the leave.",
          Code.FailedPrecondition,
        );
      }
      return members.removeMember(request);
    });
  });
  const reads = new Set<string>(WORK_LIST_METHODS.map((method) => method.name));
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      if (method.name === MemberService.method.removeMember.name) {
        return fixture.unary(
          method,
          signal,
          timeout,
          header,
          input,
          contextValues,
        );
      }
      if (reads.has(method.name)) {
        const { organizationId } = input as { organizationId: string };
        state.reads.push({ method: method.name, organizationId });
        if (holdReads && organizationId === MOCK_IDS.acme) {
          state.readsPending += 1;
          await heldReads;
          state.readsPending -= 1;
        }
      }
      return mock.unary(method, signal, timeout, header, input, contextValues);
    },
  };
  return {
    transport,
    state,
    /** Answers the held leave request, with a failure when `fail` is true. */
    finishLeave: (fail: boolean) => finishLeave(fail),
    /** Holds the Acme work list reads that start from now on. */
    holdReads() {
      holdReads = true;
    },
    /** Answers every held read and stops holding. */
    finishReads() {
      holdReads = false;
      finishReads();
    },
  };
}
