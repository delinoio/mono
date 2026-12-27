// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { create, type DescMethodUnary } from "@bufbuild/protobuf";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import { OwnSandLinkState } from "@delino/sandrun-protos/v1/common_pb";
import {
  GetOwnSandLinkResponseSchema,
  OwnSandLinkAlreadyExistsSchema,
  OwnSandLinkRemovalInProgressSchema,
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
const { getOwnSandLink, setOwnSandLink, removeOwnSandLink } =
  OwnSandLinkService.method;
const writes: string[] = [];
const replacements: (string | null)[] = [];
const createOnlyRequests: boolean[] = [];
/** A conflict that the next SetOwnSandLink request fails with, once. */
let nextConflict: "removing" | "existing" | undefined;
function linkResponse(
  ownsandOrganizationId: string | undefined,
  createdAt: bigint,
  ownsandLinkId: string,
) {
  return create(GetOwnSandLinkResponseSchema, {
    link:
      ownsandOrganizationId === undefined
        ? undefined
        : {
            organizationId: MOCK_IDS.acme,
            ownsandLinkId,
            ownsandOrganizationId,
            state: OwnSandLinkState.ACTIVE,
            credentialSet: true,
            createTime: { seconds: createdAt },
          },
  });
}

const createdAt = 1_700_000_000n;
let response = linkResponse(
  MOCK_IDS.ownsandAcme,
  createdAt,
  MOCK_IDS.ownsandAcmeLink,
);
const replacementId = "0193b000-0000-7000-8000-0000000000a3";
const removals: {
  organizationId: string;
  expectedOwnsandLinkId: string | null;
}[] = [];
const fixture = createRouterTransport((router) => {
  router.rpc(getOwnSandLink, () => response);
  router.rpc(removeOwnSandLink, ({ organizationId, expectedOwnsandLinkId }) => {
    removals.push({
      organizationId,
      expectedOwnsandLinkId: expectedOwnsandLinkId ?? null,
    });
    if (response.link?.ownsandLinkId !== expectedOwnsandLinkId) {
      throw new ConnectError(
        "the OwnSand link changed; refresh and try again",
        Code.FailedPrecondition,
      );
    }
    response = create(GetOwnSandLinkResponseSchema);
    return {};
  });
  router.rpc(
    setOwnSandLink,
    ({ ownsandOrganizationId, expectedOwnsandLinkId, createOnly }) => {
      replacements.push(expectedOwnsandLinkId ?? null);
      createOnlyRequests.push(createOnly);
      const conflict = nextConflict;
      nextConflict = undefined;
      if (conflict === "removing") {
        throw new ConnectError(
          "the OwnSand link is being removed",
          Code.FailedPrecondition,
          undefined,
          [{ desc: OwnSandLinkRemovalInProgressSchema, value: {} }],
        );
      }
      if (conflict === "existing") {
        // Another admin linked the organization after this form opened.
        response = linkResponse(MOCK_IDS.ownsandAcme, createdAt, replacementId);
        throw new ConnectError(
          "the organization already has an OwnSand link; replace its key instead",
          Code.FailedPrecondition,
          undefined,
          [{ desc: OwnSandLinkAlreadyExistsSchema, value: {} }],
        );
      }
      // A conditional replacement must name the current link and its destination.
      if (
        expectedOwnsandLinkId !== undefined &&
        (response.link?.ownsandLinkId !== expectedOwnsandLinkId ||
          response.link.ownsandOrganizationId !== ownsandOrganizationId)
      ) {
        throw new ConnectError(
          "the OwnSand link changed; refresh and try again",
          Code.FailedPrecondition,
        );
      }
      writes.push(ownsandOrganizationId);
      return { link: response.link };
    },
  );
});
const methods = new Set<DescMethodUnary>([
  getOwnSandLink,
  setOwnSandLink,
  removeOwnSandLink,
]);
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

function changeWithoutRefresh(ownsandOrganizationId: string | undefined) {
  response = linkResponse(ownsandOrganizationId, createdAt, replacementId);
}

function cacheRefresh(ownsandOrganizationId: string | undefined) {
  changeWithoutRefresh(ownsandOrganizationId);
  queryClient.setQueryData(queryKey, response);
}

function failNextWrite(conflict: "removing" | "existing") {
  nextConflict = conflict;
}

function currentLinkId() {
  return response.link?.ownsandLinkId ?? null;
}

/**
 * Sends a conditional replacement without the form, which always sends the
 * destination of the link it shows. Returns the error code, or null on success.
 */
async function sendReplacement(
  ownsandOrganizationId: string,
  expectedOwnsandLinkId: string,
) {
  try {
    await createClient(OwnSandLinkService, transport).setOwnSandLink({
      organizationId: MOCK_IDS.acme,
      ownsandOrganizationId,
      ownsandApiKey: "osk_direct_fixture",
      expectedOwnsandLinkId,
    });
    return null;
  } catch (error) {
    return ConnectError.from(error).code;
  }
}

function refreshLink() {
  return queryClient.refetchQueries({ queryKey, exact: true });
}

declare global {
  interface Window {
    sandrunOwnSandReplacementFixture: {
      cacheRefresh: typeof cacheRefresh;
      writes: typeof writes;
      removals: typeof removals;
      replacements: typeof replacements;
      createOnlyRequests: typeof createOnlyRequests;
      failNextWrite: typeof failNextWrite;
      replacementId: typeof replacementId;
      changeWithoutRefresh: typeof changeWithoutRefresh;
      currentLinkId: typeof currentLinkId;
      refreshLink: typeof refreshLink;
      sendReplacement: typeof sendReplacement;
    };
  }
}

window.sandrunOwnSandReplacementFixture = {
  cacheRefresh,
  writes,
  removals,
  replacements,
  createOnlyRequests,
  failNextWrite,
  replacementId,
  changeWithoutRefresh,
  currentLinkId,
  refreshLink,
  sendReplacement,
};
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
