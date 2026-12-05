// SPDX-License-Identifier: Apache-2.0
import { timestampFromDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import {
  BillingAccountRole,
  BillingAccountService,
  InvitationState,
} from "@delino/accounts-protos/v1/billing_account_pb";
import { CreditService } from "@delino/accounts-protos/v1/credit_pb";
import {
  ACCOUNT_ID,
  addBillingAccounts,
  addInvitations,
  createFakeApi,
  INVITATION_TOKEN,
  OTHER_OUTSIDER,
  OTHER_OUTSIDER_EMAIL,
  OUTSIDER,
  OUTSIDER_EMAIL,
  OWNER,
  VIEWER,
} from "./testing/fake-api.ts";

const rejection = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the call did not fail");
};

const OTHER_TOKEN = "bai_other-token";
const accountRequest = { billingAccountId: ACCOUNT_ID };

describe("fake ListInvitations", () => {
  test("paginates pending invitations by descending creation time and ID", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    const original = account.invitations[0];
    addInvitations(account, 2);
    account.invitations.push(
      {
        ...original,
        invitationId: "0193a1b2-0000-7000-8000-000000000000",
        email: "newest@example.com",
        createTime: timestampFromDate(new Date("2026-11-02T00:00:00Z")),
      },
      {
        ...original,
        invitationId: "0193a1b2-0000-7000-8000-0000000000a2",
        email: "revoked@example.com",
        state: InvitationState.REVOKED,
        createTime: timestampFromDate(new Date("2026-11-03T00:00:00Z")),
      },
    );
    const storedOrder = account.invitations.map(
      ({ invitationId }) => invitationId,
    );
    const expectedEmails = [
      "newest@example.com",
      "invitee-0002@example.com",
      "invitee-0001@example.com",
      "pending@example.com",
    ];
    let pageToken = "";
    for (const [index, email] of expectedEmails.entries()) {
      const page = await client.listInvitations({
        ...accountRequest,
        pageSize: 1,
        pageToken,
      });
      expect(page.invitations.map((invitation) => invitation.email)).toEqual([
        email,
      ]);
      pageToken = page.nextPageToken;
      // The token is opaque, so check only whether the traversal continues.
      expect(pageToken === "").toBe(index === expectedEmails.length - 1);
    }
    expect(account.invitations.map(({ invitationId }) => invitationId)).toEqual(
      storedOrder,
    );
  });

  test("orders timestamps within the same second before comparing invitation IDs", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    const original = account.invitations[0];
    account.invitations.push({
      ...original,
      invitationId: "0193a1b2-0000-7000-8000-000000000000",
      email: "later@example.com",
      createTime: { ...original.createTime!, nanos: 1 },
    });

    const page = await client.listInvitations(accountRequest);

    expect(page.invitations.map((invitation) => invitation.email)).toEqual([
      "later@example.com",
      "pending@example.com",
    ]);
  });
});

describe("fake ListInvitations cursors", () => {
  /** Seeds the original invitation plus `count - 1` more at one shared time. */
  function seedTied(count: number) {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    addInvitations(account, count - 1);
    // Listing order is descending ID at the shared time: invitee-0002,
    // invitee-0001, then the original invitation.
    return { api, client, account };
  }
  const emails = (page: { invitations: { email: string }[] }) =>
    page.invitations.map((invitation) => invitation.email);

  test("continues after the unchanged list, with equal times ordered by descending ID", async () => {
    const { client } = seedTied(4);
    const seen: string[] = [];
    let pageToken = "";
    let pages = 0;
    do {
      const page = await client.listInvitations({
        ...accountRequest,
        pageSize: 1,
        pageToken,
      });
      seen.push(...emails(page));
      pageToken = page.nextPageToken;
      pages++;
    } while (pageToken !== "");
    expect(pages).toBe(4);
    expect(seen).toEqual([
      "invitee-0003@example.com",
      "invitee-0002@example.com",
      "invitee-0001@example.com",
      "pending@example.com",
    ]);
  });

  test("does not repeat the returned row when a newer invitation is inserted", async () => {
    const { client, account } = seedTied(3);
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    expect(emails(first)).toEqual(["invitee-0002@example.com"]);
    account.invitations.push({
      ...account.invitations[0],
      invitationId: "0193a1b2-0000-7000-8000-0000000000ff",
      email: "newer@example.com",
      createTime: timestampFromDate(new Date("2026-11-02T00:00:00Z")),
    });
    const second = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(emails(second)).toEqual(["invitee-0001@example.com"]);
  });

  test("does not skip the next row when the returned invitation is revoked", async () => {
    const { client, account } = seedTied(3);
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    expect(emails(first)).toEqual(["invitee-0002@example.com"]);
    await client.revokeInvitation({
      ...accountRequest,
      invitationId: first.invitations[0].invitationId,
    });
    expect(
      account.invitations.find(
        (invitation) =>
          invitation.invitationId === first.invitations[0].invitationId,
      )?.state,
    ).toBe(InvitationState.REVOKED);
    const second = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(emails(second)).toEqual(["invitee-0001@example.com"]);
  });

  test("decides eligibility again for each request", async () => {
    const { client, account } = seedTied(3);
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    // Revoke the row that the next page would return first.
    await client.revokeInvitation({
      ...accountRequest,
      invitationId: account.invitations.find(
        (invitation) => invitation.email === "invitee-0001@example.com",
      )!.invitationId,
    });
    const second = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(emails(second)).toEqual(["pending@example.com"]);
    expect(second.nextPageToken).toBe("");
  });

  test("continues at the next row with a new page size", async () => {
    const { client } = seedTied(4);
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    const rest = await client.listInvitations({
      ...accountRequest,
      pageSize: 2,
      pageToken: first.nextPageToken,
    });
    expect(emails(rest)).toEqual([
      "invitee-0002@example.com",
      "invitee-0001@example.com",
    ]);
    expect(rest.nextPageToken).not.toBe("");
    const last = await client.listInvitations({
      ...accountRequest,
      pageSize: 50,
      pageToken: rest.nextPageToken,
    });
    expect(emails(last)).toEqual(["pending@example.com"]);
    expect(last.nextPageToken).toBe("");
  });

  test("keeps nanosecond precision in the cursor", async () => {
    const { client, account } = seedTied(1);
    const original = account.invitations[0];
    const base = original.createTime!;
    account.invitations.push(
      {
        ...original,
        invitationId: "0193a1b2-0000-7000-8000-0000000000b1",
        email: "nanos-2@example.com",
        createTime: { ...base, nanos: 2 },
      },
      {
        ...original,
        invitationId: "0193a1b2-0000-7000-8000-0000000000b2",
        email: "nanos-1@example.com",
        createTime: { ...base, nanos: 1 },
      },
    );
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    const second = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    const third = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: second.nextPageToken,
    });
    expect([emails(first), emails(second), emails(third)]).toEqual([
      ["nanos-2@example.com"],
      ["nanos-1@example.com"],
      ["pending@example.com"],
    ]);
    expect(third.nextPageToken).toBe("");
  });

  test("rejects a token of another RPC or billing account", async () => {
    const { api, client } = seedTied(3);
    addBillingAccounts(api, 1);
    const other = [...api.accounts.values()].find(
      (account) => account.name === "Account 0001",
    )!;
    addInvitations(other, 3);
    const credit = createClient(CreditService, api.transport);
    const { nextPageToken: invitationToken } = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    const { nextPageToken: ledgerToken } = await credit.listLedgerEntries({
      ...accountRequest,
      pageSize: 1,
    });
    expect(invitationToken).not.toBe("");
    expect(ledgerToken).not.toBe("");

    const errors = await Promise.all([
      rejection(
        client.listInvitations({
          billingAccountId: other.id,
          pageSize: 1,
          pageToken: invitationToken,
        }),
      ),
      rejection(
        client.listInvitations({
          ...accountRequest,
          pageSize: 1,
          pageToken: ledgerToken,
        }),
      ),
      rejection(
        credit.listLedgerEntries({
          ...accountRequest,
          pageSize: 1,
          pageToken: invitationToken,
        }),
      ),
    ]);
    for (const error of errors) {
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.rawMessage).toBe("invalid page token");
    }
  });

  test.each([
    ["not base64url", "not a token!"],
    ["an offset token", "p1"],
    ["base64url of text that is not JSON", "bm90IGpzb24"],
    ["base64url of a JSON array", "W10"],
    ["base64url of an empty object", "e30"],
  ])("rejects a malformed token: %s", async (_name, pageToken) => {
    const { client } = seedTied(2);
    const error = await rejection(
      client.listInvitations({ ...accountRequest, pageSize: 1, pageToken }),
    );
    expect(error.code).toBe(Code.InvalidArgument);
    expect(error.rawMessage).toBe("invalid page token");
  });

  test("keeps the permission check ahead of the token and ends with an empty token", async () => {
    const { api, client } = seedTied(2);
    const first = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
    });
    const last = await client.listInvitations({
      ...accountRequest,
      pageSize: 1,
      pageToken: first.nextPageToken,
    });
    expect(emails(last)).toEqual(["pending@example.com"]);
    expect(last.nextPageToken).toBe("");

    api.userId = VIEWER;
    const denied = await rejection(
      client.listInvitations({
        ...accountRequest,
        pageSize: 1,
        pageToken: first.nextPageToken,
      }),
    );
    expect(denied.code).toBe(Code.PermissionDenied);
  });
});

describe("fake invitation expiry", () => {
  const seedExpiryMs = Date.parse("2026-11-08T00:00:00Z");

  for (const [boundary, offsetMs] of [
    ["immediately before expiry", -1],
    ["at expiry", 0],
    ["immediately after expiry", 1],
  ] as const) {
    for (const action of ["accept", "revoke"] as const) {
      test(`lists and handles ${action} ${boundary}`, async () => {
        const api = createFakeApi({
          invitationNowMs: () => seedExpiryMs + offsetMs,
        });
        const client = createClient(BillingAccountService, api.transport);
        const account = api.accounts.get(ACCOUNT_ID)!;
        const [invitation] = account.invitations;
        const membersBefore = [...account.members];

        const { invitations } = await client.listInvitations(accountRequest);
        expect(invitations.map((row) => row.invitationId)).toEqual(
          offsetMs < 0 ? [invitation.invitationId] : [],
        );

        if (action === "accept") api.userId = OUTSIDER;
        const mutation =
          action === "accept"
            ? client.acceptInvitation({ invitationToken: INVITATION_TOKEN })
            : client.revokeInvitation({
                ...accountRequest,
                invitationId: invitation.invitationId,
              });

        if (offsetMs >= 0) {
          expect((await rejection(mutation)).code).toBe(
            Code.FailedPrecondition,
          );
          expect(invitation.state).toBe(InvitationState.PENDING);
          expect(account.members).toEqual(membersBefore);
        } else {
          await mutation;
          expect(invitation.state).toBe(
            action === "accept"
              ? InvitationState.ACCEPTED
              : InvitationState.REVOKED,
          );
          expect(account.members).toEqual(
            action === "accept"
              ? [
                  ...membersBefore,
                  expect.objectContaining({
                    userId: OUTSIDER,
                    role: BillingAccountRole.VIEWER,
                  }),
                ]
              : membersBefore,
          );
        }
      });
    }
  }

  test("gives new invitations seven days from the fixture clock", async () => {
    const createdAt = Date.parse("2026-12-01T12:34:56.789Z");
    const expiresAt = Date.parse("2026-12-08T12:34:56.789Z");
    let nowMs = createdAt;
    const api = createFakeApi({ invitationNowMs: () => nowMs });
    const client = createClient(BillingAccountService, api.transport);
    const { invitation } = await client.createInvitation({
      ...accountRequest,
      email: "invitee@example.com",
      role: BillingAccountRole.VIEWER,
    });
    const tokenId = api.addInvitationToken(
      OTHER_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );

    nowMs = expiresAt - 1;
    const { invitations } = await client.listInvitations(accountRequest);
    expect(invitations).toHaveLength(2);
    expect(invitations.map((row) => row.invitationId)).toEqual(
      expect.arrayContaining([invitation?.invitationId, tokenId]),
    );
    for (const row of invitations) {
      expect(row.createTime).toEqual(timestampFromMs(createdAt));
      expect(row.expireTime).toEqual(timestampFromMs(expiresAt));
    }

    nowMs = expiresAt;
    expect((await client.listInvitations(accountRequest)).invitations).toEqual(
      [],
    );
  });
});

describe("fake CreateInvitation duplicates", () => {
  const setup = (nowMs: { value: number }) => {
    const api = createFakeApi({ invitationNowMs: () => nowMs.value });
    const client = createClient(BillingAccountService, api.transport);
    return { api, client, account: api.accounts.get(ACCOUNT_ID)! };
  };
  const send = (
    client: ReturnType<typeof setup>["client"],
    email: string,
    billingAccountId = ACCOUNT_ID,
  ) =>
    client.createInvitation({
      billingAccountId,
      email,
      role: BillingAccountRole.VIEWER,
    });

  test("rejects an ASCII case-equivalent pending address without a new row", async () => {
    const { client, account } = setup({
      value: Date.parse("2026-11-01T00:00:00Z"),
    });
    const first = await send(client, "one@example.test");
    const rowsBefore = account.invitations.length;
    for (const email of ["ONE@example.test", "one@example.test"]) {
      const error = await rejection(send(client, email));
      expect(error.code).toBe(Code.AlreadyExists);
    }
    expect(account.invitations).toHaveLength(rowsBefore);
    const { invitations } = await client.listInvitations(accountRequest);
    expect(
      invitations.filter(
        ({ email }) => email.toLowerCase() === "one@example.test",
      ),
    ).toHaveLength(1);
    expect(
      invitations.find(({ email }) => email === "one@example.test")
        ?.invitationId,
    ).toBe(first.invitation?.invitationId);
  });

  test("does not fold non-ASCII case differences", async () => {
    const { client } = setup({ value: Date.parse("2026-11-01T00:00:00Z") });
    await send(client, "é@example.test");
    await send(client, "É@example.test");
    const { invitations } = await client.listInvitations(accountRequest);
    expect(invitations.map(({ email }) => email)).toEqual(
      expect.arrayContaining(["é@example.test", "É@example.test"]),
    );
  });

  test("accepts the address again after expiry", async () => {
    const clock = { value: Date.parse("2026-11-01T00:00:00Z") };
    const { client } = setup(clock);
    await send(client, "one@example.test");
    clock.value += 7 * 24 * 60 * 60 * 1000;
    const again = await send(client, "ONE@example.test");
    expect(again.invitation?.email).toBe("ONE@example.test");
  });

  test("accepts the address again after revocation", async () => {
    const { client } = setup({ value: Date.parse("2026-11-01T00:00:00Z") });
    const first = await send(client, "one@example.test");
    await client.revokeInvitation({
      ...accountRequest,
      invitationId: first.invitation!.invitationId,
    });
    const again = await send(client, "one@example.test");
    expect(again.invitation?.invitationId).not.toBe(
      first.invitation?.invitationId,
    );
  });

  test("accepts the address in another account", async () => {
    const { api, client } = setup({
      value: Date.parse("2026-11-01T00:00:00Z"),
    });
    await send(client, "one@example.test");
    addBillingAccounts(api, 1);
    const [otherId] = [...api.accounts.keys()].filter(
      (id) => id !== ACCOUNT_ID,
    );
    const other = await send(client, "one@example.test", otherId);
    expect(other.invitation?.billingAccountId).toBe(otherId);
  });
});

describe("fake AcceptInvitation", () => {
  test("rejects a known token of a deleted account and keeps the token", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    // The fake refuses to delete an account that still links organizations.
    account.linked = [];
    api.userId = OWNER;
    await client.deleteBillingAccount(accountRequest);
    const membersBefore = account.members.map((m) => ({ ...m }));

    api.userId = OUTSIDER;
    for (let attempt = 0; attempt < 2; attempt++) {
      const error = await rejection(
        client.acceptInvitation({ invitationToken: INVITATION_TOKEN }),
      );
      expect(error.code).toBe(Code.FailedPrecondition);
      expect(error.rawMessage).toBe("the billing account was deleted");
    }
    expect(account.members).toEqual(membersBefore);
  });

  test("accepts once and rejects replay by either identity", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    const original = account.invitations[0];
    const membersBefore = account.members.map((member) => ({ ...member }));
    const otherId = api.addInvitationToken(
      OTHER_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );
    api.userId = OUTSIDER;

    const accepted = await client.acceptInvitation({
      invitationToken: INVITATION_TOKEN,
    });

    expect(accepted.member?.userId).toBe(OUTSIDER);
    expect(accepted.member?.role).toBe(BillingAccountRole.VIEWER);
    expect(original.state).toBe(InvitationState.ACCEPTED);
    expect(account.members).toEqual([
      ...membersBefore,
      expect.objectContaining({
        userId: OUTSIDER,
        role: BillingAccountRole.VIEWER,
      }),
    ]);
    const membersAfter = account.members.map((member) => ({ ...member }));

    api.userId = OWNER;
    const pending = await client.listInvitations(accountRequest);
    expect(
      pending.invitations.map((invitation) => invitation.invitationId),
    ).toEqual([otherId]);
    const revokeAccepted = await rejection(
      client.revokeInvitation({
        ...accountRequest,
        invitationId: original.invitationId,
      }),
    );
    expect(revokeAccepted.code).toBe(Code.FailedPrecondition);

    for (const userId of [OUTSIDER, OTHER_OUTSIDER]) {
      api.userId = userId;
      const error = await rejection(
        client.acceptInvitation({ invitationToken: INVITATION_TOKEN }),
      );
      expect(error.code).toBe(Code.FailedPrecondition);
      expect(account.members).toEqual(membersAfter);
    }

    api.userId = OUTSIDER;
    const error = await rejection(
      client.acceptInvitation({ invitationToken: OTHER_TOKEN }),
    );
    expect(error.code).toBe(Code.AlreadyExists);
    expect(account.members).toEqual(membersAfter);
    api.userId = OWNER;
    expect(await client.listInvitations(accountRequest)).toEqual(pending);
  });

  test("revokes a pending invitation and rejects reuse of its row and token", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    const membersBefore = account.members.map((member) => ({ ...member }));
    const initial = await client.listInvitations(accountRequest);
    expect(initial.invitations).toHaveLength(1);
    const request = {
      ...accountRequest,
      invitationId: initial.invitations[0].invitationId,
    };
    const otherId = api.addInvitationToken(
      OTHER_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.ADMIN,
      OUTSIDER_EMAIL,
    );

    const revoked = await client.revokeInvitation(request);
    expect(revoked.invitation?.state).toBe(InvitationState.REVOKED);
    const pending = await client.listInvitations(accountRequest);
    expect(
      pending.invitations.map((invitation) => invitation.invitationId),
    ).toEqual([otherId]);
    expect((await rejection(client.revokeInvitation(request))).code).toBe(
      Code.FailedPrecondition,
    );

    for (const userId of [OUTSIDER, OUTSIDER, OTHER_OUTSIDER]) {
      api.userId = userId;
      const error = await rejection(
        client.acceptInvitation({ invitationToken: INVITATION_TOKEN }),
      );
      expect(error.code).toBe(Code.FailedPrecondition);
      expect(account.members).toEqual(membersBefore);
    }

    api.userId = OUTSIDER;
    const accepted = await client.acceptInvitation({
      invitationToken: OTHER_TOKEN,
    });
    expect(accepted.member?.userId).toBe(OUTSIDER);
    expect(accepted.member?.role).toBe(BillingAccountRole.ADMIN);
  });

  test("rejects a signed-in user whose address differs and keeps all state", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    const account = api.accounts.get(ACCOUNT_ID)!;
    const invitation = account.invitations[0];
    const membersBefore = account.members.map((member) => ({ ...member }));

    for (const userId of [OTHER_OUTSIDER, "user-without-an-address"]) {
      api.userId = userId;
      const error = await rejection(
        client.acceptInvitation({ invitationToken: INVITATION_TOKEN }),
      );
      expect(error.code).toBe(Code.PermissionDenied);
      expect(invitation.state).toBe(InvitationState.PENDING);
      expect(account.members).toEqual(membersBefore);
    }

    api.userId = OUTSIDER;
    const accepted = await client.acceptInvitation({
      invitationToken: INVITATION_TOKEN,
    });
    expect(accepted.member?.userId).toBe(OUTSIDER);
    expect(invitation.state).toBe(InvitationState.ACCEPTED);
  });

  test("matches the invitation address without regard to ASCII case", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    api.userEmails.set(OTHER_OUTSIDER, OTHER_OUTSIDER_EMAIL.toUpperCase());
    api.addInvitationToken(
      OTHER_TOKEN,
      ACCOUNT_ID,
      BillingAccountRole.VIEWER,
      "Other-Outsider@Example.com",
    );
    api.userId = OTHER_OUTSIDER;

    const accepted = await client.acceptInvitation({
      invitationToken: OTHER_TOKEN,
    });

    expect(accepted.member?.userId).toBe(OTHER_OUTSIDER);
  });

  test("still returns NotFound for an unknown token", async () => {
    const api = createFakeApi();
    const client = createClient(BillingAccountService, api.transport);
    api.userId = OUTSIDER;

    const error = await rejection(
      client.acceptInvitation({ invitationToken: "no-such-token" }),
    );

    expect(error.code).toBe(Code.NotFound);
  });
});
