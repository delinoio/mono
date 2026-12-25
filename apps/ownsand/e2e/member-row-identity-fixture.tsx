// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  type ListMembersRequest,
  type ListMembersResponse,
  MemberService,
  type RemoveMemberRequest,
  type UpdateMemberRoleRequest,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  OrganizationService,
  type TransferOwnershipRequest,
} from "@delino/ownsand-protos/v1/organization_pb";
import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { AuthContextProvider, type Auth } from "../src/auth.tsx";
import { CONSOLE_CONFIG } from "../src/build-config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../src/mock/mock-api.ts";

const params = new URLSearchParams(location.search);
const callerId = params.has("owner")
  ? MOCK_USER
  : params.has("member")
    ? "user-member-ada"
    : "user-admin-jun";
const collisions = params.has("collisions");
const transfer = params.has("transfer");
const holdContinuation = params.has("hold-continuation");
const holdRoleUpdates = params.has("hold-role-updates");
const longName = params.has("long-name") ? "W".repeat(100) : undefined;
// A third member whose display name equals the picker label that the first
// same-name member gets, so the picker has to separate the generated labels.
const lookalike = params.has("lookalike");
const lookalikeStoredId = "user-extra-003";
const lookalikeShownId = "user-alex-c";
const mock = createMockTransport({
  userId: callerId,
  extraMembers: collisions ? (longName || lookalike ? 3 : 2) : 0,
});
// Expose two accounts with the same name while keeping the mock's normal
// membership and removal behavior.
const alexIds = new Map([
  [
    "user-extra-001",
    params.has("long-id") ? `alex-${"a".repeat(100)}` : "user-alex-a",
  ],
  ["user-extra-002", "user-alex-b"],
]);
// The collision roster also shows the seeded `user-member-ada` account as the
// unnamed alias `user-unnamed`. Map every shown ID back to its stored ID so
// mutations submitted for an alias reach the mock's real member.
const unnamedShownId = "user-unnamed";
const unnamedStoredId = "user-member-ada";
const mockIds = new Map([
  ...Array.from(alexIds, ([raw, shown]) => [shown, raw] as const),
  [unnamedShownId, unnamedStoredId] as const,
  [lookalikeShownId, lookalikeStoredId] as const,
]);
const continuation = new Promise<void>((resolve) => {
  window.addEventListener(
    "ownsand-e2e-release-member-continuation",
    () => resolve(),
    {
      once: true,
    },
  );
});
const mutationLogKey = "ownsand-e2e-member-mutations";
const leaveRequestsKey = "ownsand-e2e-leave-requests";
const transferRequestKey = "ownsand-e2e-transfer-request";
const leaveRefreshPathKey = "ownsand-e2e-leave-refresh-path";
sessionStorage.setItem(mutationLogKey, "[]");
sessionStorage.removeItem("ownsand-e2e-role-updates");
sessionStorage.removeItem("ownsand-e2e-role-refreshes");
sessionStorage.setItem(leaveRequestsKey, "[]");
sessionStorage.removeItem(leaveRefreshPathKey);
if (transfer) sessionStorage.removeItem(transferRequestKey);
const memberMutations: string[] = [];
const leaveRequests: { organizationId?: string; userId?: string }[] = [];
const organizationRefresh = new Promise<void>((resolve) => {
  window.addEventListener(
    "ownsand-e2e-release-leave-refresh",
    () => resolve(),
    {
      once: true,
    },
  );
});
const roleUpdates: UpdateMemberRoleRequest[] = [];
let roleRefreshCount = 0;
let refreshAfterRoleUpdate = false;
const roleRefresh = new Promise<void>((resolve) => {
  window.addEventListener("ownsand-e2e-release-role-refresh", () => resolve(), {
    once: true,
  });
});

function waitForRoleUpdate(userId: string): Promise<boolean> {
  return new Promise((resolve) => {
    const release = (event: Event) => {
      const result = (event as CustomEvent<{ userId: string; fail: boolean }>)
        .detail;
      if (result.userId !== userId) return;
      window.removeEventListener("ownsand-e2e-release-role-update", release);
      resolve(result.fail);
    };
    window.addEventListener("ownsand-e2e-release-role-update", release);
  });
}

const transport: typeof mock = {
  ...mock,
  async unary(method, signal, timeout, header, input, contextValues) {
    const isMemberMethod = method.parent.typeName === MemberService.typeName;
    if (
      isMemberMethod &&
      method.name === MemberService.method.updateMemberRole.name
    ) {
      const request = input as UpdateMemberRoleRequest;
      roleUpdates.push(request);
      sessionStorage.setItem(
        "ownsand-e2e-role-updates",
        JSON.stringify(roleUpdates),
      );
      if (holdRoleUpdates) {
        if (await waitForRoleUpdate(request.userId)) {
          throw new ConnectError(
            "The fixture rejected the role change.",
            Code.Unavailable,
          );
        }
        refreshAfterRoleUpdate = true;
      }
      if (collisions) {
        input = {
          ...input,
          userId: mockIds.get(request.userId) ?? request.userId,
        };
      }
    }
    if (
      isMemberMethod &&
      method.name === MemberService.method.listMembers.name &&
      refreshAfterRoleUpdate
    ) {
      roleRefreshCount += 1;
      sessionStorage.setItem(
        "ownsand-e2e-role-refreshes",
        String(roleRefreshCount),
      );
      await roleRefresh;
    }
    if (
      (collisions || longName) &&
      isMemberMethod &&
      method.name === MemberService.method.listMembers.name
    ) {
      const request = input as ListMembersRequest;
      if (holdContinuation && request.pageToken) await continuation;
      const response = await mock.unary(
        method,
        signal,
        timeout,
        header,
        holdContinuation ? { ...input, pageSize: 4 } : input,
        contextValues,
      );
      const message = response.message as ListMembersResponse;
      const members = message.members.map((member) => {
        const alexId = alexIds.get(member.userId);
        if (alexId !== undefined) {
          return { ...member, userId: alexId, displayName: "Alex Kim" };
        }
        if (lookalike && member.userId === lookalikeStoredId) {
          return {
            ...member,
            userId: lookalikeShownId,
            displayName: "Alex Kim (user-alex-a)",
          };
        }
        if (
          longName &&
          (member.userId === "user-member-ada" ||
            member.userId === "user-extra-003")
        ) {
          return { ...member, displayName: longName };
        }
        if (collisions && member.userId === unnamedStoredId) {
          return { ...member, userId: unnamedShownId };
        }
        return member;
      });
      return {
        ...response,
        message: { ...response.message, members },
      };
    }
    if (
      isMemberMethod &&
      method.name !== MemberService.method.listMembers.name &&
      method.name !== MemberService.method.listInvitations.name
    ) {
      memberMutations.push(method.name);
      sessionStorage.setItem(mutationLogKey, JSON.stringify(memberMutations));
      if (method.name === MemberService.method.removeMember.name) {
        const request = input as RemoveMemberRequest;
        const { organizationId, userId } = request;
        leaveRequests.push({ organizationId, userId });
        sessionStorage.setItem(leaveRequestsKey, JSON.stringify(leaveRequests));
        if (collisions) {
          input = {
            ...input,
            userId: mockIds.get(userId) ?? userId,
          };
        }
      }
    }
    if (
      transfer &&
      method.parent.typeName === OrganizationService.typeName &&
      method.name === OrganizationService.method.transferOwnership.name
    ) {
      const { organizationId, userId } = input as TransferOwnershipRequest;
      sessionStorage.setItem(
        transferRequestKey,
        JSON.stringify({ organizationId, userId }),
      );
      input = { ...input, userId: mockIds.get(userId) ?? userId };
    }
    if (
      method.parent.typeName === OrganizationService.typeName &&
      method.name === OrganizationService.method.listOrganizations.name &&
      !collisions &&
      leaveRequests.length > 0
    ) {
      sessionStorage.setItem(leaveRefreshPathKey, location.pathname);
      await organizationRefresh;
    }
    return mock.unary(method, signal, timeout, header, input, contextValues);
  },
};

const signedIn: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: undefined,
  signIn: async () => {},
  signInFailed: false,
  signOut: async () => {},
  signOutFailed: false,
  getAccessToken: async () => undefined,
};

function MemberIdentityFixture() {
  const [userId, setUserId] = useState(
    params.has("owner") ? callerId : params.has("empty") ? "" : undefined,
  );

  useEffect(() => {
    const resolveCaller = () => setUserId(callerId);
    window.addEventListener("ownsand-e2e-resolve-member-caller", resolveCaller);
    return () =>
      window.removeEventListener(
        "ownsand-e2e-resolve-member-caller",
        resolveCaller,
      );
  }, []);

  return (
    <AuthContextProvider value={{ ...signedIn, userId }}>
      <Console config={CONSOLE_CONFIG} transport={transport} />
    </AuthContextProvider>
  );
}

history.replaceState(
  null,
  "",
  `/orgs/${MOCK_IDS.acme}/${transfer ? "settings?tab=danger" : "members"}`,
);
const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(<MemberIdentityFixture />);
