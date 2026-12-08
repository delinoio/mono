// SPDX-License-Identifier: Apache-2.0
import { Code, createClient } from "@connectrpc/connect";
import { AgentVendor } from "@delino/sandcrew-protos/v1/common_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  createMockTransport,
  MAX_BRIDGE_INPUT_BYTES,
  MOCK_IDS,
  promptInputBytes,
  restartPromptText,
} from "./mock-api.ts";

// A fixed clock keeps the `create_time` of every input the same length, so a
// test hits the byte boundary exactly.
const CLOCK_MS = Date.UTC(2026, 0, 1, 12, 0, 0, 123);
const RESTART_PATH = ".sandcrew/previous-session.md";
const REJECTION_MESSAGE = "the prompt is larger than the 1 MiB input limit";

beforeEach(() => {
  rs.useFakeTimers({ toFake: ["Date"] });
  rs.setSystemTime(CLOCK_MS);
});

afterEach(() => {
  rs.useRealTimers();
});

/**
 * Builds text whose input is exactly `target` bytes. `unit` is a character
 * that costs `unitBytes` bytes in the inbox file (JSON escaping and UTF-8);
 * ASCII `a` pads the remainder.
 */
const textForSize = (
  target: number,
  unit: string,
  unitBytes: number,
  envelope: (text: string) => number,
) => {
  // An empty text omits the `text` field from the JSON, so measure the
  // envelope with a one-byte text.
  const base = envelope("a") - 1;
  // The leading `a` keeps text of whitespace units from being empty.
  const room = target - base - 1;
  const text =
    "a" +
    unit.repeat(Math.floor(room / unitBytes)) +
    "a".repeat(room % unitBytes);
  expect(envelope(text)).toBe(target);
  return text;
};

const plain = (text: string) => promptInputBytes(text, CLOCK_MS);
const restart = (text: string) =>
  promptInputBytes(restartPromptText(text), CLOCK_MS, RESTART_PATH);

// Each unit has a different cost in the inbox file: one byte, a JSON escape,
// a control character escape, and 2-, 3- and 4-byte UTF-8 sequences.
const UNITS = [
  { name: "ASCII", unit: "a", bytes: 1 },
  { name: "escaped quote", unit: '"', bytes: 2 },
  { name: "escaped newline", unit: "\n", bytes: 2 },
  { name: "escaped control character", unit: "\u0001", bytes: 6 },
  { name: "2-byte UTF-8", unit: "é", bytes: 2 },
  { name: "3-byte UTF-8", unit: "€", bytes: 3 },
  { name: "4-byte UTF-8", unit: "😀", bytes: 4 },
];

const setup = () => {
  const client = createClient(SessionService, createMockTransport());
  const organizationId = MOCK_IDS.acme;
  const create = (firstMessage: string) =>
    client.createSession({
      organizationId,
      vendor: AgentVendor.CLAUDE_CODE,
      runnerProfileId: MOCK_IDS.linuxProfile,
      firstMessage,
    });
  const sessionIds = async () =>
    (
      await client.listSessions({
        organizationId,
        owner: { case: "ownedByCaller", value: true },
      })
    ).sessions.map(({ sessionId }) => sessionId);
  const target = { organizationId, sessionId: MOCK_IDS.activeSession };
  const userMessages = async () =>
    (await client.listSessionEvents(target)).events.filter(
      ({ event }) => event.case === "userMessageChunk",
    ).length;
  return { client, organizationId, create, sessionIds, target, userMessages };
};

test.each(UNITS)(
  "SendMessage allows exactly 1 MiB and rejects one byte more ($name)",
  async ({ unit, bytes }) => {
    const { client, target, userMessages } = setup();
    const before = await userMessages();

    const over = textForSize(MAX_BRIDGE_INPUT_BYTES + 1, unit, bytes, plain);
    await expect(
      client.sendMessage({ ...target, clientMessageId: "over", text: over }),
    ).rejects.toMatchObject({
      code: Code.InvalidArgument,
      rawMessage: REJECTION_MESSAGE,
    });
    expect(await userMessages()).toBe(before);

    for (const [id, size] of [
      ["below", MAX_BRIDGE_INPUT_BYTES - 1],
      ["at", MAX_BRIDGE_INPUT_BYTES],
    ] as const) {
      const text = textForSize(size, unit, bytes, plain);
      const { session } = await client.sendMessage({
        ...target,
        clientMessageId: id,
        text,
      });
      expect(session?.sessionId).toBe(target.sessionId);
    }
    // The prompt at the limit waits behind the active turn, so only the first
    // accepted prompt is in the transcript yet.
    expect(await userMessages()).toBe(before + 1);
  },
);

test("SendMessage rejection leaves no replay entry and a retry reuses the first result", async () => {
  const { client, target, userMessages } = setup();
  const before = await userMessages();
  const oversized = textForSize(MAX_BRIDGE_INPUT_BYTES + 1, "a", 1, plain);

  await expect(
    client.sendMessage({
      ...target,
      clientMessageId: "retry",
      text: oversized,
    }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });

  // The rejected ID is not recorded: the same ID with a valid text is a new
  // input and runs.
  const accepted = await client.sendMessage({
    ...target,
    clientMessageId: "retry",
    text: "Fits",
  });
  expect(await userMessages()).toBe(before + 1);

  // A repeat of the accepted ID returns the first result and does not measure
  // or deliver the repeated text, whatever its size.
  expect(
    await client.sendMessage({
      ...target,
      clientMessageId: "retry",
      text: oversized,
    }),
  ).toEqual(accepted);
  expect(await userMessages()).toBe(before + 1);
});

test("CreateSession allows exactly 1 MiB and rejects one byte more without a session", async () => {
  const { create, sessionIds } = setup();
  const before = await sessionIds();

  const over = textForSize(MAX_BRIDGE_INPUT_BYTES + 1, "€", 3, plain);
  await expect(create(over)).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: REJECTION_MESSAGE,
  });
  expect(await sessionIds()).toEqual(before);

  const { session: below } = await create(
    textForSize(MAX_BRIDGE_INPUT_BYTES - 1, "€", 3, plain),
  );
  const { session: at } = await create(
    textForSize(MAX_BRIDGE_INPUT_BYTES, "€", 3, plain),
  );
  expect(await sessionIds()).toEqual(
    expect.arrayContaining([...before, below?.sessionId, at?.sessionId]),
  );
  expect((await sessionIds()).length).toBe(before.length + 2);
});

test("RestartSessionFromTranscript counts the restart envelope", async () => {
  const { client, organizationId, sessionIds } = setup();
  const target = { organizationId, sessionId: MOCK_IDS.endedSession };
  const before = await sessionIds();

  // A message that fills the limit as a plain prompt is too large once the
  // restart text and the attachment path wrap it.
  const fitsAsPlain = textForSize(MAX_BRIDGE_INPUT_BYTES, "a", 1, plain);
  expect(restart(fitsAsPlain)).toBeGreaterThan(MAX_BRIDGE_INPUT_BYTES);
  await expect(
    client.restartSessionFromTranscript({
      ...target,
      firstMessage: fitsAsPlain,
    }),
  ).rejects.toMatchObject({
    code: Code.InvalidArgument,
    rawMessage: REJECTION_MESSAGE,
  });
  expect(await sessionIds()).toEqual(before);

  const over = textForSize(MAX_BRIDGE_INPUT_BYTES + 1, "é", 2, restart);
  await expect(
    client.restartSessionFromTranscript({ ...target, firstMessage: over }),
  ).rejects.toMatchObject({ code: Code.InvalidArgument });
  expect(await sessionIds()).toEqual(before);

  for (const size of [MAX_BRIDGE_INPUT_BYTES - 1, MAX_BRIDGE_INPUT_BYTES]) {
    const { session } = await client.restartSessionFromTranscript({
      ...target,
      firstMessage: textForSize(size, "é", 2, restart),
    });
    expect(session?.previousSessionId).toBe(MOCK_IDS.endedSession);
  }
  expect((await sessionIds()).length).toBe(before.length + 2);
});
