// SPDX-License-Identifier: Apache-2.0
import assert from "node:assert/strict";
import { create, toBinary } from "@bufbuild/protobuf";
import { describe, expect, test } from "@rstest/core";
import {
  encodeFrame,
  encodeMessages,
  FrameCodecError,
  FrameDecoder,
  MAX_DATA_CHANNEL_MESSAGE_SIZE,
  MAX_FRAME_SIZE,
  MalformedFrameError,
  payloadKind,
  UnknownKindError,
  validateFrame,
} from "./codec.ts";
import {
  DataFrameKind,
  DataFrameSchema,
} from "@delino/ownsand-protos/v1/data_frame_pb";

// The period (251) does not divide the 16 KiB message size, so bytes that move
// between messages or positions change the decoded payload.
function patternBytes(size: number, seed: number) {
  return Uint8Array.from({ length: size }, (_, i) => (seed + i) % 251);
}

function chunkFrame(streamId: bigint, size: number) {
  return create(DataFrameSchema, {
    streamId,
    sandboxId: "0192f4b6-7c3a-7def-8abc-0123456789ab",
    kind: DataFrameKind.FILE_READ_EVENT,
    payload: {
      case: "fileReadEvent",
      value: {
        event: {
          case: "chunk",
          value: { offset: 0n, data: patternBytes(size, Number(streamId)) },
        },
      },
    },
  });
}

function writeChunkFrame(dataSize: number) {
  return create(DataFrameSchema, {
    kind: DataFrameKind.FILE_WRITE_CHUNK,
    payload: {
      case: "fileWriteChunk",
      value: { data: new Uint8Array(dataSize).fill(7) },
    },
  });
}

describe("data channel codec", () => {
  test.each([
    [0, 0, [0]],
    [127, 120, [0x7f]],
    [128, 121, [0x80, 0x01]],
    [16383, 16374, [0xff, 0x7f]],
    [16384, 16375, [0x80, 0x80, 0x01]],
    [MAX_FRAME_SIZE, MAX_FRAME_SIZE - 11, [0x80, 0x80, 0x44]],
  ] as const)(
    "encodes and decodes a %i-byte body",
    (size, dataSize, prefix) => {
      const frame =
        size === 0 ? create(DataFrameSchema) : writeChunkFrame(dataSize);
      const body = toBinary(DataFrameSchema, frame);
      expect(body.length).toBe(size);

      const encoded = encodeFrame(frame);
      assert.deepEqual(
        encoded.subarray(0, prefix.length),
        Uint8Array.from(prefix),
      );
      assert.deepEqual(encoded.subarray(prefix.length), body);

      const { frames, error } = new FrameDecoder().push(encoded);
      expect(error).toBeUndefined();
      assert.deepEqual(frames, [frame]);
    },
  );

  test("rejects a body one byte over the size limit", () => {
    const frame = writeChunkFrame(MAX_FRAME_SIZE - 10);
    expect(() => encodeFrame(frame)).toThrow(
      new FrameCodecError(
        `frame of ${MAX_FRAME_SIZE + 1} bytes exceeds the frame size limit`,
      ),
    );
  });

  test("rejects an oversized length even when its low 32 bits fit", () => {
    const message = new Uint8Array(5 + 16);
    // Varint of 2 ** 32 + 16, followed by the 16 bytes a truncated reader expects.
    message.set([0x90, 0x80, 0x80, 0x80, 0x10]);
    const { frames, error } = new FrameDecoder().push(message);
    expect(frames).toEqual([]);
    expect(error).toBeInstanceOf(FrameCodecError);
    expect(error?.message).toBe(
      "declared frame length exceeds the frame size limit",
    );
  });

  test("splits frames into messages of at most 16 KiB and reassembles them", () => {
    const frame = chunkFrame(1n, 1 << 20);
    const messages = encodeMessages(frame);
    expect(messages.length).toBeGreaterThan(60);
    for (const m of messages) {
      expect(m.length).toBeLessThanOrEqual(MAX_DATA_CHANNEL_MESSAGE_SIZE);
    }
    const decoder = new FrameDecoder();
    const frames = messages.flatMap((m) => {
      const result = decoder.push(m);
      expect(result.error).toBeUndefined();
      return result.frames;
    });
    assert.deepStrictEqual(frames, [frame]);
    expect(payloadKind(frames[0]!)).toBe(DataFrameKind.FILE_READ_EVENT);
  });

  test("detects a one-byte payload difference in a fragmented frame", () => {
    const frame = chunkFrame(1n, 1 << 16);
    const messages = encodeMessages(frame).map((m) => m.slice());
    // A byte in the second message is well inside the payload.
    messages[1]![100]! ^= 1;
    const decoder = new FrameDecoder();
    const frames = messages.flatMap((m) => decoder.push(m).frames);
    expect(frames).toHaveLength(1);
    assert.throws(
      () => assert.deepStrictEqual(frames, [frame]),
      assert.AssertionError,
    );
  });

  test("decodes several frames in one message and across random splits", () => {
    const inputs = [
      chunkFrame(1n, 10),
      chunkFrame(2n, 70_000),
      chunkFrame(3n, 0),
    ];
    const stream = new Uint8Array(
      inputs.flatMap((frame) => [...encodeFrame(frame)]),
    );
    for (let round = 0; round < 20; round++) {
      const decoder = new FrameDecoder();
      const decoded: typeof inputs = [];
      let at = 0;
      while (at < stream.length) {
        const n = 1 + Math.floor(Math.random() * 40_000);
        const { frames, error } = decoder.push(stream.subarray(at, at + n));
        expect(error).toBeUndefined();
        decoded.push(...frames);
        at += n;
      }
      assert.deepStrictEqual(decoded, inputs);
    }
  });

  test("rejects an oversized declared length before buffering and stays failed", () => {
    const decoder = new FrameDecoder();
    // Varint of MAX_FRAME_SIZE + 1.
    let n = MAX_FRAME_SIZE + 1;
    const prefix: number[] = [];
    while (n >= 0x80) {
      prefix.push((n & 0x7f) | 0x80);
      n >>>= 7;
    }
    prefix.push(n);
    const { frames, error } = decoder.push(Uint8Array.from(prefix));
    expect(frames).toEqual([]);
    expect(error).toBeInstanceOf(FrameCodecError);
    const next = decoder.push(encodeFrame(chunkFrame(1n, 1)));
    expect(next.frames).toEqual([]);
    expect(next.error).toBe(error);
  });

  test("rejects a length prefix longer than 10 bytes", () => {
    const decoder = new FrameDecoder();
    const { frames, error } = decoder.push(new Uint8Array(11).fill(0x80));
    expect(frames).toEqual([]);
    expect(error).toBeInstanceOf(FrameCodecError);
  });

  test("rejects a body that is not a DataFrame", () => {
    const decoder = new FrameDecoder();
    const { frames, error } = decoder.push(Uint8Array.of(2, 0xff, 0xff));
    expect(frames).toEqual([]);
    expect(error).toBeInstanceOf(FrameCodecError);
  });

  test("returns the completed prefix once when a later body fails to decode", () => {
    const decoder = new FrameDecoder();
    const first = chunkFrame(1n, 1);
    const second = encodeFrame(chunkFrame(2n, 1));
    // Keep the one-byte length prefix and make the protobuf body fail.
    second.fill(0xff, 1);
    const third = encodeFrame(chunkFrame(3n, 1));
    const { frames, error } = decoder.push(
      Uint8Array.of(...encodeFrame(first), ...second, ...third),
    );
    expect(frames).toEqual([first]);
    expect(error).toBeInstanceOf(FrameCodecError);
    expect(error?.message).toBe("frame body is not a valid DataFrame");

    const next = decoder.push(third);
    expect(next.frames).toEqual([]);
    expect(next.error).toBe(error);
  });
});

describe("validateFrame", () => {
  const SANDBOX = "0192f4b6-7c3a-7def-8abc-0123456789ab";
  const exec = {
    case: "execEvent" as const,
    value: { event: { case: "keepalive" as const, value: {} } },
  };
  const keepalive = { case: "relayKeepalive" as const, value: {} };
  const frame = (init: Parameters<typeof create<typeof DataFrameSchema>>[1]) =>
    create(DataFrameSchema, init);

  test("accepts valid frames", () => {
    expect(
      validateFrame(
        frame({
          streamId: 1n,
          sandboxId: SANDBOX,
          kind: DataFrameKind.EXEC_EVENT,
          payload: exec,
        }),
      ),
    ).toBeUndefined();
    expect(validateFrame(chunkFrame(2n, 1))).toBeUndefined();
    expect(
      validateFrame(
        frame({
          streamId: 0n,
          kind: DataFrameKind.RELAY_KEEPALIVE,
          payload: keepalive,
        }),
      ),
    ).toBeUndefined();
  });

  test("rejects an unspecified kind as malformed", () => {
    const err = validateFrame(frame({ streamId: 1n, payload: exec }));
    expect(err).toBeInstanceOf(MalformedFrameError);
    expect(err!.message).toContain("unspecified");
  });

  test("reports a kind of a newer schema as unknown", () => {
    const err = validateFrame(
      frame({ streamId: 3n, kind: 99 as DataFrameKind, payload: exec }),
    );
    expect(err).toBeInstanceOf(UnknownKindError);
    expect((err as UnknownKindError).kind).toBe(99);
    expect((err as UnknownKindError).streamId).toBe(3n);
    // The first kind above the known range is unknown, the last known one is not.
    expect(
      validateFrame(
        frame({
          streamId: 1n,
          kind: (DataFrameKind.ERROR + 1) as DataFrameKind,
        }),
      ),
    ).toBeInstanceOf(UnknownKindError);
    expect(
      validateFrame(
        frame({
          streamId: 1n,
          kind: -1 as DataFrameKind,
        }),
      ),
    ).toBeInstanceOf(UnknownKindError);
  });

  test("rejects a kind that does not match its payload", () => {
    const err = validateFrame(
      frame({ streamId: 1n, kind: DataFrameKind.ERROR, payload: exec }),
    );
    expect(err).toBeInstanceOf(MalformedFrameError);
    expect(err!.message).toContain("EXEC_EVENT");
    expect(
      validateFrame(frame({ streamId: 1n, kind: DataFrameKind.EXEC_EVENT })),
    ).toBeInstanceOf(MalformedFrameError);
  });

  test("applies the stream_id rules", () => {
    // A connection kind needs stream 0 and an empty sandbox_id.
    expect(
      validateFrame(
        frame({
          streamId: 1n,
          kind: DataFrameKind.RELAY_KEEPALIVE,
          payload: keepalive,
        }),
      ),
    ).toBeInstanceOf(MalformedFrameError);
    expect(
      validateFrame(
        frame({
          streamId: 0n,
          sandboxId: SANDBOX,
          kind: DataFrameKind.RELAY_KEEPALIVE,
          payload: keepalive,
        }),
      ),
    ).toBeInstanceOf(MalformedFrameError);
    // Every other kind needs a stream other than 0.
    expect(
      validateFrame(
        frame({
          streamId: 0n,
          kind: DataFrameKind.EXEC_EVENT,
          payload: exec,
        }),
      ),
    ).toBeInstanceOf(MalformedFrameError);
  });
});
