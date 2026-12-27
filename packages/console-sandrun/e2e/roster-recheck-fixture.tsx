// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import { QueryClient } from "@tanstack/react-query";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { AuthContextProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_USER,
} from "../src/mock/mock-api.ts";
import { RosterChange } from "./roster-recheck-change.ts";

const mock = createMockTransport({ fillAcmeRoster: false });
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: Infinity, retry: false } },
});
const data = document.body.dataset;
const counts = { RemoveMember: 0, TransferOwnership: 0 };
data.removeRequests = "0";
data.transferRequests = "0";

const transport: Transport = {
  ...mock,
  unary(method, ...args) {
    if (method.name === "RemoveMember" || method.name === "TransferOwnership") {
      const key = method.name;
      counts[key] += 1;
      data[key === "RemoveMember" ? "removeRequests" : "transferRequests"] =
        String(counts[key]);
    }
    return mock.unary(method, ...args);
  },
};

declare global {
  interface Window {
    /**
     * Changes the cached roster and clicks the named button in the same
     * synchronous step. React cannot commit the cache change before the click
     * handler runs, so the dialog still renders the former roster.
     */
    sandrunPublishRosterAndClick(
      change: RosterChange,
      userId: string,
      buttonName: string,
    ): void;
  }
}

window.sandrunPublishRosterAndClick = (change, userId, buttonName) => {
  const [query] = queryClient.getQueryCache().findAll({
    predicate: (candidate) =>
      (candidate.queryKey[1] as { methodName?: string } | undefined)
        ?.methodName === "ListMembers",
  });
  if (!query) throw new Error("The roster is not cached");
  const button = [
    ...document.querySelectorAll<HTMLButtonElement>(
      "[role=alertdialog] button",
    ),
  ].find((candidate) => candidate.textContent?.trim() === buttonName);
  if (!button) throw new Error(`Missing confirmation button ${buttonName}`);
  if (change === RosterChange.TerminalError) {
    query.setState({
      status: "error",
      error: new ConnectError("access revoked", Code.PermissionDenied),
    });
  } else {
    queryClient.setQueryData(
      query.queryKey,
      (former: { pages: { members: { userId: string; role: Role }[] }[] }) => ({
        ...former,
        pages: former.pages.map((page) => ({
          ...page,
          members:
            change === RosterChange.Absent
              ? page.members.filter((member) => member.userId !== userId)
              : page.members.map((member) =>
                  member.userId === userId
                    ? { ...member, role: Role.OWNER }
                    : member,
                ),
        })),
      }),
    );
  }
  button.click();
};

const view = new URLSearchParams(location.search).get("view") ?? "members";
window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/${view}`);
createRoot(document.getElementById("root")!).render(
  <AuthContextProvider
    value={{
      isLoading: false,
      isAuthenticated: true,
      userId: MOCK_USER,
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
  </AuthContextProvider>,
);
