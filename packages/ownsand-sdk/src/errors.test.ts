// SPDX-License-Identifier: Apache-2.0
import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { describe, expect, test } from "@rstest/core";
import { ErrorDetailSchema } from "@delino/ownsand-protos/v1/common_pb";
import { ExecRequestSchema } from "@delino/ownsand-protos/v1/data_frame_pb";
import {
  ExecResponseSchema,
  RelayService,
} from "@delino/ownsand-protos/v1/relay_pb";
import {
  classifyFailure,
  FailureClass,
  InvalidFrameError,
  MissingSandboxError,
  OwnSandCredentialError,
  redactError,
  retryAfterMs,
} from "./errors.ts";
import { ownsandError } from "./testing/fake-api.ts";

function envelope(flags: number, data: Uint8Array): Uint8Array {
  const out = new Uint8Array(5 + data.length);
  out[0] = flags;
  new DataView(out.buffer).setUint32(1, data.length);
  out.set(data, 5);
  return out;
}

function endStreamError(code: string, message: string): Uint8Array {
  return envelope(
    2,
    new TextEncoder().encode(JSON.stringify({ error: { code, message } })),
  );
}

/** Runs one relay Exec stream whose response body is `body` and returns its error. */
async function relayStreamFailure(body: Uint8Array): Promise<ConnectError> {
  const transport = createConnectTransport({
    baseUrl: "https://ownsand.api.test",
    useBinaryFormat: true,
    fetch: async () =>
      new Response(new Uint8Array(body), {
        status: 200,
        headers: { "content-type": "application/connect+proto" },
      }),
  });
  const client = createClient(RelayService, transport);
  try {
    for await (const response of client.exec(create(ExecRequestSchema, {}))) {
      void response;
    }
  } catch (error) {
    return ConnectError.from(error);
  }
  throw new Error("the stream ended without an error");
}

describe("classifyFailure", () => {
  test.each([
    ["inside the envelope header", [0, 0, 0]],
    ["inside the envelope payload", [0, 0, 0, 0, 10, 1, 2, 3]],
  ])(
    "treats a response body that ends %s as an interruption",
    async (_name, bytes) => {
      const error = await relayStreamFailure(new Uint8Array(bytes));
      expect(error.rawMessage).toBe("protocol error: incomplete envelope");
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.cause).toBeUndefined();
      expect(classifyFailure(error)).toBe(FailureClass.Interruption);
    },
  );

  test("keeps a server-sent invalid_argument status terminal", async () => {
    const error = await relayStreamFailure(
      endStreamError("invalid_argument", "bad request"),
    );
    expect(error.code).toBe(Code.InvalidArgument);
    expect(classifyFailure(error)).toBe(FailureClass.Terminal);
  });

  test("keeps a server-sent status terminal when its message repeats the decoder text", async () => {
    const error = await relayStreamFailure(
      endStreamError("invalid_argument", "protocol error: incomplete envelope"),
    );
    expect(error.rawMessage).toBe("protocol error: incomplete envelope");
    expect(classifyFailure(error)).toBe(FailureClass.Terminal);
  });

  test("keeps a redacted server status terminal when its message starts with the decoder text", async () => {
    const secret = "osk_test_0123456789abcdef";
    const wire = await relayStreamFailure(
      endStreamError(
        "invalid_argument",
        `protocol error: incomplete envelope ${secret}`,
      ),
    );
    const redacted = ConnectError.from(redactError(wire, [secret]));
    expect(redacted.rawMessage).toBe(
      "protocol error: incomplete envelope [redacted]",
    );
    expect(classifyFailure(redacted)).toBe(FailureClass.Terminal);
  });

  test("still treats a stream without its end-of-stream message as an interruption", async () => {
    const error = await relayStreamFailure(
      envelope(0, toBinary(ExecResponseSchema, create(ExecResponseSchema, {}))),
    );
    expect(classifyFailure(error)).toBe(FailureClass.Interruption);
  });

  test.each([
    [
      "a local decoder error without its end-of-stream message",
      new ConnectError(
        "protocol error: missing EndStreamResponse",
        Code.InvalidArgument,
      ),
      FailureClass.Interruption,
    ],
    [
      "a rejected frame",
      new InvalidFrameError("unexpected frame kind"),
      FailureClass.Terminal,
    ],
    [
      "a successful response without its sandbox",
      new MissingSandboxError(),
      FailureClass.Terminal,
    ],
    [
      "a local credential failure",
      new OwnSandCredentialError("no token"),
      FailureClass.Terminal,
    ],
    [
      "an aborted status without an ErrorDetail",
      new ConnectError("connection closed", Code.Aborted),
      FailureClass.Interruption,
    ],
    [
      "an aborted status with an ErrorDetail",
      ownsandError(Code.Aborted, "explicit"),
      FailureClass.Terminal,
    ],
    [
      "an unavailable status",
      new ConnectError("try later", Code.Unavailable),
      FailureClass.Unavailable,
    ],
  ])("keeps %s as %s", (_name, error, expected) => {
    expect(classifyFailure(error)).toBe(expected);
  });
});

describe("retryAfterMs", () => {
  test("rounds a retry delay to the nearest millisecond", () => {
    const error = new ConnectError("retry", Code.ResourceExhausted, undefined, [
      {
        desc: ErrorDetailSchema,
        value: { retryAfter: { seconds: 1n, nanos: 999_600_000 } },
      },
    ]);
    expect(retryAfterMs(error)).toBe(2000);
    expect(retryAfterMs(new ConnectError("no delay"))).toBe(0);
  });
});
