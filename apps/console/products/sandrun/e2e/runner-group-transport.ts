// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type {
  ListGitHubInstallationsResponse,
  ListGitHubRunnerGroupsResponse,
  UpdateGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";

interface HeldListRequests {
  gate: Promise<void>;
  requests: { signal: AbortSignal | undefined; response: Promise<unknown> }[];
}

export function runnerGroupFixture(base: Transport) {
  let groupIds: readonly bigint[] | undefined;
  let failure: Code | undefined;
  let renamedLogin: { installationId: string; login: string } | undefined;
  let heldLists: HeldListRequests | undefined;
  const updates: UpdateGitHubInstallationRequest[] = [];

  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name === "UpdateGitHubInstallation") {
        const update = args[3] as UpdateGitHubInstallationRequest;
        updates.push(update);
        // Like the server, reject a group that the organization no longer has.
        if (
          groupIds !== undefined &&
          !groupIds.includes(update.githubRunnerGroupId)
        ) {
          throw new ConnectError(
            "invalid github_runner_group_id: the GitHub organization has no such runner group",
            Code.InvalidArgument,
          );
        }
      }
      if (method.name === "ListGitHubInstallations") {
        const response = await base.unary(method, ...args);
        const rename = renamedLogin;
        if (rename !== undefined) {
          for (const installation of (
            response.message as ListGitHubInstallationsResponse
          ).installations) {
            if (installation.installationId === rename.installationId) {
              installation.githubAccountLogin = rename.login;
            }
          }
        }
        return response;
      }
      if (method.name !== "ListGitHubRunnerGroups") {
        return base.unary(method, ...args);
      }
      const read = async () => {
        if (failure !== undefined) {
          throw new ConnectError("Runner group refresh failed", failure);
        }
        const response = await base.unary(method, ...args);
        const list = response.message as ListGitHubRunnerGroupsResponse;
        const ids = groupIds;
        if (ids !== undefined) {
          list.runnerGroups = list.runnerGroups.filter((group) =>
            ids.includes(group.githubRunnerGroupId),
          );
        }
        return response;
      };
      if (heldLists === undefined) return read();
      const response = heldLists.gate.then(read);
      heldLists.requests.push({ signal: args[0], response });
      return response;
    },
  };
  return {
    transport,
    updates,
    setGroups(ids?: readonly bigint[]) {
      groupIds = ids;
    },
    renameLogin(installationId: string, login: string) {
      renamedLogin = { installationId, login };
    },
    fail(code?: Code) {
      failure = code;
    },
    holdLists() {
      let openGate!: () => void;
      const gate = new Promise<void>((resolve) => {
        openGate = resolve;
      });
      const hold: HeldListRequests = { gate, requests: [] };
      heldLists = hold;
      return {
        hasPendingRequest() {
          // Strict Mode can abort the first read and start a replacement.
          return (
            heldLists === hold &&
            hold.requests.some(({ signal }) => !signal?.aborted)
          );
        },
        async release() {
          if (heldLists === hold) heldLists = undefined;
          openGate();
          await Promise.allSettled(
            hold.requests.map(({ response }) => response),
          );
        },
      };
    },
  };
}
