// SPDX-License-Identifier: Apache-2.0
import { fromBinary, toBinary } from "@bufbuild/protobuf";
import { BinaryWriter } from "@bufbuild/protobuf/wire";
import {
  type DataFrame,
  DataFrameKind,
  DataFrameSchema,
} from "@delino/ownsand-protos/v1/data_frame_pb";

/**
 * The data channel codec of the data path framing section of
 * docs/protos-ownsand-api-contract.md, equal to the Go `datapath` package:
 * each frame is a varint length followed by the encoded `DataFrame`, and the
 * byte stream is split into data channel messages of at most 16 KiB.
 */

/** Largest encoded DataFrame: 1 MiB plus 64 KiB. */
export const MAX_FRAME_SIZE = (1 << 20) + (64 << 10);
/** Largest data channel message. */
export const MAX_DATA_CHANNEL_MESSAGE_SIZE = 16 << 10;
/** Largest file chunk. */
export const MAX_FILE_CHUNK_SIZE = 1 << 20;

const MAX_VARINT_LENGTH = 10;

/** The payload case name of each DataFrameKind (kind name in camelCase). */
const KIND_BY_CASE: Readonly<Record<string, DataFrameKind>> = {
  relayStreamOpen: DataFrameKind.RELAY_STREAM_OPEN,
  relayStreamClose: DataFrameKind.RELAY_STREAM_CLOSE,
  relayWindowUpdate: DataFrameKind.RELAY_WINDOW_UPDATE,
  relayKeepalive: DataFrameKind.RELAY_KEEPALIVE,
  supportedFrameKinds: DataFrameKind.SUPPORTED_FRAME_KINDS,
  sessionEnd: DataFrameKind.SESSION_END,
  requestAccepted: DataFrameKind.REQUEST_ACCEPTED,
  execRequest: DataFrameKind.EXEC_REQUEST,
  execAttachRequest: DataFrameKind.EXEC_ATTACH_REQUEST,
  execEvent: DataFrameKind.EXEC_EVENT,
  fileReadRequest: DataFrameKind.FILE_READ_REQUEST,
  fileReadEvent: DataFrameKind.FILE_READ_EVENT,
  fileWriteChunk: DataFrameKind.FILE_WRITE_CHUNK,
  fileWriteResult: DataFrameKind.FILE_WRITE_RESULT,
  error: DataFrameKind.ERROR,
};

/** Returns the kind that names the frame's payload, or UNSPECIFIED. */
export function payloadKind(frame: DataFrame): DataFrameKind {
  const c = frame.payload.case;
  return c === undefined
    ? DataFrameKind.UNSPECIFIED
    : (KIND_BY_CASE[c] ?? DataFrameKind.UNSPECIFIED);
}

/** Error of the data channel codec. The receiver closes the channel. */
export class FrameCodecError extends Error {
  override name = "FrameCodecError";
}

/** The stream_id of connection-level frames. */
export const CONNECTION_STREAM_ID = 0n;

/** A frame that breaks a framing rule of `validateFrame`. */
export class FrameValidationError extends Error {
  override name = "FrameValidationError";
}

/** A frame that is malformed: its kind and payload disagree or a stream_id rule breaks. */
export class MalformedFrameError extends FrameValidationError {
  override name = "MalformedFrameError";
}

/**
 * A frame whose kind this schema version does not know (a newer schema). On
 * stream_id 0 a receiver ignores it; on any other stream it ends the stream.
 */
export class UnknownKindError extends FrameValidationError {
  override name = "UnknownKindError";
  readonly kind: number;
  readonly streamId: bigint;

  constructor(kind: number, streamId: bigint) {
    super(`unknown frame kind ${kind} on stream ${streamId}`);
    this.kind = kind;
    this.streamId = streamId;
  }
}

/** Reports whether the kind is a DataFrameKind of this schema version other than UNSPECIFIED. */
export function isKnownKind(kind: number): boolean {
  return kind >= DataFrameKind.RELAY_STREAM_OPEN && kind <= DataFrameKind.ERROR;
}

/** Reports whether the kind is sent only on stream_id 0 of a relay connection. */
export function isConnectionKind(kind: number): boolean {
  return (
    kind === DataFrameKind.RELAY_KEEPALIVE ||
    kind === DataFrameKind.SUPPORTED_FRAME_KINDS
  );
}

/**
 * Checks the framing rules that do not depend on the transport, equal to the
 * Go `datapath.ValidateFrame`: the kind is set, known and equal to the kind
 * of the payload, connection-level kinds use stream_id 0 with an empty
 * sandbox_id, and other kinds use a stream_id other than 0. It returns an
 * `UnknownKindError` for a kind of a newer schema, a `MalformedFrameError`
 * for any other violation, and `undefined` for a valid frame.
 */
export function validateFrame(
  frame: DataFrame,
): FrameValidationError | undefined {
  const kind: number = frame.kind;
  if (kind === DataFrameKind.UNSPECIFIED) {
    return new MalformedFrameError("frame kind is unspecified");
  }
  if (!isKnownKind(kind)) {
    return new UnknownKindError(kind, frame.streamId);
  }
  const got = payloadKind(frame);
  if (got !== kind) {
    return new MalformedFrameError(
      `frame kind ${DataFrameKind[kind]} carries payload ${DataFrameKind[got]}`,
    );
  }
  if (isConnectionKind(kind)) {
    if (frame.streamId !== CONNECTION_STREAM_ID || frame.sandboxId !== "") {
      return new MalformedFrameError(
        `${DataFrameKind[kind]} must use stream_id 0 without a sandbox_id`,
      );
    }
    return undefined;
  }
  if (frame.streamId === CONNECTION_STREAM_ID) {
    return new MalformedFrameError(
      `${DataFrameKind[kind]} must not use stream_id 0`,
    );
  }
  return undefined;
}

/** Encodes a frame with its varint length prefix. */
export function encodeFrame(frame: DataFrame): Uint8Array<ArrayBuffer> {
  const body = toBinary(DataFrameSchema, frame);
  if (body.length > MAX_FRAME_SIZE) {
    throw new FrameCodecError(
      `frame of ${body.length} bytes exceeds the frame size limit`,
    );
  }
  return new BinaryWriter().bytes(body).finish();
}

/** Encodes a frame and splits it into data channel messages. */
export function encodeMessages(frame: DataFrame): Uint8Array<ArrayBuffer>[] {
  const stream = encodeFrame(frame);
  const messages: Uint8Array<ArrayBuffer>[] = [];
  for (let i = 0; i < stream.length; i += MAX_DATA_CHANNEL_MESSAGE_SIZE) {
    messages.push(stream.subarray(i, i + MAX_DATA_CHANNEL_MESSAGE_SIZE));
  }
  return messages;
}

interface FrameDecodeResult {
  frames: DataFrame[];
  error?: FrameCodecError;
}

/**
 * Reassembles frames from data channel messages. It reads the length prefix
 * byte by byte and rejects a declared length above MAX_FRAME_SIZE before it
 * copies any body byte of that frame into its own buffer. It stays failed
 * after any error.
 */
export class FrameDecoder {
  /** The number and the value of the length prefix bytes read so far. */
  #prefixLength = 0;
  #prefixValue = 0;
  /** The body of the frame being read; undefined while the prefix is read. */
  #body: Uint8Array | undefined;
  #bodyFilled = 0;
  #failed: FrameCodecError | undefined;

  /** Returns the completed frames in wire order and any subsequent codec error. */
  push(message: Uint8Array): FrameDecodeResult {
    if (this.#failed) {
      return { frames: [], error: this.#failed };
    }
    const frames: DataFrame[] = [];
    try {
      let at = 0;
      for (;;) {
        if (this.#body === undefined) {
          if (at >= message.length) {
            break;
          }
          at += this.#readPrefix(message, at);
          if (this.#body === undefined) {
            break;
          }
        }
        const n = Math.min(
          message.length - at,
          this.#body.length - this.#bodyFilled,
        );
        this.#body.set(message.subarray(at, at + n), this.#bodyFilled);
        this.#bodyFilled += n;
        at += n;
        if (this.#bodyFilled < this.#body.length) {
          break;
        }
        frames.push(this.#decodeBody(this.#body));
        this.#resetFrame();
      }
    } catch (error) {
      this.#failed =
        error instanceof FrameCodecError
          ? error
          : new FrameCodecError(String(error));
      this.#resetFrame();
      return { frames, error: this.#failed };
    }
    return { frames };
  }

  /**
   * Reads length prefix bytes from `message` starting at `at` until the
   * prefix is complete or the message ends, and returns the number of bytes
   * used. When the prefix completes, it validates the declared length and
   * allocates the body buffer of exactly that size.
   */
  #readPrefix(message: Uint8Array, at: number): number {
    let used = 0;
    while (at + used < message.length) {
      const byte = message[at + used]!;
      used++;
      // Lengths above 2^53 are rejected by the size check, so floating point
      // arithmetic is exact for every accepted value.
      this.#prefixValue += (byte & 0x7f) * 2 ** (7 * this.#prefixLength);
      this.#prefixLength++;
      if ((byte & 0x80) === 0) {
        if (this.#prefixValue > MAX_FRAME_SIZE) {
          throw new FrameCodecError(
            "declared frame length exceeds the frame size limit",
          );
        }
        this.#body = new Uint8Array(this.#prefixValue);
        this.#bodyFilled = 0;
        return used;
      }
      if (this.#prefixLength >= MAX_VARINT_LENGTH) {
        throw new FrameCodecError("frame length prefix is too long");
      }
    }
    return used;
  }

  #decodeBody(body: Uint8Array): DataFrame {
    try {
      return fromBinary(DataFrameSchema, body);
    } catch {
      throw new FrameCodecError("frame body is not a valid DataFrame");
    }
  }

  #resetFrame(): void {
    this.#prefixLength = 0;
    this.#prefixValue = 0;
    this.#body = undefined;
    this.#bodyFilled = 0;
  }
}
