// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import type {
  ListGitHubRunnerGroupsResponse,
  UpdateGitHubInstallationRequest,
} from "@delino/sandrun-protos/v1/github_pb";

export function runnerGroupFixture(base: Transport) {
  let groupIds: readonly bigint[] | undefined;
  let failure: Code | undefined;
  let listGate: Promise<void> | undefined;
  const updates: UpdateGitHubInstallationRequest[] = [];

  const transport: Transport = {
    ...base,
    async unary(method, ...args) {
      if (method.name === "UpdateGitHubInstallation") {
        updates.push(args[3] as UpdateGitHubInstallationRequest);
      }
      if (method.name !== "ListGitHubRunnerGroups") {
        return base.unary(method, ...args);
      }
      if (listGate !== undefined) await listGate;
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
    },
  };
  return {
    transport,
    updates,
    setGroups(ids?: readonly bigint[]) {
      groupIds = ids;
    },
    fail(code?: Code) {
      failure = code;
    },
    holdLists() {
      // Strict Mode can restart the initial request before the list loads.
      let release!: () => void;
      listGate = new Promise<void>((resolve) => {
        release = resolve;
      });
      return () => {
        listGate = undefined;
        release();
      };
    },
  };
}
