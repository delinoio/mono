// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { RunnerProfileService } from "@delino/sandrun-protos/v1/runner_profile_pb";
import { MAX_PAGE_SIZE } from "../src/api.ts";

export const COMPLETE_LIST_FIXTURE = "sandrun-e2e-complete-list";

export function completeListFixture(
  base: Transport,
  repeatOrganizationToken = false,
) {
  const organizations = createClient(OrganizationService, base);
  const profiles = createClient(RunnerProfileService, base);
  const members = createClient(MemberService, base);
  const state = {
    organizationTokens: [] as string[],
    profileTokens: [] as string[],
    profileContinuationAborted: false,
  };
  let repeatedToken: string | undefined;
  let holdContinuation = true;

  const fixture = createRouterTransport((router) => {
    router.rpc(
      OrganizationService.method.listOrganizations,
      async (request, { signal }) => {
        state.organizationTokens.push(request.pageToken);
        // Fail an extra call so a regression stops even without the SDK guard.
        if (request.pageToken === repeatedToken) {
          throw new ConnectError(
            "Unexpected request after a repeated token",
            Code.Internal,
          );
        }
        if (request.pageToken === "") repeatedToken = undefined;
        const page = await organizations.listOrganizations(
          { ...request, pageSize: 1 },
          { signal },
        );
        if (repeatOrganizationToken && request.pageToken !== "") {
          repeatOrganizationToken = false;
          repeatedToken = request.pageToken;
          return { ...page, nextPageToken: repeatedToken };
        }
        return page;
      },
    );
    router.rpc(
      RunnerProfileService.method.listRunnerProfiles,
      async (request, { signal }) => {
        if (request.pageSize !== MAX_PAGE_SIZE) {
          return profiles.listRunnerProfiles(request, { signal });
        }
        state.profileTokens.push(request.pageToken);
        if (holdContinuation && request.pageToken !== "") {
          holdContinuation = false;
          await new Promise<never>((_, reject) => {
            const abort = () => {
              state.profileContinuationAborted = true;
              reject(signal.reason);
            };
            if (signal.aborted) abort();
            else signal.addEventListener("abort", abort, { once: true });
          });
        }
        return profiles.listRunnerProfiles(
          { ...request, pageSize: 1 },
          { signal },
        );
      },
    );
    router.rpc(MemberService.method.listInvitations, (request, { signal }) =>
      members.listInvitations({ ...request, pageSize: 1 }, { signal }),
    );
  });
  const methods = new Set([
    OrganizationService.method.listOrganizations.name,
    RunnerProfileService.method.listRunnerProfiles.name,
    MemberService.method.listInvitations.name,
  ]);
  const transport: Transport = {
    ...base,
    unary(method, ...args) {
      return (methods.has(method.name) ? fixture : base).unary(method, ...args);
    },
  };
  return { transport, state };
}
