// SPDX-License-Identifier: Apache-2.0
import { createHash, randomBytes } from "node:crypto";
import { BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import type { Duration } from "@bufbuild/protobuf/wkt";
import { RelayOperationKind } from "@delino/ownsand-protos/v1/common_pb";
import type {
  ExecRequest,
  ReadFileRequest,
  WriteFileRequest,
} from "@delino/ownsand-protos/v1/data_frame_pb";

/** Size of a binding salt: 32 random bytes per operation. */
export const BINDING_SALT_SIZE = 32;

/** Size of a request digest (SHA-256). */
export const REQUEST_DIGEST_SIZE = 32;

/**
 * The fields of a `RelayRequestBinding`. The request digest is the SHA-256 of
 * its protobuf encoding with fields in field-number order. The relay grants
 * section of docs/protos-ownsand-api-contract.md owns the rule; the Go
 * implementation is go/ownsand/relaybinding, and both must reproduce
 * relaybinding/testdata/request-digest-vectors.json.
 */
export interface RelayRequestBindingFields {
  bindingSalt: Uint8Array;
  sandboxId: string;
  operationKind: RelayOperationKind;
  operationId: string;
  command?: readonly string[];
  /** Environment entries in any order; the encoder sorts them by key bytes. */
  env?: Readonly<Record<string, string>>;
  workingDirectory?: string;
  /** Present timeouts are encoded also when they are zero. */
  timeout?: Pick<Duration, "seconds" | "nanos">;
  path?: string;
}

/** Returns BINDING_SALT_SIZE random bytes. */
export function newBindingSalt(): Uint8Array {
  return new Uint8Array(randomBytes(BINDING_SALT_SIZE));
}

/** Binding of an exec request. */
export function execBinding(req: ExecRequest): RelayRequestBindingFields {
  return {
    bindingSalt: req.bindingSalt,
    sandboxId: req.sandboxId,
    operationKind: RelayOperationKind.EXEC,
    operationId: req.execId,
    command: req.command,
    env: req.env,
    workingDirectory: req.workingDirectory,
    timeout: req.timeout,
  };
}

/** Binding of a file read request. Every ReadFile call carries the path. */
export function readFileBinding(
  req: ReadFileRequest,
): RelayRequestBindingFields {
  return {
    bindingSalt: req.bindingSalt,
    sandboxId: req.sandboxId,
    operationKind: RelayOperationKind.READ_FILE,
    operationId: req.readId,
    path: req.path,
  };
}

/** Binding of the first WriteFile call of a write_id. */
export function writeFileBinding(
  req: WriteFileRequest,
): RelayRequestBindingFields {
  return {
    bindingSalt: req.bindingSalt,
    sandboxId: req.sandboxId,
    operationKind: RelayOperationKind.WRITE_FILE,
    operationId: req.writeId,
    path: req.path,
  };
}

const textEncoder = new TextEncoder();

/**
 * Compares two strings by their UTF-8 bytes, the order that the contract
 * requires for `env` entries. JavaScript's default string order compares
 * UTF-16 code units, which differs for code points above U+FFFF.
 */
export function compareUtf8(a: string, b: string): number {
  return Buffer.compare(textEncoder.encode(a), textEncoder.encode(b));
}

/**
 * Returns the protobuf encoding of the binding with fields in field-number
 * order. Zero scalar fields are omitted, every element of `command` is kept
 * (also empty strings) and a present timeout is encoded even when it is zero.
 */
export function encodeRelayRequestBinding(
  b: RelayRequestBindingFields,
): Uint8Array {
  const w = new BinaryWriter();
  if (b.bindingSalt.length > 0) {
    w.tag(1, WireType.LengthDelimited).bytes(b.bindingSalt);
  }
  if (b.sandboxId !== "") {
    w.tag(2, WireType.LengthDelimited).string(b.sandboxId);
  }
  if (b.operationKind !== 0) {
    w.tag(3, WireType.Varint).int32(b.operationKind);
  }
  if (b.operationId !== "") {
    w.tag(4, WireType.LengthDelimited).string(b.operationId);
  }
  for (const arg of b.command ?? []) {
    w.tag(5, WireType.LengthDelimited).string(arg);
  }
  const env = b.env ?? {};
  for (const key of Object.keys(env).sort(compareUtf8)) {
    w.tag(6, WireType.LengthDelimited).fork();
    if (key !== "") {
      w.tag(1, WireType.LengthDelimited).string(key);
    }
    const value = env[key]!;
    if (value !== "") {
      w.tag(2, WireType.LengthDelimited).string(value);
    }
    w.join();
  }
  if (b.workingDirectory) {
    w.tag(7, WireType.LengthDelimited).string(b.workingDirectory);
  }
  if (b.timeout !== undefined) {
    w.tag(8, WireType.LengthDelimited).fork();
    const seconds = BigInt(b.timeout.seconds);
    if (seconds !== 0n) {
      w.tag(1, WireType.Varint).int64(seconds);
    }
    if (b.timeout.nanos !== 0) {
      w.tag(2, WireType.Varint).int32(b.timeout.nanos);
    }
    w.join();
  }
  if (b.path) {
    w.tag(9, WireType.LengthDelimited).string(b.path);
  }
  return w.finish();
}

/** Returns the request digest: the SHA-256 of the binding encoding. */
export function requestDigest(b: RelayRequestBindingFields): Uint8Array {
  return new Uint8Array(
    createHash("sha256").update(encodeRelayRequestBinding(b)).digest(),
  );
}
