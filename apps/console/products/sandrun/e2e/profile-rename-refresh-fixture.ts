// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";

/**
 * Session storage key that fails every runner profile list read after a
 * successful runner profile update, so the list shows what the console caches
 * while the refresh is stale. The value is only a marker.
 */
export const PROFILE_RENAME_REFRESH_FIXTURE =
  "sandrun-e2e-profile-rename-refresh";

export function profileRenameRefreshFixture(base: Transport): Transport {
  let updated = false;
  return {
    ...base,
    async unary(method, ...args) {
      if (
        updated &&
        method.name === RunnerProfileService.method.listRunnerProfiles.name
      ) {
        throw new ConnectError("The list is unavailable.", Code.Unavailable);
      }
      const response = await base.unary(method, ...args);
      if (
        method.name === RunnerProfileService.method.updateRunnerProfile.name
      ) {
        updated = true;
      }
      return response;
    },
  };
}
