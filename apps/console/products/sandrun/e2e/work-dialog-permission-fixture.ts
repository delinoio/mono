// SPDX-License-Identifier: Apache-2.0
import { isMessage } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import {
  RequestState,
  Role,
  RunnerState,
} from "@delino/sandrun-protos/v1/common_pb";
import { DevSessionService } from "@delino/sandrun-protos/v1/dev_session_pb";
import { GetOrganizationResponseSchema } from "@delino/sandrun-protos/v1/organization_pb";
import { WorkService } from "@delino/sandrun-protos/v1/work_pb";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

export const WORK_DIALOG_PERMISSION_FIXTURE =
  "sandrun-e2e-work-dialog-permission";

type Opening = {
  page: string;
  row: string;
  rowRole: "row" | "listitem";
  opener: string;
  role: "dialog" | "alertdialog";
  title: string;
  action: string;
  draftDefault?: string;
};

const otherSessionDelete: Opening = {
  page: "dev-sessions",
  row: "compiler check",
  rowRole: "row",
  opener: "Delete",
  role: "alertdialog",
  title: `Delete dev session compiler check (${MOCK_IDS.devSessionOther})?`,
  action: "Delete dev session",
};

export const runnerDelete: Opening = {
  page: "runners",
  row: "0193b000…00f2",
  rowRole: "row",
  opener: "Delete",
  role: "alertdialog",
  title: `Delete runner ${MOCK_IDS.warmRunner}?`,
  action: "Delete runner",
};

export const ownSessionDelete: Opening = {
  ...otherSessionDelete,
  row: "msvc build",
  title: `Delete dev session msvc build (${MOCK_IDS.queuedDev})?`,
};

export const editProfile: Opening = {
  page: "profiles",
  row: "linux-build",
  rowRole: "listitem",
  opener: "Edit linux-build",
  role: "dialog",
  title: "Edit linux-build",
  action: "Save changes",
  draftDefault: "linux-build",
};

export const workDialogOpenings: readonly Opening[] = [
  {
    page: "requests",
    row: "0193b000…00e1",
    rowRole: "row",
    opener: "Cancel",
    role: "alertdialog",
    title: `Cancel request acme-robotics/firmware · test (ubuntu) (${MOCK_IDS.queuedJob})?`,
    action: "Cancel request",
  },
  runnerDelete,
  {
    page: "profiles",
    row: "linux-build",
    rowRole: "listitem",
    opener: "Create runner profile",
    role: "dialog",
    title: "Create a runner profile",
    action: "Create profile",
    draftDefault: "",
  },
  editProfile,
  {
    page: "profiles",
    row: "linux-build",
    rowRole: "listitem",
    opener: "Delete linux-build",
    role: "alertdialog",
    title: "Delete linux-build?",
    action: "Delete profile",
  },
  otherSessionDelete,
];

export type WorkListMode =
  "active" | "ended" | "missing" | "deleting" | "unavailable";

export function workDialogPermissionFixture(base: Transport) {
  const mutationMethods = new Set([
    "CancelRequest",
    "DeleteRunner",
    "CreateRunnerProfile",
    "UpdateRunnerProfile",
    "DeleteRunnerProfile",
    "DeleteDevSession",
  ]);
  const sessions = createClient(DevSessionService, base);
  const work = createClient(WorkService, base);
  let workListMode: WorkListMode = "active";
  const workListReads: WorkListMode[] = [];
  function recordWorkListRead() {
    workListReads.push(workListMode);
    if (workListMode === "unavailable") {
      throw new ConnectError("Fixture list refresh failed.", Code.Unavailable);
    }
  }
  const listFixture = createRouterTransport((router) => {
    router.service(WorkService, {
      async listRunners(request) {
        if (request.organizationId !== MOCK_IDS.acme)
          return work.listRunners(request);
        recordWorkListRead();
        const response = await work.listRunners(request);
        if (workListMode === "missing") {
          response.runners = response.runners.filter(
            (runner) => runner.runnerId !== MOCK_IDS.warmRunner,
          );
        }
        const selected = response.runners.find(
          (runner) => runner.runnerId === MOCK_IDS.warmRunner,
        );
        if (selected && workListMode === "ended")
          selected.state = RunnerState.DELETED;
        if (selected && workListMode === "deleting")
          selected.state = RunnerState.DELETING;
        return response;
      },
    });
    router.service(DevSessionService, {
      async listDevSessions(request) {
        if (request.organizationId !== MOCK_IDS.acme)
          return sessions.listDevSessions(request);
        recordWorkListRead();
        const response = await sessions.listDevSessions(request);
        const withEnded = request.includeEnded
          ? response
          : await sessions.listDevSessions({ ...request, includeEnded: true });
        const other = withEnded.devSessions.find(
          (session) => session.devSessionId === MOCK_IDS.devSessionOther,
        );
        if (other !== undefined) {
          other.state = RequestState.QUEUED;
          if (!request.includeEnded) response.devSessions.push(other);
        }
        if (workListMode === "missing") {
          response.devSessions = response.devSessions.filter(
            (session) => session.devSessionId !== MOCK_IDS.queuedDev,
          );
        }
        const selected = response.devSessions.find(
          (session) => session.devSessionId === MOCK_IDS.queuedDev,
        );
        if (selected && workListMode === "ended")
          selected.state = RequestState.ENDED;
        return response;
      },
    });
  });
  let role = Role.ADMIN;
  const organizationReads: Role[] = [];
  // `result` is set when the mutation resolves and `error` when it rejects, so
  // tests can assert the outcome next to the recorded input.
  const mutations: {
    method: string;
    input: unknown;
    result?: unknown;
    error?: unknown;
  }[] = [];
  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      const mutation = mutationMethods.has(method.name)
        ? { method: method.name, input: args[3] }
        : undefined;
      if (mutation) mutations.push(mutation);
      if (
        method.name === DevSessionService.method.listDevSessions.name ||
        method.name === WorkService.method.listRunners.name
      ) {
        return listFixture.unary(method, ...args);
      }
      let result;
      try {
        result = await base.unary(method, ...args);
      } catch (error) {
        if (mutation) Object.assign(mutation, { error });
        throw error;
      }
      if (mutation) Object.assign(mutation, { result: result.message });
      if (
        isMessage(result.message, GetOrganizationResponseSchema) &&
        result.message.organization?.organizationId === MOCK_IDS.acme
      ) {
        result.message.organization.callerRole = role;
        organizationReads.push(role);
      }
      return result;
    },
  };
  return {
    transport,
    organizationReads,
    mutations,
    workListReads,
    setWorkListMode(mode: WorkListMode) {
      workListMode = mode;
    },
    setRole(next: Role) {
      role = next;
    },
  };
}
