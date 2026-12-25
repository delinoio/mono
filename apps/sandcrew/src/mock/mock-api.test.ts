// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import {
  SessionService,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

test("seeds every transcript event kind in the designated active session", async () => {
  const client = createClient(SessionService, createMockTransport());
  const target = {
    organizationId: MOCK_IDS.acme,
    sessionId: MOCK_IDS.activeSession,
  };
  // Read every page: a small page size proves the fixture does not rely on
  // the first page alone.
  const seeded: string[] = [];
  let afterSequence = 0n;
  for (;;) {
    const page = await client.listSessionEvents({
      ...target,
      afterSequence,
      pageSize: 10,
    });
    for (const { event } of page.events) seeded.push(event.case ?? "");
    if (page.nextSequence === 0n) break;
    afterSequence = page.nextSequence;
  }
  const supported = TranscriptEventSchema.oneofs
    .find((oneof) => oneof.name === "event")!
    .fields.map((field) => field.localName);
  expect(supported.length).toBeGreaterThan(0);
  expect([...new Set(seeded)].sort()).toEqual([...supported].sort());
});

test("keeps authorization, validation, and the 24-hour replay window", async () => {
  rs.useFakeTimers({ toFake: ["Date"] });
  try {
    const time = Date.UTC(2026, 0, 1);
    rs.setSystemTime(time);
    const client = createClient(SessionService, createMockTransport());
    const request = {
      organizationId: MOCK_IDS.acme,
      sessionId: MOCK_IDS.activeSession,
      clientMessageId: "mode-retry",
      mode: { case: "modeId", value: "plan" } as const,
    };
    await expect(
      client.setSessionMode({
        ...request,
        mode: { case: "modeId", value: "unknown" },
      }),
    ).rejects.toMatchObject({ code: Code.InvalidArgument });

    const first = await client.setSessionMode(request);
    expect(first.session?.agent?.currentModeId).toBe("plan");

    await expect(
      client.setSessionMode({ ...request, organizationId: MOCK_IDS.globex }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.setSessionMode({ ...request, sessionId: MOCK_IDS.otherSession }),
    ).rejects.toMatchObject({ code: Code.NotFound });
    await expect(
      client.setSessionMode({ ...request, sessionId: MOCK_IDS.pausedSession }),
    ).rejects.toMatchObject({ code: Code.FailedPrecondition });

    const changed = {
      ...request,
      mode: { case: "modeId", value: "default" } as const,
    };
    const dayMs = 24 * 3600_000;
    rs.setSystemTime(time + dayMs - 1);
    expect(await client.setSessionMode(changed)).toEqual(first);
    rs.setSystemTime(time + dayMs);
    expect(
      (await client.setSessionMode(changed)).session?.agent?.currentModeId,
    ).toBe("default");

    await client.setSessionMode({ ...request, clientMessageId: "" });
    expect(
      (await client.setSessionMode({ ...changed, clientMessageId: "" })).session
        ?.agent?.currentModeId,
    ).toBe("default");
  } finally {
    rs.useRealTimers();
  }
});
