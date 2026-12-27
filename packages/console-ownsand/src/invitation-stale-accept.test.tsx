// SPDX-License-Identifier: Apache-2.0
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { MemberService } from "@delino/ownsand-protos/v1/member_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { QueryClient } from "@tanstack/react-query";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { pendingInvitation } from "./invitation.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
  MOCK_USER,
} from "./mock/mock-api.ts";
import {
  holdingTransport,
  renderConsole,
  settle,
  testConfig,
} from "./test-support.tsx";

// The earlier link is a real mock invitation, so that its late success is a
// success of the mock control plane. The newer link needs no valid secret:
// the tests check which secret is stored and sent.
const SECRET_A = MOCK_INVITATION_SECRET;
const SECRET_B = "osi_newer_B";

function authValue(signedIn: boolean): Auth {
  return {
    isLoading: false,
    isAuthenticated: signedIn,
    userId: signedIn ? MOCK_USER : undefined,
    signIn: async () => {},
    signInFailed: false,
    signOut: async () => {},
    signOutFailed: false,
    getAccessToken: async () => "token",
  };
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

/**
 * Starts an accept request for invitation A and holds it, opens link B on the
 * same page, then signs the user out and presses "Sign in to accept" for B, so
 * that B's secret waits in `sessionStorage` for its sign-in redirect while A's
 * request is still in flight.
 */
async function startStaleAcceptWithNewerSignIn(queryClient?: QueryClient) {
  const held = holdingTransport(["AcceptInvitation"]);
  window.history.replaceState(
    null,
    "",
    `/invitations/accept#secret=${SECRET_A}`,
  );
  const client =
    queryClient ??
    new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
  const tree = (signedIn: boolean) => (
    <AuthContextProvider value={authValue(signedIn)}>
      <Console
        config={testConfig}
        transport={held.transport}
        queryClient={client}
      />
    </AuthContextProvider>
  );
  const view = render(tree(true));
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
  });
  expect(held.calls.AcceptInvitation).toHaveLength(1);
  expect(
    (held.calls.AcceptInvitation[0].input as { invitationSecret: string })
      .invitationSecret,
  ).toBe(SECRET_A);
  await act(async () => {
    window.location.hash = `secret=${SECRET_B}`;
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  });
  view.rerender(tree(false));
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Sign in to accept" }),
    );
  });
  expect(pendingInvitation.read()).toBe(SECRET_B);
  return { held, client };
}

/** Loads the invitation page as the sign-in return does and accepts. */
async function acceptAfterSignInReturn(
  held: ReturnType<typeof holdingTransport>,
) {
  cleanup();
  renderConsole("/invitations/accept", { transport: held.transport });
  await act(async () => {
    fireEvent.click(
      await screen.findByRole("button", { name: "Accept invitation" }),
    );
  });
  const calls = held.calls.AcceptInvitation;
  expect(calls).toHaveLength(2);
  expect(
    (calls[1].input as { invitationSecret: string }).invitationSecret,
  ).toBe(SECRET_B);
  calls[1].settle();
  await settle(60);
}

describe("a stale invitation acceptance", () => {
  test("keeps the secret of a newer link when the earlier request succeeds", async () => {
    const { held } = await startStaleAcceptWithNewerSignIn();
    await act(async () => {
      held.calls.AcceptInvitation[0].settle();
    });
    await settle(60);
    expect(pendingInvitation.read()).toBe(SECRET_B);
    expect(window.location.pathname).toBe("/invitations/accept");
    await acceptAfterSignInReturn(held);
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("keeps the secret of a newer link when the earlier request fails", async () => {
    const { held } = await startStaleAcceptWithNewerSignIn();
    await act(async () => {
      held.calls.AcceptInvitation[0].settle(
        new ConnectError("down", Code.Unavailable),
      );
    });
    await settle(60);
    expect(pendingInvitation.read()).toBe(SECRET_B);
    await acceptAfterSignInReturn(held);
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("still invalidates the organization queries on a stale success", async () => {
    const client = new QueryClient({
      defaultOptions: {
        queries: { retry: false },
        mutations: { retry: false },
      },
    });
    let invalidations = 0;
    const invalidate = client.invalidateQueries.bind(client);
    client.invalidateQueries = ((...args: Parameters<typeof invalidate>) => {
      invalidations += 1;
      return invalidate(...args);
    }) as typeof client.invalidateQueries;
    const { held } = await startStaleAcceptWithNewerSignIn(client);
    expect(invalidations).toBe(0);
    await act(async () => {
      held.calls.AcceptInvitation[0].settle();
    });
    await settle(60);
    // One invalidation for each of the member and organization services.
    expect(invalidations).toBe(2);
    expect(window.location.pathname).toBe("/invitations/accept");
  });
});

const EARLIER_SECRET = "osi_earlier";

function holdBothAcceptances(
  organization: { organizationId: string } | undefined,
) {
  const mock = createMockTransport();
  const earlierAcceptance = createRouterTransport((router) => {
    router.rpc(MemberService.method.acceptInvitation, () => ({
      organization,
    }));
  });
  return holdingTransport(["AcceptInvitation"], undefined, {
    ...mock,
    unary(method, ...args) {
      const input = args[3] as { invitationSecret?: string };
      if (
        method.name === "AcceptInvitation" &&
        input.invitationSecret === EARLIER_SECRET
      ) {
        return earlierAcceptance.unary(method, ...args);
      }
      return mock.unary(method, ...args);
    },
  });
}

describe("opening another invitation while acceptance is pending", () => {
  test.each(["succeeds", "fails"] as const)(
    "keeps the original request when its link is reopened and acceptance %s",
    async (outcome) => {
      const held = holdBothAcceptances({ organizationId: MOCK_IDS.acme });
      renderConsole(`/invitations/accept#secret=${SECRET_A}`, {
        transport: held.transport,
      });
      const acceptButton = () =>
        screen.getByRole("button", { name: "Accept invitation" });
      const openLink = async (secret: string) => {
        await act(async () => {
          window.history.replaceState(null, "", `#secret=${secret}`);
          window.dispatchEvent(new HashChangeEvent("hashchange"));
        });
      };
      await act(async () => fireEvent.click(acceptButton()));
      await openLink(EARLIER_SECRET);
      expect(acceptButton().hasAttribute("data-pending")).toBe(false);
      await act(async () => fireEvent.click(acceptButton()));
      await openLink(SECRET_A);
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);
      await act(async () => fireEvent.click(acceptButton()));

      const calls = held.calls.AcceptInvitation;
      expect(calls.map(({ input }) => input)).toMatchObject([
        { invitationSecret: SECRET_A },
        { invitationSecret: EARLIER_SECRET },
      ]);
      pendingInvitation.save(SECRET_A);
      await act(async () => calls[1].settle());
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(pendingInvitation.read()).toBe(SECRET_A);
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);

      await act(async () => {
        calls[0].settle(
          outcome === "fails"
            ? new ConnectError("down", Code.Unavailable)
            : undefined,
        );
      });
      expect(pendingInvitation.read()).toBeUndefined();
      if (outcome === "succeeds") {
        expect(window.location.pathname).toBe(
          `/orgs/${MOCK_IDS.contoso}/sandboxes`,
        );
      } else {
        expect(window.location.pathname).toBe("/invitations/accept");
        expect(await screen.findByText(/not available right now/)).toBeTruthy();
        expect(acceptButton().hasAttribute("data-pending")).toBe(false);
      }
    },
  );

  test.each([
    ["succeeds", { organizationId: MOCK_IDS.acme }, undefined],
    ["succeeds without an organization", undefined, undefined],
    ["fails", undefined, new ConnectError("down", Code.Unavailable)],
  ] as const)(
    "accepts the new link while the earlier request later %s",
    async (_, organization, error) => {
      const held = holdBothAcceptances(organization);
      renderConsole(`/invitations/accept#secret=${EARLIER_SECRET}`, {
        transport: held.transport,
      });
      const acceptButton = () =>
        screen.getByRole("button", { name: "Accept invitation" });
      const openCurrentLink = async () => {
        await act(async () => {
          window.history.replaceState(
            null,
            "",
            `#secret=${MOCK_INVITATION_SECRET}`,
          );
          window.dispatchEvent(new HashChangeEvent("hashchange"));
        });
        expect(window.location.hash).toBe("");
      };

      await act(async () => {
        fireEvent.click(acceptButton());
      });
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);

      await openCurrentLink();
      expect(acceptButton().hasAttribute("data-pending")).toBe(false);
      await act(async () => {
        fireEvent.click(acceptButton());
        fireEvent.click(acceptButton());
      });
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);

      pendingInvitation.save(MOCK_INVITATION_SECRET);
      await openCurrentLink();
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);
      await act(async () => {
        fireEvent.click(acceptButton());
      });

      const calls = held.calls.AcceptInvitation;
      expect(
        calls.map(
          ({ input }) =>
            (input as { invitationSecret: string }).invitationSecret,
        ),
      ).toEqual([EARLIER_SECRET, MOCK_INVITATION_SECRET]);

      await act(async () => {
        calls[0].settle(error);
      });
      await settle(60);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(screen.queryByText(/not available right now/)).toBeNull();
      expect(screen.queryByText(/you may have joined/i)).toBeNull();
      expect(acceptButton().hasAttribute("data-pending")).toBe(true);
      expect(pendingInvitation.read()).toBe(MOCK_INVITATION_SECRET);

      await act(async () => {
        calls[1].settle();
      });
      await settle(60);
      expect(window.location.pathname).toBe(
        `/orgs/${MOCK_IDS.contoso}/sandboxes`,
      );
      expect(pendingInvitation.read()).toBeUndefined();
    },
  );
});

test("keeps a newer fragment until hashchange can consume it", async () => {
  const held = holdBothAcceptances({ organizationId: MOCK_IDS.acme });
  const queryClient = new QueryClient();
  const invalidate = rs.spyOn(queryClient, "invalidateQueries");
  renderConsole(`/invitations/accept#secret=${EARLIER_SECRET}`, {
    transport: held.transport,
    queryClient,
  });
  const acceptButton = () =>
    screen.getByRole("button", { name: "Accept invitation" });

  await act(async () => {
    fireEvent.click(acceptButton());
  });
  const calls = held.calls.AcceptInvitation;
  expect(calls.map(({ input }) => input)).toMatchObject([
    { invitationSecret: EARLIER_SECRET },
  ]);

  const newerHash = `#secret=${MOCK_INVITATION_SECRET}`;
  // Happy DOM queues hashchange for replaceState. Deliver it manually
  // after checking the response in the interval before the event.
  const deferHashChange = (event: Event) => event.stopImmediatePropagation();
  window.addEventListener("hashchange", deferHashChange, true);
  try {
    window.history.replaceState(null, "", newerHash);
    pendingInvitation.save(EARLIER_SECRET);
    await act(async () => {
      calls[0].settle();
    });
  } finally {
    window.removeEventListener("hashchange", deferHashChange, true);
  }

  expect(window.location.pathname).toBe("/invitations/accept");
  expect(window.location.hash).toBe(newerHash);
  expect(pendingInvitation.read()).toBe(EARLIER_SECRET);
  expect(invalidate).toHaveBeenCalledTimes(2);
  for (const schema of [MemberService, OrganizationService]) {
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: createConnectQueryKey({ schema, cardinality: undefined }),
    });
  }

  await act(async () => {
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  });
  expect(window.location.hash).toBe("");
  expect(pendingInvitation.read()).toBeUndefined();
  await act(async () => {
    fireEvent.click(acceptButton());
  });
  expect(calls.map(({ input }) => input)).toMatchObject([
    { invitationSecret: EARLIER_SECRET },
    { invitationSecret: MOCK_INVITATION_SECRET },
  ]);
  await act(async () => {
    calls[1].settle();
  });
  expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}/sandboxes`);
});

describe("the current invitation acceptance", () => {
  test("navigates when the unconsumed fragment has the submitted secret", async () => {
    const held = holdingTransport(["AcceptInvitation"]);
    renderConsole(`/invitations/accept#secret=${SECRET_A}`, {
      transport: held.transport,
    });
    pendingInvitation.save(SECRET_A);
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Accept invitation" }),
      );
    });

    // An alternate encoding still identifies the invitation being accepted.
    window.history.replaceState(null, "", `#secret=%20${SECRET_A}%20`);
    await act(async () => {
      held.calls.AcceptInvitation[0].settle();
    });
    expect(held.calls.AcceptInvitation).toHaveLength(1);
    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.contoso}/sandboxes`,
    );
    expect(window.location.hash).toBe("");
    expect(pendingInvitation.read()).toBeUndefined();
  });

  test("invalidates both services on an incomplete success", async () => {
    const client = new QueryClient();
    const invalidate = rs.spyOn(client, "invalidateQueries");
    const transport = createRouterTransport((router) => {
      router.rpc(MemberService.method.acceptInvitation, () => ({
        organization: { organizationId: " " },
      }));
    });
    pendingInvitation.save(SECRET_A);
    renderConsole("/invitations/accept", { transport, queryClient: client });

    fireEvent.click(screen.getByRole("button", { name: "Accept invitation" }));

    expect(
      await screen.findByText("You may have joined the organization."),
    ).toBeTruthy();
    for (const schema of [MemberService, OrganizationService]) {
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: createConnectQueryKey({ schema, cardinality: undefined }),
      });
    }
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.pathname).toBe("/invitations/accept");

    await act(async () => {
      window.history.replaceState(null, "", `#secret=${SECRET_B}`);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(
      screen.queryByText("You may have joined the organization."),
    ).toBeNull();
    expect(
      screen.getByRole("button", { name: "Accept invitation" }),
    ).toBeTruthy();
  });

  test("deletes its stored secret when the request fails", async () => {
    const held = holdingTransport(["AcceptInvitation"]);
    pendingInvitation.save(SECRET_A);
    renderConsole("/invitations/accept", { transport: held.transport });
    await act(async () => {
      fireEvent.click(
        await screen.findByRole("button", { name: "Accept invitation" }),
      );
    });
    expect(pendingInvitation.read()).toBe(SECRET_A);
    await act(async () => {
      held.calls.AcceptInvitation[0].settle(
        new ConnectError("down", Code.Unavailable),
      );
    });
    await settle(60);
    expect(pendingInvitation.read()).toBeUndefined();
    expect(window.location.pathname).toBe("/invitations/accept");
  });
});

describe("leaving the invitation route while acceptance is pending", () => {
  test.each(["Back", "Back and return", "Not now"] as const)(
    "refreshes data without changing the destination after %s",
    async (navigation) => {
      const held = holdingTransport(["AcceptInvitation"]);
      const client = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      const invalidate = rs.spyOn(client, "invalidateQueries");
      renderConsole(`/invitations/accept#secret=${SECRET_A}`, {
        transport: held.transport,
        queryClient: client,
      });
      const button = await screen.findByRole("button", {
        name: "Accept invitation",
      });
      await act(async () => fireEvent.click(button));
      expect(button.hasAttribute("data-pending")).toBe(true);

      const returning = navigation === "Back and return";
      const destination = returning ? "/invitations/accept" : "/";
      const marker = { entry: "destination" };
      const simulatePop = (path: string) => {
        window.history.replaceState(marker, "", path);
        window.dispatchEvent(new PopStateEvent("popstate", { state: marker }));
      };
      await act(async () => {
        if (navigation === "Not now") {
          fireEvent.click(screen.getByRole("link", { name: "Not now" }));
        } else {
          simulatePop("/");
        }
        if (returning) {
          simulatePop(destination);
          pendingInvitation.save(SECRET_B);
        }

        // Keep the old page mounted while its request settles.
        expect(button.isConnected).toBe(true);
        const length = window.history.length;
        held.calls.AcceptInvitation[0].settle();
        await settle();
        expect(invalidate).toHaveBeenCalledTimes(2);
        expect(window.location.pathname).toBe(destination);
        expect(window.history.state).toEqual(
          navigation === "Not now" ? null : marker,
        );
        expect(window.history.length).toBe(length);
      });

      if (returning) {
        expect(pendingInvitation.read()).toBe(SECRET_B);
        const nextButton = screen.getByRole("button", {
          name: "Accept invitation",
        });
        expect(nextButton).not.toBe(button);
        expect(nextButton.hasAttribute("data-pending")).toBe(false);
        await act(async () => fireEvent.click(nextButton));
        expect(held.calls.AcceptInvitation[1].input).toMatchObject({
          invitationSecret: SECRET_B,
        });
        await act(async () =>
          held.calls.AcceptInvitation[1].settle(
            new ConnectError("down", Code.Unavailable),
          ),
        );
      } else {
        expect(pendingInvitation.read()).toBeUndefined();
        expect(
          await screen.findByRole("heading", { name: "Organizations" }),
        ).toBeTruthy();
      }
    },
  );
});
