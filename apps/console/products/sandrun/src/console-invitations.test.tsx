// SPDX-License-Identifier: Apache-2.0
import { isMessage } from "@bufbuild/protobuf";
import {
  describe,
  expect,
  rs,
  test,
  beforeEach,
  afterEach,
} from "@rstest/core";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import {
  Code,
  ConnectError,
  createClient,
  createRouterTransport,
  type Transport,
} from "@connectrpc/connect";
import { createQueryOptions } from "@connectrpc/connect-query";
import { Role } from "@delino/sandrun-protos/v1/common_pb";
import {
  AcceptInvitationResponseSchema,
  type ListInvitationsRequest,
  MemberService,
  type RevokeInvitationRequest,
} from "@delino/sandrun-protos/v1/member_pb";
import { OrganizationService } from "@delino/sandrun-protos/v1/organization_pb";
import { toast } from "delino-ui/toast";
import { MAX_PAGE_SIZE } from "./api.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MOCK_INVITATION_SECRET,
} from "./mock/mock-api.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  renderConsole,
  settle,
  click,
  type,
  gatedTransport,
  storedText,
} from "./test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("invitations", () => {
  function invitationFixture({
    failContinuation = false,
    beforeList,
    revokeError,
  }: {
    failContinuation?: boolean;
    beforeList?: (signal: AbortSignal) => Promise<void> | undefined;
    revokeError?: ConnectError;
  } = {}) {
    // The Members page shows invitations below the roster. These tests page
    // invitations, not members, and the full Acme roster renders 200 rows
    // with a role select each, which took more than 5 seconds on loaded CI
    // runners.
    const mock = createMockTransport({ fillAcmeRoster: false });
    const client = createClient(MemberService, mock);
    const listRequests: ListInvitationsRequest[] = [];
    const revokeRequests: RevokeInvitationRequest[] = [];
    const fixture = createRouterTransport((router) => {
      router.service(MemberService, {
        async listInvitations(req, { signal }) {
          listRequests.push(req);
          await beforeList?.(signal);
          if (failContinuation && req.pageToken !== "") {
            failContinuation = false;
            throw new ConnectError("Continuation failed", Code.Internal);
          }
          const page = await client.listInvitations(req, { signal });
          // The control plane returns a token at the end of every full page.
          if (page.invitations.length === req.pageSize && !page.nextPageToken) {
            page.nextPageToken = String(Number(req.pageToken) + req.pageSize);
          }
          return page;
        },
        revokeInvitation(req, { signal }) {
          revokeRequests.push(req);
          if (revokeError) throw revokeError;
          return client.revokeInvitation(req, { signal });
        },
      });
    });
    const transport: Transport = {
      ...mock,
      unary(method, ...args) {
        const handler =
          method.name === "ListInvitations" ||
          method.name === "RevokeInvitation"
            ? fixture
            : mock;
        return handler.unary(method, ...args);
      },
    };
    return { client, listRequests, revokeRequests, transport };
  }

  test("lists and revokes a later-page invitation and refreshes after writes", async () => {
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture();
    const organizationId = MOCK_IDS.globex;
    const invite = { organizationId, role: Role.MEMBER };
    const seeded = [];
    for (let i = 0; i <= MAX_PAGE_SIZE; i++) {
      seeded.push(await client.createInvitation(invite));
    }
    // The page token is the ID of the last invitation on a full page. Every
    // read has the same 200th invitation at that position.
    const pageCursor = seeded[MAX_PAGE_SIZE - 1].invitation!.invitationId;
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(within(list).getAllByRole("listitem").length).toBe(201);
    expect(
      [...list.querySelectorAll("code")].map((code) => code.textContent),
    ).toEqual(seeded.map(({ invitation }) => `${invitation!.secretPrefix}…`));

    const revoke = within(list).getAllByRole("button", { name: "Revoke" });
    await click(revoke.at(-1)!);
    expect(revokeRequests).toEqual([
      expect.objectContaining({
        organizationId,
        invitationId: seeded.at(-1)!.invitation!.invitationId,
      }),
    ]);
    await waitFor(() =>
      expect(
        within(
          screen.getByRole("list", { name: "Pending invitations" }),
        ).getAllByRole("listitem"),
      ).toHaveLength(200),
    );

    await click(screen.getByRole("button", { name: "Invite someone" }));
    await click(screen.getByRole("button", { name: "Create link" }));
    const dialog = await screen.findByRole("dialog", {
      name: "Your invitation link",
    });
    expect(
      (dialog.querySelector("textarea") as HTMLTextAreaElement | null)?.value,
    ).toContain("/invitations/accept#secret=sri_");
    await click(within(dialog).getByRole("button", { name: "Done" }));
    expect(
      screen.queryByRole("dialog", { name: "Your invitation link" }),
    ).toBeNull();
    expect(within(list).getAllByRole("listitem").length).toBe(201);
    expect(
      listRequests.map(({ organizationId, pageToken, pageSize }) => ({
        organizationId,
        pageToken,
        pageSize,
      })),
    ).toEqual(
      ["", pageCursor, "", pageCursor, "", pageCursor].map((pageToken) => ({
        organizationId,
        pageToken,
        pageSize: MAX_PAGE_SIZE,
      })),
    );
  });

  test("retries the complete list after a continuation error and stops at an empty terminal page", async () => {
    const { client, listRequests, transport } = invitationFixture({
      failContinuation: true,
    });
    const organizationId = MOCK_IDS.acme;
    let lastInvitationId = "";
    for (let i = 0; i < MAX_PAGE_SIZE; i++) {
      const { invitation } = await client.createInvitation({
        organizationId,
        role: Role.MEMBER,
      });
      lastInvitationId = invitation!.invitationId;
    }
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.queryByText("No pending invitations")).toBeNull();
    expect(
      screen.queryByRole("list", { name: "Pending invitations" }),
    ).toBeNull();
    await click(retry);
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    expect(within(list).getAllByRole("listitem").length).toBe(200);
    // A full page returns the last invitation ID, then an empty terminal page.
    expect(listRequests.map(({ pageToken }) => pageToken)).toEqual([
      "",
      lastInvitationId,
      "",
      lastInvitationId,
    ]);
  });

  test("cancels the pending invitation read and refreshes only the exact list after a stale revoke", async () => {
    let holdNextList = false;
    let pendingRead: AbortSignal | undefined;
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture({
        beforeList(signal) {
          if (!holdNextList) return;
          holdNextList = false;
          pendingRead = signal;
          return new Promise<void>((_, reject) => {
            signal.addEventListener("abort", () => reject(signal.reason), {
              once: true,
            });
          });
        },
      });
    const organizationId = MOCK_IDS.globex;
    const { invitation: stale } = await client.createInvitation({
      organizationId,
      role: Role.MEMBER,
    });
    await client.createInvitation({
      organizationId,
      role: Role.ADMIN,
    });
    const queryClient = renderConsole(`/orgs/${organizationId}/members`, {
      transport,
    });
    const method = MemberService.method.listInvitations;
    const input = { organizationId, pageSize: MAX_PAGE_SIZE };
    const { queryKey } = createQueryOptions(method, input, { transport });
    const unrelatedKeys = [
      createQueryOptions(
        method,
        { ...input, organizationId: MOCK_IDS.acme },
        { transport },
      ).queryKey,
      createQueryOptions(method, input, { transport: createMockTransport() })
        .queryKey,
      createQueryOptions(MemberService.method.listMembers, input, { transport })
        .queryKey,
    ];
    for (const key of unrelatedKeys) queryClient.setQueryData(key, {});

    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    const staleRow = within(list)
      .getByText(/^Member invitation/)
      .closest("li")!;
    await client.revokeInvitation({
      organizationId,
      invitationId: stale!.invitationId,
    });
    holdNextList = true;
    void queryClient.refetchQueries({ queryKey, exact: true });
    await waitFor(() => expect(pendingRead).toBeDefined());

    await click(within(staleRow).getByRole("button", { name: "Revoke" }));

    await waitFor(() => expect(list.contains(staleRow)).toBe(false));
    expect(pendingRead?.aborted).toBe(true);
    expect(within(list).getByText(/^Admin invitation/)).toBeTruthy();
    expect(revokeRequests).toEqual([
      expect.objectContaining({
        organizationId,
        invitationId: stale!.invitationId,
      }),
    ]);
    expect(listRequests).toEqual(
      Array.from({ length: 3 }, () =>
        expect.objectContaining({ organizationId, pageToken: "" }),
      ),
    );
    for (const key of unrelatedKeys) {
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });

  test("reports an unavailable revoke without refreshing pending invitations", async () => {
    const { client, listRequests, revokeRequests, transport } =
      invitationFixture({
        revokeError: new ConnectError("Unavailable", Code.Unavailable),
      });
    const organizationId = MOCK_IDS.globex;
    await client.createInvitation({ organizationId, role: Role.MEMBER });
    renderConsole(`/orgs/${organizationId}/members`, { transport });
    const list = await screen.findByRole("list", {
      name: "Pending invitations",
    });
    const notify = rs.spyOn(toast, "error").mockReturnValue("fixture-toast");
    try {
      await click(within(list).getByRole("button", { name: "Revoke" }));
      expect(notify).toHaveBeenCalledExactlyOnceWith(
        "SandRun is not available right now. Try again in a moment.",
      );
      expect(revokeRequests).toHaveLength(1);
      expect(listRequests).toHaveLength(1);
      expect(within(list).getByRole("button", { name: "Revoke" })).toBeTruthy();
    } finally {
      notify.mockRestore();
    }
  });

  function holdInvitationAccept(organizationId?: string | null) {
    const mock = createMockTransport();
    let release = () => {};
    const promise = new Promise<void>((resolve) => {
      release = resolve;
    });
    let finish = () => {};
    const finished = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const requested = rs.fn();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        if (method.name !== MemberService.method.acceptInvitation.name) {
          return mock.unary(method, ...args);
        }
        requested();
        await promise;
        try {
          const response = await mock.unary(method, ...args);
          if (
            organizationId !== undefined &&
            isMessage(response.message, AcceptInvitationResponseSchema)
          ) {
            if (organizationId === null) {
              delete response.message.organization;
            } else if (response.message.organization) {
              response.message.organization.organizationId = organizationId;
            } else {
              throw new Error(
                "The seeded acceptance must return an organization.",
              );
            }
          }
          return response;
        } finally {
          finish();
        }
      },
    };
    return { transport, release, requested, finished };
  }

  test("accepts the secret from the link fragment and removes it from the address", async () => {
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`);
    await settle(20);
    expect(window.location.hash).toBe("");
    await click(
      await screen.findByRole("button", { name: "Join organization" }),
    );
    await settle(80);
    expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
  });

  const invalidInvitationNotice =
    "This item was not found, or you no longer have access to it.";
  const invitationRecoveryNotice = "You may have joined the organization.";

  function invitationInput() {
    return screen.getByLabelText<HTMLInputElement>("Invitation link or secret");
  }

  async function changeInvitationHash(hash: string) {
    await act(async () => {
      window.history.replaceState(null, "", hash);
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
  }

  test.each([
    { response: "an omitted organization", organizationId: null },
    { response: "an empty organization ID", organizationId: "" },
    { response: "a whitespace-only organization ID", organizationId: "   " },
  ])(
    "offers the organization list after an acceptance with $response",
    async ({ organizationId }) => {
      const { transport, release, requested } =
        holdInvitationAccept(organizationId);
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      await click(screen.getByRole("button", { name: "Join organization" }));
      await act(async () => release());

      expect(
        (await within(screen.getByRole("main")).findByRole("alert"))
          .textContent,
      ).toBe(invitationRecoveryNotice);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(window.location.hash).toBe("");
      expect(screen.queryByLabelText("Invitation link or secret")).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Join organization" }),
      ).toBeNull();
      expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
      expect(requested).toHaveBeenCalledTimes(1);

      await click(
        screen.getByRole("link", { name: "Go to your organizations" }),
      );
      expect(window.location.pathname).toBe("/");
      expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
    },
  );

  test("offers a refreshed organization list after a failed acceptance that joined", async () => {
    const mock = createMockTransport();
    const transport: Transport = {
      ...mock,
      async unary(method, ...args) {
        const response = await mock.unary(method, ...args);
        if (method.name === MemberService.method.acceptInvitation.name) {
          // The server joined the caller and the reply was lost.
          throw new ConnectError("Reply lost", Code.Internal);
        }
        return response;
      },
    };
    renderConsole("/", { transport, staleTime: Infinity });
    await screen.findByRole("list", { name: "Your organizations" });
    expect(screen.queryByRole("link", { name: /Contoso/ })).toBeNull();
    await act(async () => {
      window.history.pushState(null, "", "/invitations/accept");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await type(invitationInput(), MOCK_INVITATION_SECRET);
    await click(screen.getByRole("button", { name: "Join organization" }));

    expect(
      await screen.findByText("Something went wrong. Try again."),
    ).toBeTruthy();
    expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
    expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
    await click(screen.getByRole("link", { name: "Go to your organizations" }));
    expect(window.location.pathname).toBe("/");
    expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
  });

  test("restores the form when a replacement link opens after recovery", async () => {
    const { transport, release, requested } = holdInvitationAccept(null);
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
      transport,
    });
    await click(screen.getByRole("button", { name: "Join organization" }));
    await act(async () => release());
    await screen.findByText(invitationRecoveryNotice);

    await changeInvitationHash("#source=fixture");
    expect(screen.getByText(invitationRecoveryNotice)).toBeTruthy();
    await changeInvitationHash("#secret=sri_follow_up_invitation");

    expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
    expect(invitationInput().value).toBe("sri_follow_up_invitation");
    expect(window.location.hash).toBe("");
    expect(
      screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      }).disabled,
    ).toBe(false);
    expect(requested).toHaveBeenCalledTimes(1);
  });

  test.each([
    { order: "after", response: "complete" },
    { order: "after", response: "incomplete" },
    { order: "after", response: "rejected" },
    { order: "before", response: "complete" },
    { order: "before", response: "incomplete" },
    { order: "before", response: "rejected" },
  ] as const)(
    "keeps one request and its result when the same link reopens and the $response response arrives $order the hash change",
    async ({ order, response }) => {
      const mock = createMockTransport();
      const requested = rs.fn();
      let settle = (_error?: ConnectError) => {};
      const transport: Transport = {
        ...mock,
        async unary(method, ...args) {
          if (method.name !== MemberService.method.acceptInvitation.name) {
            return mock.unary(method, ...args);
          }
          requested(args[3]);
          const error = await new Promise<ConnectError | undefined>(
            (resolve) => {
              settle = resolve;
            },
          );
          if (error) throw error;
          const result = await mock.unary(method, ...args);
          if (
            response === "incomplete" &&
            isMessage(result.message, AcceptInvitationResponseSchema)
          ) {
            delete result.message.organization;
          }
          return result;
        },
      };
      renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
        transport,
        staleTime: Infinity,
      });
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);

      const fragment = `#secret=${MOCK_INVITATION_SECRET}`;
      const release = () =>
        act(async () =>
          settle(
            response === "rejected"
              ? new ConnectError("Request failed", Code.FailedPrecondition)
              : undefined,
          ),
        );
      if (order === "after") {
        await changeInvitationHash(fragment);
        expect(window.location.hash).toBe("");
        expect(join.disabled).toBe(true);
        await release();
      } else {
        // The response lands while the reopened fragment is still in the
        // address, before the hashchange listener has run.
        window.history.replaceState(null, "", fragment);
        await release();
      }

      expect(requested).toHaveBeenCalledTimes(1);
      if (response === "rejected") {
        expect(await screen.findByText("Request failed")).toBeTruthy();
        expect(join.disabled).toBe(false);
      } else if (response === "incomplete") {
        expect(await screen.findByText(invitationRecoveryNotice)).toBeTruthy();
      } else {
        await waitFor(() =>
          expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`),
        );
      }
    },
  );

  test("consumes a replacement link in place and submits only its secret", async () => {
    const path = "/invitations/accept?source=fixture";
    const firstSecret = "sri_fixture_a";
    const mock = createMockTransport();
    const requested = rs.fn();
    renderConsole(`${path}#secret=${firstSecret}`, {
      transport: {
        ...mock,
        unary(method, ...args) {
          if (method.name === MemberService.method.acceptInvitation.name) {
            requested(args[3]);
          }
          return mock.unary(method, ...args);
        },
      },
    });
    const input = invitationInput();
    expect(input.value).toBe(firstSecret);
    expect(window.location.hash).toBe("");

    await changeInvitationHash(`#secret=${MOCK_INVITATION_SECRET}`);

    expect(invitationInput()).toBe(input);
    expect(input.value).toBe(MOCK_INVITATION_SECRET);
    expect(window.location.pathname + window.location.search).toBe(path);
    expect(window.location.hash).toBe("");
    expect(requested).not.toHaveBeenCalled();
    expect(storedText()).not.toContain(firstSecret);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);

    await click(screen.getByRole("button", { name: "Join organization" }));

    await waitFor(() =>
      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.contoso}`),
    );
    expect(requested).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ invitationSecret: MOCK_INVITATION_SECRET }),
    );
    expect(storedText()).not.toContain(firstSecret);
    expect(storedText()).not.toContain(MOCK_INVITATION_SECRET);
  });

  test("clears input and request errors and preserves the field for a fragment without a secret", async () => {
    const queryClient = renderConsole("/invitations/accept");
    const join = screen.getByRole("button", { name: "Join organization" });
    await click(join);
    expect(
      screen.getByText("Paste the invitation link or the secret."),
    ).toBeTruthy();

    await changeInvitationHash("#secret=sri_fixture_a");
    expect(
      screen.queryByText("Paste the invitation link or the secret."),
    ).toBeNull();
    await click(join);
    expect(await screen.findByText(invalidInvitationNotice)).toBeTruthy();
    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

    await changeInvitationHash(`#secret=${MOCK_INVITATION_SECRET}`);
    expect(screen.queryByText(invalidInvitationNotice)).toBeNull();
    await changeInvitationHash("#source=fixture");
    expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
  });

  test.each([
    { replacement: "link", result: "success", response: "complete" },
    { replacement: "link", result: "success", response: "incomplete" },
    { replacement: "link", result: "error", response: "rejected" },
    { replacement: "edit", result: "success", response: "complete" },
    { replacement: "edit", result: "success", response: "incomplete" },
    { replacement: "edit", result: "error", response: "rejected" },
  ] as const)(
    "keeps a replacement $replacement active after a late $response accept",
    async ({ replacement, result, response }) => {
      const { transport, release, requested, finished } = holdInvitationAccept(
        response === "incomplete" ? null : undefined,
      );
      const queryClient = renderConsole("/", {
        transport,
        staleTime: Infinity,
      });
      expect(
        await screen.findByRole("link", { name: /Acme Robotics/ }),
      ).toBeTruthy();
      expect(screen.queryByRole("link", { name: /Contoso/ })).toBeNull();
      const firstSecret =
        result === "success" ? MOCK_INVITATION_SECRET : "sri_fixture_a";
      await act(async () => {
        window.history.pushState(
          null,
          "",
          `/invitations/accept#secret=${firstSecret}`,
        );
        window.dispatchEvent(new PopStateEvent("popstate"));
      });

      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);
      const replacementSecret = "sri_follow_up_invitation";
      if (replacement === "link") {
        await changeInvitationHash(`#secret=${replacementSecret}`);
      } else {
        await type(invitationInput(), replacementSecret);
      }

      await waitFor(() => expect(join.disabled).toBe(false));
      expect(requested).toHaveBeenCalledTimes(1);
      await act(async () => {
        release();
        await finished;
      });
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(invitationInput().value).toBe(replacementSecret);
      expect(join.disabled).toBe(false);
      expect(screen.queryByText(invalidInvitationNotice)).toBeNull();
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();

      if (result === "success") {
        await click(screen.getByRole("link", { name: "SandRun" }));
        expect(
          await screen.findByRole("link", { name: /Contoso/ }),
        ).toBeTruthy();
      }
    },
  );

  test.each(["old", "current"] as const)(
    "keeps each invitation pending when the %s request settles first",
    async (firstResult) => {
      const { transport, calls } = gatedTransport("AcceptInvitation");
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(join);
      expect(join.disabled).toBe(true);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);

      const secondSecret = "sri_second_fixture";
      await changeInvitationHash(`#secret=${secondSecret}`);
      expect(join.disabled).toBe(false);
      await type(invitationInput(), `  ${MOCK_INVITATION_SECRET}  `);
      expect(join.disabled).toBe(true);
      await act(async () => fireEvent.submit(join.form!));
      expect(calls).toHaveLength(1);
      await changeInvitationHash(`#secret=${secondSecret}`);
      await click(join);
      expect(calls.map(({ input }) => input)).toEqual([
        expect.objectContaining({ invitationSecret: MOCK_INVITATION_SECRET }),
        expect.objectContaining({ invitationSecret: secondSecret }),
      ]);

      const settleOld = () => act(async () => calls[0].settle());
      const settleCurrent = () =>
        act(async () =>
          calls[1].settle(
            new ConnectError("B failed", Code.FailedPrecondition),
          ),
        );
      if (firstResult === "old") {
        await settleOld();
        expect(join.disabled).toBe(true);
        await settleCurrent();
      } else {
        await settleCurrent();
        expect(screen.getByText("B failed")).toBeTruthy();
        await settleOld();
      }
      expect(await screen.findByText("B failed")).toBeTruthy();
      expect(join.disabled).toBe(false);
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      await click(screen.getByRole("link", { name: "SandRun" }));
      expect(await screen.findByRole("link", { name: /Contoso/ })).toBeTruthy();
    },
  );

  test.each([
    { outcome: "success", error: undefined },
    {
      outcome: "failure",
      error: new ConnectError("Earlier acceptance failed", Code.NotFound),
    },
  ])(
    "mounts a fresh invitation form for a batched return when the earlier acceptance settles with $outcome",
    async ({ error }) => {
      const { transport, calls } = gatedTransport("AcceptInvitation");
      const queryClient = renderConsole(
        `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        { transport, staleTime: Infinity },
      );
      // An inactive cached list is marked invalid by the success refresh.
      const organizations = createQueryOptions(
        OrganizationService.method.listOrganizations,
        { pageSize: MAX_PAGE_SIZE },
        { transport },
      );
      await queryClient.fetchQuery(organizations);
      const earlierJoin = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      await click(earlierJoin);
      expect(calls).toHaveLength(1);
      expect(earlierJoin.disabled).toBe(true);

      // Leave and return in one React update so that the route never renders
      // as another page. The returned link carries the same secret.
      await act(async () => {
        window.history.pushState(null, "", "/");
        window.dispatchEvent(new PopStateEvent("popstate"));
        window.history.pushState(
          null,
          "",
          `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
        );
        window.dispatchEvent(new PopStateEvent("popstate"));
      });

      // A fresh mount has none of the earlier visit's pending state. Its
      // hashchange effect consumes the returned fragment on mount.
      const join = screen.getByRole<HTMLButtonElement>("button", {
        name: "Join organization",
      });
      expect(join).not.toBe(earlierJoin);
      expect(join.disabled).toBe(false);
      expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
      expect(window.location.hash).toBe("");

      expect(
        queryClient.getQueryState(organizations.queryKey)?.isInvalidated,
      ).toBe(false);
      await act(async () => calls[0].settle(error));

      // The earlier acceptance neither navigates nor changes the new form.
      expect(window.location.pathname).toBe("/invitations/accept");
      expect(join.disabled).toBe(false);
      expect(invitationInput().value).toBe(MOCK_INVITATION_SECRET);
      expect(screen.queryByText("Earlier acceptance failed")).toBeNull();
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
      expect(calls).toHaveLength(1);
      expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
      // A successful acceptance still refreshes the organization list.
      expect(
        queryClient.getQueryState(organizations.queryKey)?.isInvalidated,
      ).toBe(error === undefined);
    },
  );

  test("removes the invitation hash listener when the route unmounts", async () => {
    const addListener = rs.spyOn(window, "addEventListener");
    const removeListener = rs.spyOn(window, "removeEventListener");
    try {
      renderConsole("/invitations/accept#secret=sri_fixture_a");
      const listener = addListener.mock.calls.find(
        ([event]) => event === "hashchange",
      )?.[1];
      expect(listener).toBeDefined();
      await click(screen.getByRole("link", { name: "SandRun" }));
      expect(removeListener).toHaveBeenCalledWith("hashchange", listener);
    } finally {
      addListener.mockRestore();
      removeListener.mockRestore();
    }
  });

  test("restarts the first organization page after accepting an invitation", async () => {
    const { transport, calls } = gatedTransport("AcceptInvitation");
    const listRequested = rs.fn();
    let releaseFirstPage = () => {};
    const firstPage = new Promise<void>((resolve) => {
      releaseFirstPage = resolve;
    });
    renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
      transport: {
        ...transport,
        async unary(method, ...args) {
          const response = await transport.unary(method, ...args);
          if (
            method.name === OrganizationService.method.listOrganizations.name
          ) {
            listRequested(args[3]);
            if (listRequested.mock.calls.length === 1) {
              // Hold the response after the mock has captured the old list.
              await firstPage;
            }
          }
          return response;
        },
      },
      staleTime: 10_000,
    });

    await click(screen.getByRole("button", { name: "Join organization" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    await click(screen.getByRole("link", { name: "SandRun" }));
    await waitFor(() => expect(listRequested).toHaveBeenCalledTimes(1));

    try {
      await act(async () => calls[0].settle());
      await screen.findByRole("link", { name: /Contoso/ });
      expect(listRequested.mock.calls).toEqual([
        [expect.objectContaining({ pageToken: "" })],
        [expect.objectContaining({ pageToken: "" })],
      ]);
    } finally {
      await act(async () => releaseFirstPage());
    }

    expect(screen.getByRole("link", { name: /Contoso/ })).toBeTruthy();
    expect(window.location.pathname).toBe("/");
  });

  test("does not refresh organizations after a late invitation failure", async () => {
    const { transport, calls } = gatedTransport("AcceptInvitation");
    const listRequested = rs.fn();
    const queryClient = renderConsole(
      `/invitations/accept#secret=${MOCK_INVITATION_SECRET}`,
      {
        transport: {
          ...transport,
          unary(method, ...args) {
            if (
              method.name === OrganizationService.method.listOrganizations.name
            ) {
              listRequested();
            }
            return transport.unary(method, ...args);
          },
        },
      },
    );

    await click(screen.getByRole("button", { name: "Join organization" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    await click(screen.getByRole("link", { name: "SandRun" }));
    await screen.findByRole("link", { name: /Acme Robotics/ });

    const failure = new ConnectError("Invitation failed", Code.NotFound);
    await act(async () => calls[0].settle(failure));

    expect(queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(listRequested).toHaveBeenCalledTimes(1);
    expect(window.location.pathname).toBe("/");
  });

  test.each([
    { departure: "the SandRun link", response: "complete" },
    { departure: "the SandRun link", response: "incomplete" },
    { departure: "browser Back", response: "complete" },
    { departure: "browser Back", response: "incomplete" },
  ] as const)(
    "refreshes organizations after leaving via $departure before a $response response",
    async ({ departure, response }) => {
      const { transport, release, requested } = holdInvitationAccept(
        response === "incomplete" ? null : undefined,
      );
      renderConsole(`/invitations/accept#secret=${MOCK_INVITATION_SECRET}`, {
        transport,
      });
      await click(screen.getByRole("button", { name: "Join organization" }));
      expect(requested).toHaveBeenCalledTimes(1);

      if (departure === "the SandRun link") {
        await click(screen.getByRole("link", { name: "SandRun" }));
        await click(await screen.findByRole("link", { name: /Acme Robotics/ }));
      } else {
        await act(async () => {
          window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}`);
          window.dispatchEvent(new PopStateEvent("popstate"));
        });
      }
      const switcher = await screen.findByRole("combobox", {
        name: "Organization",
      });
      await click(switcher);
      expect(screen.queryByRole("option", { name: /Contoso/ })).toBeNull();

      await act(async () => release());

      expect(window.location.pathname).toBe(`/orgs/${MOCK_IDS.acme}`);
      expect(screen.queryByText(invitationRecoveryNotice)).toBeNull();
      expect(
        await screen.findByRole("option", { name: /Contoso/ }),
      ).toBeTruthy();
    },
  );

  test("asks a signed-out user to sign in and open the link again", async () => {
    renderConsole("/invitations/accept", { signedIn: false });
    expect(
      await screen.findByText("Sign in, then open the invitation link again."),
    ).toBeTruthy();
  });
});
