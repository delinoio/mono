// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { type Transport } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { Role } from "@delino/ownsand-protos/v1/common_pb";
import {
  ListMembersResponseSchema,
  MemberSchema,
} from "@delino/ownsand-protos/v1/member_pb";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { MOCK_IDS, MOCK_USER, createMockTransport } from "./mock/mock-api.ts";
import { distinctLabels } from "./revocation.ts";
import {
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
} from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  // The toaster is module state outside the rendered tree.
  toast.dismiss();
});

describe("distinctLabels", () => {
  const labelsOf = (rows: Array<[string, string]>) =>
    Object.fromEntries(
      distinctLabels(rows.map(([id, label]) => ({ id, label }))),
    );

  test("keeps unique labels unchanged", () => {
    expect(
      labelsOf([
        ["u1", "Ada"],
        ["u2", "Jun"],
      ]),
    ).toEqual({ u1: "Ada", u2: "Jun" });
  });

  test("appends the ID to every row of a shared label only", () => {
    expect(
      labelsOf([
        ["u1", "Alex"],
        ["u2", "Alex"],
        ["u3", "Jun"],
      ]),
    ).toEqual({ u1: "Alex (u1)", u2: "Alex (u2)", u3: "Jun" });
  });

  test("separates a label that equals a generated label", () => {
    const labels = labelsOf([
      ["u1", "Alex"],
      ["u2", "Alex"],
      ["u3", "Alex (u1)"],
    ]);
    expect(new Set(Object.values(labels)).size).toBe(3);
    expect(labels.u2).toBe("Alex (u2)");
  });

  test("keeps separating when a generated label collides again", () => {
    const labels = labelsOf([
      ["u1", "Alex"],
      ["u2", "Alex"],
      ["u3", "Alex (u1)"],
      ["u4", "Alex (u1) (u1)"],
    ]);
    expect(new Set(Object.values(labels)).size).toBe(4);
  });

  test("separates rows whose IDs share the label text", () => {
    const labels = labelsOf([
      ["u1", "u1"],
      ["u2", "u1"],
    ]);
    expect(labels).toEqual({ u1: "u1 (u1)", u2: "u1 (u2)" });
  });
});

const FIRST = "user-alex-1";
const SECOND = "user-alex-2";
const LOOKALIKE = "user-alex-3";

/**
 * A transport whose ListMembers answers a fixed roster: the signed-in owner
 * and the given members. Every other method uses the mock API.
 */
function rosterTransport(members: Array<[string, string]>) {
  const mock = createMockTransport();
  const transport: Transport = {
    ...mock,
    async unary(method, signal, timeout, header, input, contextValues) {
      const res = await mock.unary(
        method,
        signal,
        timeout,
        header,
        input,
        contextValues,
      );
      if (method.name !== "ListMembers") return res;
      const rows: Array<[string, string, Role]> = [
        [MOCK_USER, "Mina Kim", Role.OWNER],
        ...members.map(([userId, name]): [string, string, Role] => [
          userId,
          name,
          Role.MEMBER,
        ]),
      ];
      return {
        ...res,
        message: create(ListMembersResponseSchema, {
          members: rows.map(([userId, displayName, role]) =>
            create(MemberSchema, {
              organizationId: MOCK_IDS.acme,
              userId,
              displayName,
              role,
            }),
          ),
          nextPageToken: "",
        }),
      } as unknown as typeof res;
    },
  };
  return transport;
}

async function openOwnerPicker() {
  const picker = await screen.findByRole(
    "combobox",
    { name: "New owner" },
    WAIT,
  );
  await act(async () => {
    fireEvent.click(picker);
  });
}

describe("New owner picker labels", () => {
  test(
    "give members distinct labels when a name equals a generated label",
    async () => {
      const held = holdingTransport(
        ["TransferOwnership"],
        () => true,
        rosterTransport([
          [FIRST, "Alex"],
          [SECOND, "Alex"],
          [LOOKALIKE, `Alex (${FIRST})`],
          ["user-jun", "Jun Park"],
        ]),
      );
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`, {
        transport: held.transport,
      });

      await openOwnerPicker();
      const names = (await screen.findAllByRole("option", {}, WAIT)).map(
        (option) => option.textContent,
      );
      expect([...names].sort()).toEqual(
        [
          `Alex (${FIRST}) (${FIRST})`,
          `Alex (${SECOND})`,
          `Alex (${FIRST}) (${LOOKALIKE})`,
          "Jun Park",
        ].sort(),
      );
      expect(new Set(names).size).toBe(4);

      // The member that is named like the generated label of the first
      // member is selected by its own option and sends its own user ID.
      await act(async () =>
        fireEvent.click(
          screen.getByRole("option", {
            name: `Alex (${FIRST}) (${LOOKALIKE})`,
          }),
        ),
      );
      await act(async () =>
        fireEvent.click(screen.getByRole("button", { name: "Transfer" })),
      );
      const dialog = await screen.findByRole(
        "alertdialog",
        { name: `Make Alex (${FIRST}) (${LOOKALIKE}) the owner?` },
        WAIT,
      );
      await act(async () =>
        fireEvent.click(
          within(dialog).getByRole("button", { name: "Transfer ownership" }),
        ),
      );
      expect(held.seen.TransferOwnership).toBe(1);
      expect(held.calls.TransferOwnership?.[0]?.input).toMatchObject({
        organizationId: MOCK_IDS.acme,
        userId: LOOKALIKE,
      });
      held.releaseAll();
    },
    3 * WAIT.timeout + TEST_SETUP_MS,
  );

  test(
    "keep plain names for unique names",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`, {
        transport: rosterTransport([
          ["user-ada", "Ada Lee"],
          ["user-jun", "Jun Park"],
        ]),
      });
      await openOwnerPicker();
      const names = (await screen.findAllByRole("option", {}, WAIT)).map(
        (option) => option.textContent,
      );
      expect(names).toEqual(["Ada Lee", "Jun Park"]);
    },
    WAIT.timeout + TEST_SETUP_MS,
  );
});
