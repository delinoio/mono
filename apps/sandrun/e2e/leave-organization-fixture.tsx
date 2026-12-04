// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  MemberSchema,
  MemberService,
  RemoveMemberRequestSchema,
} from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { AuthContextProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../src/mock/mock-api.ts";

const mock = createMockTransport();
const organizations = createClient(OrganizationService, mock);
const members = createClient(MemberService, mock);
let callerRole: Role | undefined;
const fixtureTransport = createRouterTransport((router) => {
  router.rpc(OrganizationService.method.getOrganization, async (request) => {
    const response = await organizations.getOrganization(request);
    if (response.organization && callerRole !== undefined) {
      response.organization.callerRole = callerRole;
    }
    return response;
  });
  router.rpc(MemberService.method.listMembers, async (request) => {
    const response = await members.listMembers(request);
    if (request.organizationId === MOCK_IDS.globex) {
      response.members.push(
        create(MemberSchema, {
          organizationId: request.organizationId,
          userId: "mock-user-lin",
          role: Role.MEMBER,
          displayName: "Lin Chen",
        }),
      );
    }
    return response;
  });
});
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: Infinity, retry: false } },
});
const data = document.body.dataset;
let leaveRequests = 0;
let organizationReads = 0;
let rosterReads = 0;
data.leaveRequests = "0";

const transport: Transport = {
  ...mock,
  async unary(method, signal, timeout, header, input, contextValues) {
    if (method.name === "ListOrganizations") {
      data.organizationReads = String(++organizationReads);
      data.pathAtOrganizationRead = window.location.pathname;
    }
    if (method.name === "ListMembers") {
      data.rosterReads = String(++rosterReads);
    }
    if (method.name === "RemoveMember") {
      const request = input as MessageInitShape<
        typeof RemoveMemberRequestSchema
      >;
      data.leaveRequests = String(++leaveRequests);
      data.leaveOrganizationId = request.organizationId;
      data.leaveUserId = request.userId;
      const result = await new Promise<string>((resolve) => {
        window.addEventListener(
          "sandrun-e2e-leave-result",
          (event) => resolve((event as CustomEvent<string>).detail),
          { once: true },
        );
      });
      if (result === "unavailable") {
        throw new ConnectError("Fixture leave failed", Code.Unavailable);
      }
    }
    const delegate =
      method.name === "GetOrganization" || method.name === "ListMembers"
        ? fixtureTransport
        : mock;
    return delegate.unary(
      method,
      signal,
      timeout,
      header,
      input,
      contextValues,
    );
  },
};

function LeaveOrganizationFixture() {
  const [userId, setUserId] = useState<string>();
  useEffect(() => {
    const setCaller = (event: Event) => {
      const value = (event as CustomEvent<string>).detail;
      setUserId(
        value === "resolved" ? MOCK_USER : value === "" ? "" : undefined,
      );
    };
    window.addEventListener("sandrun-e2e-caller", setCaller);
    return () => window.removeEventListener("sandrun-e2e-caller", setCaller);
  }, []);
  return (
    <AuthContextProvider
      value={{
        isLoading: false,
        isAuthenticated: true,
        userId,
        signIn: async () => {},
        signInFailed: false,
        signOut: async () => {},
        signOutFailed: false,
        getAccessToken: async () => undefined,
      }}
    >
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        transport={transport}
        queryClient={queryClient}
      />
    </AuthContextProvider>
  );
}

const role = new URLSearchParams(location.search).get("role");
const organizationId =
  role === "owner"
    ? MOCK_IDS.acme
    : role === "admin"
      ? MOCK_IDS.globex
      : MOCK_IDS.northwind;
declare global {
  interface Window {
    sandrunRefreshLeaveRole(role: Role): Promise<void>;
    sandrunStaleLeaveConfirm?: HTMLButtonElement;
  }
}

window.sandrunRefreshLeaveRole = (role) => {
  callerRole = role;
  const queryKey = createConnectQueryKey({
    schema: OrganizationService.method.getOrganization,
    input: { organizationId },
    transport,
    cardinality: "finite",
  });
  return queryClient.refetchQueries({ queryKey, exact: true });
};
window.history.replaceState(null, "", `/orgs/${organizationId}/members`);
createRoot(document.getElementById("root")!).render(
  <LeaveOrganizationFixture />,
);
