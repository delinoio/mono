// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import {
  AgentVendor,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

test("lists mock sessions newest first across continuation pages", async () => {
  rs.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
  try {
    const second = Date.UTC(2026, 0, 1);
    rs.setSystemTime(second);
    const client = createClient(SessionService, createMockTransport());
    const organizationId = MOCK_IDS.acme;
    const filters = {
      organizationId,
      owner: { case: "ownedByCaller", value: true } as const,
      vendors: [AgentVendor.CLAUDE_CODE],
      states: [SessionState.QUEUED],
    };

    const sessionIds: string[] = [];
    for (const offset of [1, 999, 999, 1000]) {
      rs.setSystemTime(second + offset);
      const { session } = await client.createSession({
        organizationId,
        vendor: AgentVendor.CLAUDE_CODE,
        runnerProfileId: MOCK_IDS.linuxProfile,
        firstMessage: "Check session order",
      });
      if (!session) throw new Error("Expected a created session");
      sessionIds.push(session.sessionId);
    }
    const [older, newer, tied, nextSecond] = sessionIds;
    const expected = [nextSecond, newer, tied, older];

    const list = await client.listSessions(filters);
    expect(list.sessions.map((session) => session.sessionId)).toEqual(expected);
    expect(list.nextPageToken).toBe("");

    const otherVendor = await client.listSessions({
      ...filters,
      vendors: [AgentVendor.OPENAI_CODEX],
    });
    expect(otherVendor.sessions).toEqual([]);

    let pageToken = "";
    for (const [index, sessionId] of expected.entries()) {
      const page = await client.listSessions({
        ...filters,
        pageSize: 1,
        pageToken,
      });
      expect(page.sessions.map((session) => session.sessionId)).toEqual([
        sessionId,
      ]);
      pageToken = page.nextPageToken;
      expect(pageToken).toBe(
        index + 1 === expected.length ? "" : String(index + 1),
      );
    }
  } finally {
    rs.useRealTimers();
  }
});
