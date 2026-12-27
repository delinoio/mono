// SPDX-License-Identifier: Apache-2.0
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { OwnSandClient } from "./client.ts";
import { ActivityRegistry, createApiTransport } from "./connection.ts";
import {
  classifyFailure,
  errorDetailOf,
  FailureClass,
  OwnSandConfigError,
  OwnSandCredentialError,
  OwnSandError,
  redactError,
} from "./errors.ts";
import {
  BaseImage,
  BillingReason,
  ErrorDetailSchema,
  SandboxState,
  SessionEndReason,
} from "@delino/ownsand-protos/v1/common_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  CreateSandboxRequestSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import {
  OwnSandConfigError as RootOwnSandConfigError,
  OwnSandCredentialError as RootOwnSandCredentialError,
} from "./index.ts";
import { ownsandError } from "./testing/fake-api.ts";
import { API_KEY, ORG, SANDBOX, setup } from "./testing/harness.ts";

const HOUR = 3_600_000;

const validCreate = {
  source: { baseImage: BaseImage.LINUX },
  resources: { vcpuCount: 2, memoryMib: 2048, diskGib: 10 },
  idleTtl: HOUR,
  maxTtl: 2 * HOUR,
};

/** A relay-only client that authenticates with an access token callback. */
function tokenSetup(accessToken: () => string | Promise<string>) {
  const h = setup();
  const client = new OwnSandClient({
    origin: h.api.origin,
    fetch: h.api.fetch,
    clock: h.clock,
    env: {},
    organizationId: ORG,
    webrtc: false,
    accessToken,
  });
  return { h, client };
}

/** Counts the calls of a callback that fails in the given way. */
function failing(result: () => string | Promise<string>) {
  const state = { calls: 0 };
  const callback = (): string | Promise<string> => {
    state.calls++;
    return result();
  };
  return { state, callback };
}

describe("a failing access token callback (local credential failure)", () => {
  const operations: [string, (client: OwnSandClient) => Promise<unknown>][] = [
    ["GetSandbox", (c) => c.sandbox(SANDBOX).get()],
    [
      "relay exec",
      (c) =>
        c
          .sandbox(SANDBOX)
          .exec({ command: ["true"] })
          .wait(),
    ],
    ["relay readFileBytes", (c) => c.sandbox(SANDBOX).readFileBytes("/data")],
    ["relay writeFile", (c) => c.sandbox(SANDBOX).writeFile("/f", "hello")],
  ];

  const failures: [string, () => string | Promise<string>, string][] = [
    ["an empty token", () => "", "accessToken returned no token"],
    ["a token with only spaces", () => "   ", "accessToken returned no token"],
    ["a token with only a tab", () => "\t", "accessToken returned no token"],
    [
      "a token with only a nonbreaking space",
      () => "\u00a0",
      "accessToken returned no token",
    ],
    [
      "a throwing callback",
      () => {
        throw new Error("token source unavailable");
      },
      "token source unavailable",
    ],
    [
      "a rejecting callback",
      () => Promise.reject(new Error("token source unavailable")),
      "token source unavailable",
    ],
  ];
  describe.each(failures)("%s", (_name, result, message) => {
    test.each(operations)(
      "ends %s at once with one callback call and no request",
      async (_op, run) => {
        const { state, callback } = failing(result);
        const { h, client } = tokenSetup(callback);
        const started = h.clock.now();
        const error: any = await h.clock.run(run(client)).catch((e) => e);
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(Code.Unknown);
        expect(error.cause).toBeInstanceOf(OwnSandCredentialError);
        expect(error.cause.message).toBe(message);
        expect(classifyFailure(error)).toBe(FailureClass.Terminal);
        expect(state.calls).toBe(1);
        expect(h.api.calls).toHaveLength(0);
        expect(h.clock.now() - started).toBeLessThan(1000);
      },
    );

    test("ends createSandbox after one callback call and one attempt", async () => {
      const { state, callback } = failing(result);
      const { h, client } = tokenSetup(callback);
      h.api.unary(SandboxService, "CreateSandbox", () => ({
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      }));
      const started = h.clock.now();
      const error = await h.clock
        .run(client.createSandbox(validCreate))
        .catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Unknown);
      expect(error.cause).toBeInstanceOf(OwnSandCredentialError);
      expect(error.cause.message).toBe(message);
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
      expect(state.calls).toBe(1);
      expect(h.api.calls).toHaveLength(0);
      expect(h.clock.now() - started).toBeLessThan(1000);
    });
  });

  describe.each([
    [
      "a throwing callback",
      (original: Error) => () => {
        throw original;
      },
    ],
    [
      "a rejecting callback",
      (original: Error) => () => Promise.reject(original),
    ],
  ])("the credential error of %s", (_name, make) => {
    test("keeps the callback message and the callback error as its cause, and sends no request", async () => {
      // The SDK holds no token when the callback fails, so the message and
      // the cause come from the callback unchanged (documented contract).
      const original = new Error("token source unavailable");
      const { state, callback } = failing(make(original));
      const { h, client } = tokenSetup(callback);
      const error: any = await h.clock
        .run(client.sandbox(SANDBOX).get())
        .catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      const credential = error.cause;
      expect(credential).toBeInstanceOf(OwnSandCredentialError);
      expect(credential.message).toBe("token source unavailable");
      expect(credential.cause).toBe(original);
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
      expect(state.calls).toBe(1);
      expect(h.api.calls).toHaveLength(0);
    });
  });

  test("exposes the credential error at the package root with the same class identity", async () => {
    expect(RootOwnSandCredentialError).toBe(OwnSandCredentialError);
    expect(RootOwnSandConfigError).toBe(OwnSandConfigError);
    expect(RootOwnSandCredentialError.prototype).toBeInstanceOf(
      RootOwnSandConfigError,
    );
    const { h, client } = tokenSetup(
      failing(() => Promise.reject(new Error("token source unavailable")))
        .callback,
    );
    const error: any = await h.clock
      .run(client.sandbox(SANDBOX).get())
      .catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.cause).toBeInstanceOf(RootOwnSandCredentialError);
    // Control: an unrelated configuration error is not a credential error.
    const config = new RootOwnSandConfigError("origin must not be empty");
    expect(config).toBeInstanceOf(RootOwnSandConfigError);
    expect(config).not.toBeInstanceOf(RootOwnSandCredentialError);
  });

  test("keeps the empty-token error an OwnSandConfigError", () => {
    expect(new OwnSandCredentialError("x")).toBeInstanceOf(OwnSandConfigError);
  });

  test("classifies a credential error as terminal, bare or as the cause of a Connect error", () => {
    const credential = new OwnSandCredentialError("no token");
    expect(classifyFailure(credential)).toBe(FailureClass.Terminal);
    expect(classifyFailure(ConnectError.from(credential))).toBe(
      FailureClass.Terminal,
    );
    // Controls: other local errors and wrapped transport failures retry.
    expect(classifyFailure(new Error("x"))).toBe(FailureClass.Interruption);
    expect(
      classifyFailure(ConnectError.from(new TypeError("fetch failed"))),
    ).toBe(FailureClass.Interruption);
  });

  test("still retries a real transport interruption of the call", async () => {
    let calls = 0;
    const callback = () => `token-${++calls}`;
    const { h, client } = tokenSetup(callback);
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw new ConnectError("restart", Code.Unavailable);
      return { sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING } };
    });
    await h.clock.run(client.createSandbox(validCreate));
    expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
  });

  test("leaves a working callback unaffected", async () => {
    const { h, client } = tokenSetup(() => "good-token");
    h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
    await client.sandbox(SANDBOX).get();
    expect(h.api.calls[0]!.headers.get("authorization")).toBe(
      "Bearer good-token",
    );
  });
});

/** Every text of an error and its cause chain: name, message and stack. */
function chainText(error: unknown): string {
  const parts: string[] = [];
  for (let e = error, i = 0; e instanceof Error && i < 10; i++) {
    parts.push(e.name, e.message, String(e.stack));
    e = e.cause;
  }
  return parts.join("\n");
}

describe("an access token that is no header value", () => {
  // Each value holds the sentinel parts on both sides of the bad character.
  const tokens: [string, string][] = [
    ["a line feed", "sentinel-head\nsentinel-tail"],
    ["a carriage return and line feed", "sentinel-head\r\nsentinel-tail"],
    ["a NUL", "sentinel-head\0sentinel-tail"],
    ["a space", "sentinel-head sentinel-tail"],
    ["a tab", "sentinel-head\tsentinel-tail"],
    ["a vertical tab", "sentinel-head\vsentinel-tail"],
    ["an ESC control character", "sentinel-head\u001bsentinel-tail"],
    ["a DEL control character", "sentinel-head\u007fsentinel-tail"],
    ["a C1 control character", "sentinel-head\u0085sentinel-tail"],
    ["a no-break space", "sentinel-head\u00a0sentinel-tail"],
    ["a character above Latin-1", "sentinel-head\u20acsentinel-tail"],
  ];

  test.each(tokens)(
    "with %s ends a unary call without a request and without the token in the error",
    async (_name, token) => {
      const { h, client } = tokenSetup(() => token);
      h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
      const error: any = await h.clock
        .run(client.sandbox(SANDBOX).get())
        .catch((e) => e);
      expect(error).toBeInstanceOf(Error);
      expect(error.message).toContain("accessToken returned an invalid token");
      const text = chainText(error);
      expect(text).not.toContain("sentinel");
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test.each(tokens)(
    "with %s ends a streaming call the same way",
    async (_name, token) => {
      const h = setup();
      const transport = createApiTransport({
        origin: h.api.origin,
        credential: { accessToken: () => token },
        organizationId: ORG,
        fetch: h.api.fetch,
        logger: undefined,
        activity: new ActivityRegistry(),
        now: () => 0,
      });
      h.api.stream(RelayService, "Exec", function* () {});
      const error: any = await transport
        .stream(
          RelayService.method.exec,
          undefined,
          undefined,
          undefined,
          (async function* () {
            yield create(RelayService.method.exec.input, {});
          })(),
        )
        .catch((e) => e);
      expect(error).toBeInstanceOf(Error);
      expect(chainText(error)).not.toContain("sentinel");
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test("ends createSandbox and a relay operation after one callback call", async () => {
    let calls = 0;
    const { h, client } = tokenSetup(() => {
      calls++;
      return "sentinel-head\nsentinel-tail";
    });
    const started = h.clock.now();
    const created: any = await h.clock
      .run(client.createSandbox(validCreate))
      .catch((e) => e);
    const read: any = await h.clock
      .run(client.sandbox(SANDBOX).readFileBytes("/data"))
      .catch((e) => e);
    expect(chainText(created)).not.toContain("sentinel");
    expect(chainText(read)).not.toContain("sentinel");
    expect(calls).toBe(2);
    expect(h.api.calls).toHaveLength(0);
    expect(h.clock.now() - started).toBeLessThan(1000);
  });

  test("keeps API key redaction", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw new ConnectError(`bad key ${API_KEY}`, Code.Unauthenticated);
    });
    const error: any = await h.client
      .sandbox(SANDBOX)
      .get()
      .catch((e) => e);
    expect(chainText(error)).not.toContain(API_KEY);
    expect(error.message).toContain("[redacted]");
  });

  test.each([
    ["leading spaces", "  sentinel-edge"],
    ["a leading line feed", "\nsentinel-edge"],
    ["a trailing space and line feed", "sentinel-edge \n"],
    ["both edges", " \r\n sentinel-edge \t\n"],
  ])(
    "sends a token with %s as the bare token and redacts it",
    async (_name, token) => {
      const { h, client } = tokenSetup(() => token);
      h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
        throw new ConnectError(
          `rejected   ${call.headers.get("authorization")}`,
          Code.Unauthenticated,
        );
      });
      const error: any = await client
        .sandbox(SANDBOX)
        .get()
        .catch((e) => e);
      expect(h.api.calls).toHaveLength(1);
      expect(h.api.calls[0]!.headers.get("authorization")).toBe(
        "Bearer sentinel-edge",
      );
      expect(error.code).toBe(Code.Unauthenticated);
      expect(error.rawMessage).toBe("rejected   Bearer [redacted]");
      expect(chainText(error)).not.toContain("sentinel-edge");
    },
  );

  test.each([
    ["a line break", "\nsentinel-head\nsentinel-tail \n"],
    ["a space", "  sentinel-head sentinel-tail \n"],
    ["a tab", "\t sentinel-head\tsentinel-tail\t"],
  ])(
    "still rejects a token whose interior holds %s after edge whitespace",
    async (_name, token) => {
      const { h, client } = tokenSetup(() => token);
      const error: any = await h.clock
        .run(client.sandbox(SANDBOX).get())
        .catch((e) => e);
      expect(error.message).toContain("accessToken returned an invalid token");
      expect(chainText(error)).not.toContain("sentinel");
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
      expect(h.api.calls).toHaveLength(0);
    },
  );
});

const KEY = "sentinel-key-0123456789";

describe("redactError keeps the classification of a rebuilt Connect error", () => {
  function leaky(code = Code.Unknown) {
    const nested = new Error(`nested diagnostic ${KEY}`);
    const cause = new Error(`adapter diagnostic ${KEY}`, { cause: nested });
    const error = new ConnectError(
      `adapter diagnostic ${KEY}`,
      code,
      { "x-trace": "abc" },
      undefined,
      cause,
    );
    return { error, cause };
  }

  test("a transport failure with a cause stays an interruption, also with code unknown", () => {
    const { error, cause } = leaky();
    expect(classifyFailure(error)).toBe(FailureClass.Interruption);
    const redacted = redactError(error, [KEY]) as ConnectError;
    expect(redacted).not.toBe(error);
    expect(redacted).toBeInstanceOf(ConnectError);
    expect(classifyFailure(redacted)).toBe(FailureClass.Interruption);
    expect(redacted.code).toBe(Code.Unknown);
    expect(redacted.rawMessage).toBe("adapter diagnostic [redacted]");
    // The replacement cause is generic and holds no reference to the
    // original cause or to the secret.
    expect(redacted.cause).toBeInstanceOf(Error);
    expect(redacted.cause).not.toBeInstanceOf(ConnectError);
    expect(redacted.cause).not.toBe(cause);
    expect((redacted.cause as Error).message).toBe("transport failure");
    expect((redacted.cause as Error).cause).toBeUndefined();
    expect(chainText(redacted)).not.toContain(KEY);
    // The input stays as it was.
    expect(error.cause).toBe(cause);
    expect(error.rawMessage).toContain(KEY);
  });

  test("keeps metadata and details", () => {
    const { error } = leaky(Code.Unavailable);
    error.details = [];
    const redacted = redactError(error, [KEY]) as ConnectError;
    expect(redacted.metadata.get("x-trace")).toBe("abc");
    expect(redacted.details).toBe(error.details);
    expect(redacted.code).toBe(Code.Unavailable);
    expect(classifyFailure(redacted)).toBe(FailureClass.Interruption);
  });

  test("a cause-free error stays terminal and keeps its identity when clean", () => {
    const bare = new ConnectError(`rejected ${KEY}`, Code.Unknown);
    expect(classifyFailure(bare)).toBe(FailureClass.Terminal);
    const redacted = redactError(bare, [KEY]) as ConnectError;
    expect(redacted.cause).toBeUndefined();
    expect(classifyFailure(redacted)).toBe(FailureClass.Terminal);
    const clean = new ConnectError("request rejected", Code.Unknown);
    expect(redactError(clean, [KEY])).toBe(clean);
    const plain = new Error("request rejected");
    expect(redactError(plain, [KEY])).toBe(plain);
  });

  test("keeps the original cause when there is no redaction secret", () => {
    const { error } = leaky();
    expect(redactError(error, [])).toBe(error);
    expect(redactError(error, [""])).toBe(error);
  });

  test("a Connect error as cause is not kept and the code decides", () => {
    const inner = new ConnectError(`inner ${KEY}`, Code.Unavailable);
    const outer = new ConnectError(
      "request unavailable",
      Code.Unavailable,
      undefined,
      undefined,
      inner,
    );
    const redacted = redactError(outer, [KEY]) as ConnectError;
    expect(redacted.cause).toBeUndefined();
    expect(classifyFailure(redacted)).toBe(classifyFailure(outer));
    expect(classifyFailure(redacted)).toBe(FailureClass.Unavailable);
    expect(outer.cause).toBe(inner);
  });

  test("a plain error drops its original cause when the message is clean", () => {
    const { cause } = leaky();
    const error = new TypeError("adapter failed", { cause });
    const redacted = redactError(error, [KEY]) as Error;
    expect(redacted).toBeInstanceOf(OwnSandError);
    expect(redacted.name).toBe(error.name);
    expect(redacted.message).toBe(error.message);
    expect(redacted.cause).toBeUndefined();
    expect(classifyFailure(redacted)).toBe(FailureClass.Interruption);
    expect(chainText(redacted)).not.toContain(KEY);
    expect(error.cause).toBe(cause);
  });

  test("a redacted credential failure never becomes retryable", () => {
    const diagnostic = new Error(`token source diagnostic ${KEY}`);
    const credential = new OwnSandCredentialError(`token source ${KEY}`, {
      cause: diagnostic,
    });
    const wrapped = new ConnectError(
      "token source unavailable",
      Code.Unknown,
      undefined,
      undefined,
      credential,
    );
    expect(classifyFailure(wrapped)).toBe(FailureClass.Terminal);
    const redacted = redactError(wrapped, [KEY]) as ConnectError;
    expect(redacted.cause).toBeInstanceOf(OwnSandCredentialError);
    expect(redacted.cause).not.toBe(credential);
    expect((redacted.cause as Error).message).toBe("token source [redacted]");
    expect((redacted.cause as Error).cause).toBeUndefined();
    expect(classifyFailure(redacted)).toBe(FailureClass.Terminal);
    expect(chainText(redacted)).not.toContain(KEY);
    expect(credential.cause).toBe(diagnostic);
    // A bare credential error keeps its class when its message changes.
    const bare = redactError(credential, [KEY]);
    expect(bare).toBeInstanceOf(OwnSandCredentialError);
    expect(classifyFailure(bare)).toBe(FailureClass.Terminal);
  });
});

describe("transport failures keep their classification through the client redaction", () => {
  const protoHeaders = (type: string) => ({ "content-type": type });
  const failingBody = (error = new Error(`body failure ${KEY}`)) =>
    new ReadableStream<Uint8Array>({
      start(controller) {
        controller.error(error);
      },
    });
  const cleanFailure = () => {
    const nested = new Error(`nested diagnostic ${KEY}`);
    const diagnostic = new Error(`adapter diagnostic ${KEY}`, {
      cause: nested,
    });
    return new ConnectError(
      "transport interrupted",
      Code.Unknown,
      { "x-trace": "adapter" },
      undefined,
      diagnostic,
    );
  };
  const expectSafeInterruption = (error: unknown, original: ConnectError) => {
    expect(error).toBeInstanceOf(ConnectError);
    expect(error).not.toBe(original);
    const result = error as ConnectError;
    expect(result.rawMessage).toBe("transport interrupted");
    expect(result.code).toBe(Code.Unknown);
    expect(result.metadata.get("x-trace")).toBe("adapter");
    expect(result.details).toBe(original.details);
    expect(result.cause).toBeInstanceOf(Error);
    expect(result.cause).not.toBe(original.cause);
    expect((result.cause as Error).message).toBe("transport failure");
    expect((result.cause as Error).cause).toBeUndefined();
    expect(chainText(result)).not.toContain(KEY);
    expect(chainText(original)).toContain(KEY);
    expect(classifyFailure(result)).toBe(FailureClass.Interruption);
  };
  // The adapter fails with a plain error, or with a Connect error that
  // already wraps the original error as its cause (a Connect-aware adapter).
  const failures: [string, () => Error][] = [
    ["a plain error", () => new Error(`adapter diagnostic ${KEY}`)],
    [
      "a Connect error with a cause",
      () => ConnectError.from(new Error(`adapter diagnostic ${KEY}`)),
    ],
  ];
  const credentials = [
    ["an API key", { apiKey: KEY }],
    ["an access token", { accessToken: () => KEY }],
  ] as const;

  describe.each(credentials)("with %s", (_name, credential) => {
    const transportOf = (fetch: typeof globalThis.fetch) =>
      createApiTransport({
        origin: setup().api.origin,
        credential,
        organizationId: ORG,
        fetch,
        logger: undefined,
        activity: new ActivityRegistry(),
        now: () => 0,
      });
    const unary = (transport: ReturnType<typeof transportOf>) =>
      transport.unary(
        SandboxService.method.getSandbox,
        undefined,
        undefined,
        undefined,
        { sandboxId: SANDBOX },
      );
    const stream = (transport: ReturnType<typeof transportOf>) =>
      transport.stream(
        RelayService.method.exec,
        undefined,
        undefined,
        undefined,
        (async function* () {
          yield create(RelayService.method.exec.input, {});
        })(),
      );

    test.each(failures)(
      "unary: a failed fetch (%s) stays an interruption without the secret",
      async (_kind, fail) => {
        const transport = transportOf(async () => {
          throw fail();
        });
        const error: any = await unary(transport).catch((e) => e);
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.message).toContain("[redacted]");
        expect(chainText(error)).not.toContain(KEY);
        expect(error.cause).toBeDefined();
        expect(classifyFailure(error)).toBe(FailureClass.Interruption);
      },
    );

    test("unary: a clean outer message still replaces the diagnostic cause", async () => {
      const original = cleanFailure();
      const transport = transportOf(async () => {
        throw original;
      });
      const error = await unary(transport).catch((e: unknown) => e);
      expectSafeInterruption(error, original);
    });

    test("unary: a failed response body read stays an interruption without the secret", async () => {
      const transport = transportOf(
        async () =>
          new Response(failingBody(), {
            status: 200,
            headers: protoHeaders("application/proto"),
          }),
      );
      const error: any = await unary(transport).catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(chainText(error)).not.toContain(KEY);
      expect(classifyFailure(error)).toBe(FailureClass.Interruption);
    });

    test.each(failures)(
      "stream: a failed fetch (%s) stays an interruption without the secret",
      async (_kind, fail) => {
        const transport = transportOf(async () => {
          throw fail();
        });
        const error: any = await stream(transport).catch((e) => e);
        expect(error).toBeInstanceOf(ConnectError);
        expect(chainText(error)).not.toContain(KEY);
        expect(classifyFailure(error)).toBe(FailureClass.Interruption);
      },
    );

    test.each(["plain error", "clean outer message"])(
      "stream: a failed response body read (%s) stays an interruption without the secret",
      async (kind) => {
        const original =
          kind === "clean outer message" ? cleanFailure() : undefined;
        const transport = transportOf(
          async () =>
            new Response(failingBody(original), {
              status: 200,
              headers: protoHeaders("application/connect+proto"),
            }),
        );
        const res = await stream(transport);
        const error: any = await (async () => {
          try {
            for await (const _ of res.message) {
              // Drain until the stream error.
            }
          } catch (e) {
            return e;
          }
          return undefined;
        })();
        expect(error).toBeInstanceOf(ConnectError);
        expect(chainText(error)).not.toContain(KEY);
        expect(classifyFailure(error)).toBe(FailureClass.Interruption);
        if (original !== undefined) {
          expectSafeInterruption(error, original);
        }
      },
    );
  });

  const credentialsAndFailures = credentials.flatMap(([name, credential]) =>
    failures.map(([kind, fail]) => [name, kind, credential, fail] as const),
  );
  test.each(credentialsAndFailures)(
    "createSandbox with %s retries a one-off adapter failure (%s) with the same idempotency key",
    async (_name, _kind, credential, fail) => {
      const h = setup();
      let failed = 0;
      // Idempotency keys observed at the fetch boundary, including the
      // attempt that the adapter drops before it reaches the fake API.
      const keys: string[] = [];
      const client = new OwnSandClient({
        origin: h.api.origin,
        ...credential,
        organizationId: ORG,
        clock: h.clock,
        webrtc: false,
        env: {},
        fetch: async (input, init) => {
          const url = typeof input === "string" ? input : String(input);
          if (url.endsWith("/CreateSandbox")) {
            if (!(init?.body instanceof Uint8Array)) {
              throw new Error("expected a binary unary request body");
            }
            keys.push(
              fromBinary(CreateSandboxRequestSchema, init.body).idempotencyKey,
            );
            if (failed++ === 0) {
              throw fail();
            }
          }
          return h.api.fetch(input, init);
        },
      });
      h.api.unary(SandboxService, "CreateSandbox", () => ({
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      }));
      const sandbox = await h.clock.run(client.createSandbox(validCreate));
      expect(sandbox.sandboxId).toBe(SANDBOX);
      expect(failed).toBe(2);
      expect(keys).toHaveLength(2);
      expect(keys[0]).not.toBe("");
      expect(keys[1]).toBe(keys[0]);
      expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
    },
  );

  test.each(failures)(
    "createSandbox ends after its attempts when every adapter call fails (%s), without the secret",
    async (_kind, fail) => {
      const h = setup();
      // Idempotency keys observed at the fetch boundary, one per attempt.
      const keys: string[] = [];
      const client = new OwnSandClient({
        origin: h.api.origin,
        apiKey: KEY,
        organizationId: ORG,
        clock: h.clock,
        webrtc: false,
        env: {},
        fetch: async (input, init) => {
          const url = typeof input === "string" ? input : String(input);
          if (url.endsWith("/CreateSandbox")) {
            if (!(init?.body instanceof Uint8Array)) {
              throw new Error("expected a binary unary request body");
            }
            keys.push(
              fromBinary(CreateSandboxRequestSchema, init.body).idempotencyKey,
            );
          }
          throw fail();
        },
      });
      const startedAt = h.clock.now();
      const error: any = await h.clock
        .run(client.createSandbox(validCreate))
        .catch((e) => e);
      // The create retries the interruption instead of returning the first
      // failure, and stops within the 60 second retry window.
      expect(keys.length).toBeGreaterThan(1);
      expect(keys[0]).not.toBe("");
      expect(new Set(keys)).toEqual(new Set([keys[0]]));
      expect(h.clock.now() - startedAt).toBeLessThanOrEqual(60_000);
      expect(chainText(error)).not.toContain(KEY);
      expect(classifyFailure(error)).toBe(FailureClass.Interruption);
    },
  );
});

describe("a Connect error whose optional cause cannot be read", () => {
  /** A Connect error whose `cause` accessor throws, like a hostile adapter. */
  function unreadableCause(code: Code, message: string) {
    const error = new ConnectError(message, code, { "x-trace": "adapter" });
    Object.defineProperty(error, "cause", {
      get() {
        throw new Error(`cause accessor failed ${KEY}`);
      },
    });
    return error;
  }
  const transportOf = (fetch: typeof globalThis.fetch) =>
    createApiTransport({
      origin: setup().api.origin,
      credential: { apiKey: KEY },
      organizationId: ORG,
      fetch,
      logger: undefined,
      activity: new ActivityRegistry(),
      now: () => 0,
    });
  const getSandbox = (fetch: typeof globalThis.fetch) =>
    transportOf(fetch)
      .unary(
        SandboxService.method.getSandbox,
        undefined,
        undefined,
        undefined,
        { sandboxId: SANDBOX },
      )
      .catch((e: unknown) => e);

  test("keeps the code, the redacted message and the metadata, and drops the cause", async () => {
    const original = unreadableCause(
      Code.PermissionDenied,
      `denied for ${KEY}`,
    );
    const error = (await getSandbox(async () => {
      throw original;
    })) as ConnectError;
    expect(error).toBeInstanceOf(ConnectError);
    // Compared as booleans: the matcher would read the hostile accessor.
    expect(error === original).toBe(false);
    expect(error.code).toBe(Code.PermissionDenied);
    expect(error.rawMessage).toBe("denied for [redacted]");
    expect(error.metadata.get("x-trace")).toBe("adapter");
    expect(error.details).toEqual([]);
    expect(error.cause).toBeUndefined();
    expect(classifyFailure(error)).toBe(FailureClass.Terminal);
  });

  test("rebuilds the error even when the message needs no redaction", () => {
    const original = unreadableCause(Code.PermissionDenied, "denied");
    const redacted = redactError(original, [KEY]) as ConnectError;
    expect(redacted === original).toBe(false);
    expect(redacted.code).toBe(Code.PermissionDenied);
    expect(redacted.rawMessage).toBe("denied");
    expect(redacted.cause).toBeUndefined();
  });

  test("rebuilds a plain error with an unreadable cause as an OwnSandError", () => {
    const original = new Error("plain failure");
    Object.defineProperty(original, "cause", {
      get() {
        throw new Error("nope");
      },
    });
    const redacted = redactError(original, [KEY]);
    expect(redacted === original).toBe(false);
    expect(redacted).toBeInstanceOf(OwnSandError);
    expect((redacted as Error).message).toBe("plain failure");
  });

  test("a readable cause still keeps its transport classification", async () => {
    const original = new ConnectError(
      `transport ${KEY}`,
      Code.Unknown,
      undefined,
      undefined,
      new Error(`adapter ${KEY}`),
    );
    const error = (await getSandbox(async () => {
      throw original;
    })) as ConnectError;
    expect(error.rawMessage).toBe("transport [redacted]");
    expect((error.cause as Error).message).toBe("transport failure");
    expect(classifyFailure(error)).toBe(FailureClass.Interruption);
  });

  test("a non-Connect failure is still wrapped as a redacted interruption", async () => {
    const error = (await getSandbox(async () => {
      throw new Error(`plain ${KEY}`);
    })) as ConnectError;
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.message).toContain("[redacted]");
    expect(classifyFailure(error)).toBe(FailureClass.Interruption);
  });
});

describe("structured error details", () => {
  const TOKEN = "sentinel-detail-token";

  /** A rejection whose message and ErrorDetail echo the request credential. */
  function echo(authorization: string | null): ConnectError {
    return ownsandError(Code.PermissionDenied, `denied ${authorization}`, {
      retryAfterMs: 1500,
      sessionEndReason: SessionEndReason.GRANT_INVALID,
    });
  }

  /** Everything that a caller can read from the details of an error. */
  function detailText(error: ConnectError): string {
    return JSON.stringify(
      error.details.map((d) =>
        "desc" in d
          ? [d.desc.typeName, d.value]
          : [d.type, Buffer.from(d.value).toString("latin1"), d.debug],
      ),
      (_key, value) => (typeof value === "bigint" ? String(value) : value),
    );
  }

  const clients = [
    [
      "an API key",
      API_KEY,
      () => {
        const h = setup();
        return { h, client: h.client };
      },
    ],
    ["an access token", TOKEN, () => tokenSetup(() => TOKEN)],
  ] as const;

  function expectRedactedDetail(error: any, secret: string) {
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.PermissionDenied);
    expect(detailText(error)).not.toContain(secret);
    expect(errorDetailOf(error)).toMatchObject({
      code: Code.PermissionDenied,
      message: "denied Bearer [redacted]",
      retryAfter: { seconds: 1n, nanos: 500_000_000 },
      sessionEndReason: SessionEndReason.GRANT_INVALID,
      billingReason: BillingReason.UNSPECIFIED,
    });
  }

  test.each(clients)(
    "redacts %s from the detail of a unary error",
    async (_name, secret, start) => {
      const { h, client } = start();
      h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
        throw echo(call.headers.get("authorization"));
      });
      const error = await client
        .sandbox(SANDBOX)
        .get()
        .catch((e) => e);
      expectRedactedDetail(error, secret);
    },
  );

  test.each(clients)(
    "redacts %s from the detail of a stream failure",
    async (_name, secret, start) => {
      const { h, client } = start();
      h.api.stream(RelayService, "Exec", function* (_req, call) {
        throw echo(call.headers.get("authorization"));
      });
      const error = await h.clock
        .run(
          client
            .sandbox(SANDBOX)
            .exec({ command: ["x"] })
            .wait(),
        )
        .catch((e) => e);
      expectRedactedDetail(error, secret);
    },
  );

  test("redacts a detail also when the error message is clean", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw new ConnectError("denied", Code.PermissionDenied, undefined, [
        {
          desc: ErrorDetailSchema,
          value: { code: Code.PermissionDenied, message: `key ${API_KEY}` },
        },
      ]);
    });
    const error: any = await h.client
      .sandbox(SANDBOX)
      .get()
      .catch((e) => e);
    expect(error.rawMessage).toBe("denied");
    expect(detailText(error)).not.toContain(API_KEY);
    expect(errorDetailOf(error)?.message).toBe("key [redacted]");
  });

  /** An ErrorDetail as the Connect client parses it from the wire. */
  function wireDetail(message: string, debug?: string) {
    return {
      type: ErrorDetailSchema.typeName,
      value: toBinary(
        ErrorDetailSchema,
        create(ErrorDetailSchema, { message }),
      ),
      ...(debug === undefined ? {} : { debug: { message: debug } }),
    };
  }

  function withDetails(details: ConnectError["details"]): ConnectError {
    const error = new ConnectError("denied", Code.PermissionDenied);
    error.details = details;
    return error;
  }

  test("keeps an error whose details hold no secret", () => {
    const error = withDetails([wireDetail("quota", "quota")]);
    expect(redactError(error, [KEY])).toBe(error);
  });

  test("removes the debug copy of a secret", () => {
    const redacted = redactError(
      withDetails([wireDetail("quota", `key ${KEY}`)]),
      [KEY],
    ) as ConnectError;
    expect(detailText(redacted)).not.toContain(KEY);
    expect(errorDetailOf(redacted)?.message).toBe("quota");
  });

  test("drops only a detail of another type that holds the secret", () => {
    const clean = { type: "google.rpc.ErrorInfo", value: Uint8Array.of(1) };
    const leaky = {
      type: "google.rpc.DebugInfo",
      value: new TextEncoder().encode(`key ${KEY}`),
    };
    const redacted = redactError(withDetails([leaky, clean]), [
      KEY,
    ]) as ConnectError;
    expect(redacted.details).toEqual([clean]);
  });
});

describe("credentials in Connect error metadata", () => {
  const SECRET = "osk_SECRET123";
  const OTHER = "osk_OTHER456";

  /** A client whose control plane rejects every call with these headers. */
  function rejecting(
    credential: { apiKey: string } | { accessToken: () => string },
    headers: (authorization: string) => Record<string, string>,
  ) {
    return new OwnSandClient({
      origin: "https://api.test",
      organizationId: "org_1",
      webrtc: false,
      env: {},
      ...credential,
      fetch: async (input, init) => {
        const request = new Request(input, init);
        return new Response(
          JSON.stringify({
            code: "permission_denied",
            message: "not allowed",
          }),
          {
            status: 403,
            headers: {
              "content-type": "application/json",
              ...headers(request.headers.get("authorization")!),
            },
          },
        );
      },
    });
  }

  const list = async (client: OwnSandClient): Promise<ConnectError> => {
    const error = await client.sandboxes
      .listSandboxes({ organizationId: "org_1" })
      .catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ConnectError);
    return error as ConnectError;
  };

  const metadataText = (error: ConnectError) =>
    [...error.metadata].map(([name, value]) => `${name}: ${value}`).join("\n");

  test.each([
    ["an API key", { apiKey: SECRET }],
    ["a padded API key", { apiKey: `  ${SECRET}  ` }],
    ["an access token", { accessToken: () => SECRET }],
    ["a padded access token", { accessToken: () => `  ${SECRET}\n` }],
  ])(
    "removes %s that response headers echo in a unary error",
    async (_name, credential) => {
      const client = rejecting(credential, (authorization) => ({
        "x-echo-authorization": authorization,
        "x-echo-bare": authorization.slice("Bearer ".length),
        [`x-${SECRET}`]: "name",
        "x-trace": "abc",
      }));
      const error = await list(client);
      expect(error.code).toBe(Code.PermissionDenied);
      expect(error.message).toBe("[permission_denied] not allowed");
      expect(metadataText(error).toLowerCase()).not.toContain(
        SECRET.toLowerCase(),
      );
      expect(error.metadata.get("x-echo-authorization")).toBe(
        "Bearer [redacted]",
      );
      expect(error.metadata.get("x-echo-bare")).toBe("[redacted]");
      expect(error.metadata.get("x-trace")).toBe("abc");
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
    },
  );

  test("keeps metadata that holds no credential of the request", async () => {
    const client = rejecting({ apiKey: SECRET }, () => ({
      "x-echo-authorization": `Bearer ${OTHER}`,
      "x-trace": "abc",
    }));
    const error = await list(client);
    expect(error.metadata.get("x-echo-authorization")).toBe(`Bearer ${OTHER}`);
    expect(error.metadata.get("x-trace")).toBe("abc");
    expect(classifyFailure(error)).toBe(FailureClass.Terminal);
  });

  /** A stream whose end-of-stream message carries the error and its metadata. */
  function failingStream(authorization: string): Response {
    const data = new TextEncoder().encode(
      JSON.stringify({
        error: { code: "permission_denied", message: "denied" },
        metadata: {
          "x-echo-authorization": [authorization],
          "x-trace": ["abc"],
        },
      }),
    );
    // Flag 2 marks the end-of-stream message of the Connect protocol.
    const envelope = new Uint8Array(5 + data.length);
    envelope[0] = 2;
    new DataView(envelope.buffer).setUint32(1, data.length);
    envelope.set(data, 5);
    return new Response(envelope, {
      status: 200,
      headers: { "content-type": "application/connect+proto" },
    });
  }

  test.each([
    ["an API key", { apiKey: SECRET }],
    ["an access token", { accessToken: () => SECRET }],
  ])(
    "removes %s from the metadata of a stream failure",
    async (_name, credential) => {
      const client = new OwnSandClient({
        origin: "https://api.test",
        organizationId: "org_1",
        webrtc: false,
        env: {},
        ...credential,
        fetch: async (input, init) =>
          failingStream(new Request(input, init).headers.get("authorization")!),
      });
      const error: any = await (async () => {
        try {
          for await (const _ of client.relay.exec({})) {
            // Drain until the stream error.
          }
        } catch (e) {
          return e;
        }
        return undefined;
      })();
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.PermissionDenied);
      expect(metadataText(error)).not.toContain(SECRET);
      expect(error.metadata.get("x-echo-authorization")).toBe(
        "Bearer [redacted]",
      );
      expect(error.metadata.get("x-trace")).toBe("abc");
      expect(classifyFailure(error)).toBe(FailureClass.Terminal);
    },
  );

  test("rebuilds an error whose metadata alone holds the secret", () => {
    const error = new ConnectError("denied", Code.PermissionDenied, {
      "x-echo": `Bearer ${KEY}`,
    });
    const redacted = redactError(error, [KEY]) as ConnectError;
    expect(redacted).not.toBe(error);
    expect(redacted.metadata.get("x-echo")).toBe("Bearer [redacted]");
    expect(error.metadata.get("x-echo")).toBe(`Bearer ${KEY}`);
  });

  test("keeps the identity of an error with clean metadata", () => {
    const error = new ConnectError("permission denied", Code.PermissionDenied, {
      "x-trace": "abc",
    });
    expect(redactError(error, [SECRET])).toBe(error);
  });
});
