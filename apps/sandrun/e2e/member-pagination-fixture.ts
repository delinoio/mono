// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import { MOCK_IDS } from "../src/mock/mock-api.ts";

export const MEMBER_PAGINATION_FIXTURE = "sandrun-e2e-member-pagination";

export enum MemberPaginationMode {
  Repeat = "repeat",
  Cycle = "cycle",
}

declare global {
  interface Window {
    sandrunMemberPagination?: { reads: string[]; repaired: boolean };
  }
}

export function memberPaginationFixture(
  base: Transport,
  mode: MemberPaginationMode,
): Transport {
  const client = createClient(MemberService, base);
  const state: NonNullable<Window["sandrunMemberPagination"]> = {
    reads: [],
    repaired: false,
  };
  window.sandrunMemberPagination = state;

  const fixture = createRouterTransport((router) => {
    router.service(MemberService, {
      listMembers(request) {
        const { organizationId, pageToken } = request;
        if (organizationId !== MOCK_IDS.acme)
          return client.listMembers(request);
        state.reads.push(pageToken);
        if (state.reads.length > 8) {
          throw new ConnectError("Fixture pagination limit", Code.Internal);
        }
        const page = (
          userId: string,
          displayName: string,
          nextPageToken = "",
        ) => ({
          members: [{ organizationId, userId, displayName, role: Role.MEMBER }],
          nextPageToken,
        });
        if (!pageToken) return page("first", "First member", "next");
        if (mode === MemberPaginationMode.Cycle && pageToken === "next") {
          return page("second", "Second member", "later");
        }
        if (pageToken === "end") return page("final", "Final member");
        if (state.repaired) return page("repaired", "Recovered member", "end");
        return page("rejected", "Rejected member", "next");
      },
    });
  });
  return {
    ...base,
    unary: (method, ...args) =>
      (method.name === MemberService.method.listMembers.name
        ? fixture
        : base
      ).unary(method, ...args),
  };
}
