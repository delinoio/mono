// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { runInNewContext } from "node:vm";
import { describe, expect, test } from "@rstest/core";
import { SandRunClient } from "./client.ts";
import { redactError } from "./errors.ts";

const ORIGIN = "https://sandrun.test";
const ORG = "0190a1b2-0000-7000-8000-000000000001";
const token = "secret-unreadable-name-token";

/** Defines a `name` accessor that throws on the error. */
function withUnreadableName<T extends Error>(error: T): T {
  Object.defineProperty(error, "name", {
    configurable: true,
    get() {
      throw new Error(`name getter failed: ${token}`);
    },
  });
  return error;
}

/** Calls one of the three transport paths with a `fetch` that fails. */
const PATHS = {
  unary: {
    fetch: (failure: Error) => async (): Promise<Response> => {
      throw failure;
    },
    run: (client: SandRunClient): Promise<unknown> =>
      client.organizations.getOrganization({ organizationId: ORG }),
  },
  "stream open": {
    fetch: (failure: Error) => async (): Promise<Response> => {
      throw failure;
    },
    run: (client: SandRunClient): Promise<unknown> =>
      client.work
        .watchQueue({ organizationId: ORG })
        [Symbol.asyncIterator]()
        .next(),
  },
  "stream read": {
    fetch: (failure: Error) => async (): Promise<Response> =>
      new Response(
        new ReadableStream<Uint8Array>({
          pull(controller) {
            controller.error(failure);
          },
        }),
        { headers: { "Content-Type": "application/connect+proto" } },
      ),
    run: (client: SandRunClient): Promise<unknown> =>
      client.work
        .watchQueue({ organizationId: ORG })
        [Symbol.asyncIterator]()
        .next(),
  },
};

async function callerError(
  path: keyof typeof PATHS,
  failure: Error,
): Promise<ConnectError> {
  const client = new SandRunClient({
    origin: ORIGIN,
    fetch: PATHS[path].fetch(failure),
    token,
  });
  const error = await PATHS[path].run(client).then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return error as ConnectError;
}

describe.each(["unary", "stream open", "stream read"] as const)(
  "a transport failure with an unreadable name (%s)",
  (path) => {
    test("keeps the original diagnostic of an Error", async () => {
      const error = await callerError(
        path,
        withUnreadableName(new Error("connection reset by peer")),
      );

      expect(error.code).toBe(Code.Unknown);
      expect(error.rawMessage).toBe("connection reset by peer");
      expect((error.cause as Error).name).toBe("Error");
    });

    test("keeps the sanitized diagnostics of an AggregateError", async () => {
      const failure = withUnreadableName(
        new AggregateError(
          [new Error(`IPv4 attempt with ${token}`), "IPv6 attempt"],
          `all attempts failed with ${token}`,
        ),
      );

      const error = await callerError(path, failure);

      expect(error.rawMessage).toBe("all attempts failed with [redacted]");
      const cause = error.cause as AggregateError;
      expect(cause).toBeInstanceOf(AggregateError);
      expect(cause.name).toBe("AggregateError");
      expect(cause.errors.map(String)).toEqual([
        "Error: IPv4 attempt with [redacted]",
        "IPv6 attempt",
      ]);
    });

    test("keeps the diagnostic of an error from another realm", async () => {
      const failure = withUnreadableName(
        runInNewContext("new Error('foreign connection reset')") as Error,
      );

      const error = await callerError(path, failure);

      expect(error.rawMessage).toBe("Error: foreign connection reset");
    });
  },
);

test("shadows a throwing name accessor of the error class", () => {
  class Hostile extends Error {
    override get name(): string {
      throw new Error(token);
    }
  }

  const copy = redactError(new Hostile("refused"), [token]) as Error;

  expect(copy).toBeInstanceOf(Hostile);
  expect(copy.name).toBe("Error");
  expect(copy.message).toBe("refused");
});

test("keeps a DOMException subclass whose name cannot be read", () => {
  class Hostile extends DOMException {
    override get name(): string {
      throw new Error(token);
    }
  }

  const copy = redactError(new Hostile(`refused ${token}`), [
    token,
  ]) as DOMException;

  expect(copy).toBeInstanceOf(DOMException);
  expect(copy.name).toBe("Error");
  expect(copy.message).toBe("refused [redacted]");
});

test("keeps the code of a Connect error whose name cannot be read", () => {
  const failure = withUnreadableName(
    new ConnectError("denied", Code.PermissionDenied),
  );

  const copy = redactError(failure, [token]) as ConnectError;

  expect(copy.name).toBe("ConnectError");
  expect(copy.code).toBe(Code.PermissionDenied);
  expect(copy.rawMessage).toBe("denied");
});

test("keeps nested errors whose name cannot be read", () => {
  const nested = withUnreadableName(new Error(`nested ${token}`));
  const entry = withUnreadableName(new Error("entry"));
  const outer = new AggregateError([entry], "outer", { cause: nested });

  const copy = redactError(outer, [token]) as AggregateError;

  expect((copy.cause as Error).message).toBe("nested [redacted]");
  expect(copy.errors.map(String)).toEqual(["Error: entry"]);
});
