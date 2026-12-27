// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import { createLogtoAccountClient } from "./logto-account.tsx";

describe("createLogtoAccountClient", () => {
  afterEach(() => {
    rs.restoreAllMocks();
  });

  test("revokeSession passes revokeGrantsTarget=all when deleting a session", async () => {
    const calls: { url: string; method?: string }[] = [];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      calls.push({ url: String(input), method: init?.method });
      return new Response(null, { status: 204 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    await client.revokeSession("sess-other/1");

    expect(calls).toEqual([
      {
        url: "https://auth.delino.test/api/my-account/sessions/sess-other%2F1?revokeGrantsTarget=all",
        method: "DELETE",
      },
    ]);
  });

  test("revokeOtherSessions deletes only non-current sessions with revokeGrantsTarget=all", async () => {
    const deletes: string[] = [];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      if (init?.method === "DELETE") {
        deletes.push(url);
        return new Response(null, { status: 204 });
      }
      if (url.endsWith("/api/my-account/sessions")) {
        return new Response(
          JSON.stringify({
            sessions: [
              { payload: { uid: "sess-current" }, isCurrent: true },
              { payload: { uid: "sess-other-1" }, isCurrent: false },
              { payload: { uid: "sess-other-2" }, isCurrent: false },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/my-account/grants")) {
        return new Response(JSON.stringify({ grants: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(null, { status: 404 });
    });

    const client = createLogtoAccountClient(
      "https://auth.delino.test",
      async () => "account-token",
    );
    await client.revokeOtherSessions();

    expect(deletes).toEqual([
      "https://auth.delino.test/api/my-account/sessions/sess-other-1?revokeGrantsTarget=all",
      "https://auth.delino.test/api/my-account/sessions/sess-other-2?revokeGrantsTarget=all",
    ]);
  });
});
