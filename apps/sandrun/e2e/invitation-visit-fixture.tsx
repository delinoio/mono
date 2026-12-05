// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { type Transport } from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { MAX_PAGE_SIZE } from "../src/api.ts";
import { Console } from "../src/App.tsx";
import { MockAuthProvider } from "../src/auth.tsx";
import { AuthMode } from "../src/config.ts";
import { createMockTransport } from "../src/mock/mock-api.ts";

declare global {
  interface Window {
    invitationVisit: {
      acceptCalls: number;
      acceptSettled: boolean;
      release: () => void;
      /** Whether the cached organization list was marked stale. */
      listInvalidated: () => boolean | undefined;
    };
  }
}

const mock = createMockTransport();
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: Infinity, retry: false } },
});
let release!: () => void;
const held = new Promise<void>((resolve) => {
  release = resolve;
});
const fixture = {
  acceptCalls: 0,
  acceptSettled: false,
  release,
  listInvalidated: () =>
    queryClient.getQueryState(organizations.queryKey)?.isInvalidated,
};
window.invitationVisit = fixture;

const transport: Transport = {
  ...mock,
  async unary(method, ...args) {
    if (method.name !== "AcceptInvitation") {
      return mock.unary(method, ...args);
    }
    fixture.acceptCalls += 1;
    await held;
    try {
      return await mock.unary(method, ...args);
    } finally {
      fixture.acceptSettled = true;
    }
  },
};

// The invitation page does not use the organization list, so cache one list
// and read whether the acceptance refresh invalidated it.
const organizations = createQueryOptions(
  OrganizationService.method.listOrganizations,
  { pageSize: MAX_PAGE_SIZE },
  { transport },
);
await queryClient.fetchQuery(organizations);

window.history.replaceState(null, "", "/invitations/accept");

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <MockAuthProvider>
      <Console
        config={{
          apiOrigin: "https://api.test",
          authMode: AuthMode.Mock,
          logto: undefined,
        }}
        queryClient={queryClient}
        transport={transport}
      />
    </MockAuthProvider>
  </StrictMode>,
);
