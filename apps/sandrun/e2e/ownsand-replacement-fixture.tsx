// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create, type DescMethodUnary } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import {
  GetOwnSandLinkResponseSchema,
  OwnSandLinkService,
} from "@delino/sandrun-protos/v1/ownsand_link_pb";
import { createRoot } from "react-dom/client";
import { Console } from "../src/App.tsx";
import { createQueryClient } from "../src/api.ts";
import { MockAuthProvider } from "../src/auth.tsx";
import { API_RESOURCE, AuthMode } from "../src/config.ts";
import { createMockTransport, MOCK_IDS } from "../src/mock/mock-api.ts";

const queryClient = createQueryClient();
const mock = createMockTransport();
const { getOwnSandLink, setOwnSandLink } = OwnSandLinkService.method;
const writes: string[] = [];
function linkResponse(
  ownsandOrganizationId: string | undefined,
  createdAt: bigint,
) {
  return create(GetOwnSandLinkResponseSchema, {
    link:
      ownsandOrganizationId === undefined
        ? undefined
        : {
            organizationId: MOCK_IDS.acme,
            ownsandOrganizationId,
            state: OwnSandLinkState.ACTIVE,
            credentialSet: true,
            createTime: { seconds: createdAt },
          },
  });
}

let response = linkResponse(MOCK_IDS.ownsandAcme, 1_700_000_000n);
const fixture = createRouterTransport((router) => {
  router.rpc(getOwnSandLink, () => response);
  router.rpc(setOwnSandLink, ({ ownsandOrganizationId }) => {
    writes.push(ownsandOrganizationId);
    return { link: response.link };
  });
});
const methods = new Set<DescMethodUnary>([getOwnSandLink, setOwnSandLink]);
const transport: Transport = {
  ...mock,
  unary: (method, ...args) =>
    (methods.has(method) ? fixture : mock).unary(method, ...args),
};
const { queryKey } = createQueryOptions(
  getOwnSandLink,
  { organizationId: MOCK_IDS.acme },
  { transport },
);

function cacheRefresh(ownsandOrganizationId: string | undefined) {
  response = linkResponse(ownsandOrganizationId, 1_700_000_001n);
  queryClient.setQueryData(queryKey, response);
}

declare global {
  interface Window {
    sandrunOwnSandReplacementFixture: {
      cacheRefresh: typeof cacheRefresh;
      writes: typeof writes;
    };
  }
}

window.sandrunOwnSandReplacementFixture = { cacheRefresh, writes };
window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/integrations`);
createRoot(document.getElementById("root")!).render(
  <MockAuthProvider>
    <Console
      config={{
        apiOrigin: API_RESOURCE,
        authMode: AuthMode.Mock,
        logto: undefined,
      }}
      queryClient={queryClient}
      transport={transport}
    />
  </MockAuthProvider>,
);
