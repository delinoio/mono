// SPDX-License-Identifier: Apache-2.0
import {
  Code,
  ConnectError,
  createClient,
  type Transport,
} from "@connectrpc/connect";
import { MemberService } from "@delino/sandrun-protos/v1/member_pb";
import type { MockTransportOptions } from "../src/mock/mock-api.ts";
import {
  CREDENTIAL_FIXTURE,
  FIXTURE_INVITATION,
  FIXTURE_KEY,
} from "./credential-fixture-values.ts";
import { createMockTransport as createInvitationMock } from "./invitation-mock.ts";

type RequestKind = "list" | "create";

const INVITATION_ACCEPTOR = "mock-user-credential-acceptor";
const INVITATION_ACCEPTOR_HEADER = "x-sandrun-fixture-acceptor";

interface CredentialFixture {
  holdNext?: RequestKind;
  release: Partial<Record<RequestKind, (fail?: boolean) => void>>;
  pageTokens: string[];
  /**
   * Set when the client reads the held old page. Releasing the request only
   * lets the fixture answer it, so this is the client's side of the exchange.
   */
  oldPageConsumed: boolean;
  acceptInvitation?: (secret: string) => Promise<string | null>;
}

declare global {
  interface Window {
    sandrunCredentialFixture?: CredentialFixture;
  }
}

export function createMockTransport(options?: MockTransportOptions): Transport {
  const mode = sessionStorage.getItem(CREDENTIAL_FIXTURE);
  if (mode === null) return createInvitationMock(options);

  const issued = { invitation: 0, apiKey: 0 };
  const base = createInvitationMock({
    ...options,
    createCredentialSecret(kind) {
      const value = kind === "invitation" ? FIXTURE_INVITATION : FIXTURE_KEY;
      const number = ++issued[kind];
      return number === 1 ? value : `${value}_${number}`;
    },
    invitationAcceptor(context) {
      if (
        mode === "invitation" &&
        context.requestHeader.get(INVITATION_ACCEPTOR_HEADER) ===
          INVITATION_ACCEPTOR
      ) {
        return INVITATION_ACCEPTOR;
      }
      return options?.invitationAcceptor?.(context);
    },
  });

  const fixture: CredentialFixture = {
    holdNext: mode === "cold-key" ? "list" : undefined,
    release: {},
    pageTokens: [],
    oldPageConsumed: false,
  };
  if (mode === "invitation") {
    const members = createClient(MemberService, base);
    fixture.acceptInvitation = async (invitationSecret) => {
      const { organization } = await members.acceptInvitation(
        { invitationSecret },
        { headers: { [INVITATION_ACCEPTOR_HEADER]: INVITATION_ACCEPTOR } },
      );
      return organization?.organizationId ?? null;
    };
  }
  window.sandrunCredentialFixture = fixture;

  async function waitForRelease(kind: RequestKind) {
    if (fixture.holdNext !== kind) return;
    fixture.holdNext = undefined;
    const fail = await new Promise<boolean | undefined>((resolve) => {
      fixture.release[kind] = resolve;
    });
    delete fixture.release[kind];
    if (fail) {
      throw new ConnectError(
        `Fixture ${kind} failed`,
        kind === "create" ? Code.InvalidArgument : Code.Internal,
      );
    }
  }

  const listMethod = mode === "invitation" ? "ListInvitations" : "ListApiKeys";
  const createMethod =
    mode === "invitation" ? "CreateInvitation" : "CreateApiKey";
  return {
    ...base,
    async unary(method, ...args) {
      if (method.name === listMethod) {
        const response = await base.unary(method, ...args);
        // Strict Mode can cancel an initial request before it reaches the fixture.
        args[0]?.throwIfAborted();
        const token = (args[3] as { pageToken?: string }).pageToken ?? "";
        const isOldPage =
          mode === "cold-key" && fixture.pageTokens.length === 0;
        fixture.pageTokens.push(token);
        if (isOldPage) {
          Object.assign(response.message, { apiKeys: [], nextPageToken: "" });
        }
        await waitForRelease("list");
        if (!isOldPage) return response;
        return {
          ...response,
          get message() {
            fixture.oldPageConsumed = true;
            return response.message;
          },
        };
      }

      if (method.name === createMethod) {
        await waitForRelease("create");
      }

      return base.unary(method, ...args);
    },
  };
}
