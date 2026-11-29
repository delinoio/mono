// SPDX-License-Identifier: Apache-2.0
import { Code, type Transport } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import { ActivityRegistry, resolveRelayOrigin } from "./connection.ts";
import { RelayClients } from "./relay/clients.ts";
import { GrantKeeper, RelayCallKind } from "./relay/grant.ts";
import { RelayOperationKind } from "@delino/ownsand-protos/v1/common_pb";
import type { WriteFileRequest } from "@delino/ownsand-protos/v1/data_frame_pb";
import { DataPathService } from "@delino/ownsand-protos/v1/data_path_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  API_KEY,
  attachMsg,
  ev,
  execMsg,
  file,
  type Harness,
  ORG,
  SANDBOX,
  setup,
} from "./testing/harness.ts";
import { UuidV7Generator } from "./uuidv7.ts";

const API_ORIGIN = "https://ownsand.api.test";
const RELAY_ORIGIN = "https://ownsand-relay.api.test";
const OTHER_RELAY_ORIGIN = "https://ownsand-relay-2.api.test";
const EXEC_ID = "0192f4b6-7c3a-7def-8abc-0123456789ac";
const GRANT_HEADER = "ownsand-relay-grant-id";

/**
 * Replaces the harness's `AuthorizeRelay` fake: grant `n` (from 1) carries
 * `origins[n - 1]` as its relay origin, or the last entry after the list.
 */
function authorizeWithOrigins(
  h: Harness,
  origins: readonly string[],
  expiresInSeconds = 900n,
): void {
  h.api.unary(DataPathService, "AuthorizeRelay", (_req, call) => ({
    grantId: `grant-${call.index + 1}`,
    expiresIn: { seconds: expiresInSeconds },
    relayOrigin: origins[Math.min(call.index, origins.length - 1)],
  }));
}

function acknowledge(req: WriteFileRequest) {
  return {
    writeId: req.writeId,
    offset: req.offset,
    length: BigInt(req.data.length),
    finished: true,
    sizeBytes: req.finish?.sizeBytes ?? 0n,
  };
}

/** Fakes every relay RPC with a short successful call. */
function fakeRelay(h: Harness): void {
  h.api.stream(RelayService, "Exec", function* () {
    yield execMsg(ev.accepted());
    yield execMsg(ev.started());
    yield execMsg(ev.exited(0));
  });
  h.api.stream(RelayService, "AttachExec", function* () {
    yield attachMsg(ev.accepted());
    yield attachMsg(ev.exited(0));
  });
  h.api.stream(RelayService, "ReadFile", function* () {
    yield file.accepted();
    yield file.chunk(0, "hello");
    yield file.end(5);
  });
  h.api.unary(RelayService, "WriteFile", (req) => acknowledge(req));
}

enum RelayRpc {
  Exec = "Exec",
  AttachExec = "AttachExec",
  ReadFile = "ReadFile",
  WriteFile = "WriteFile",
}

/** Runs one operation that makes one call of `rpc`. */
async function runOperation(h: Harness, rpc: RelayRpc): Promise<unknown> {
  const sandbox = h.client.sandbox(SANDBOX);
  switch (rpc) {
    case RelayRpc.Exec:
      return h.clock.run(sandbox.exec({ command: ["x"] }).wait());
    case RelayRpc.AttachExec:
      return h.clock.run(sandbox.attachExec(EXEC_ID).wait());
    case RelayRpc.ReadFile:
      return h.clock.run(sandbox.readFileBytes("/f"));
    case RelayRpc.WriteFile:
      return h.clock.run(sandbox.writeFile("/f", "hello"));
  }
}

const RELAY_RPCS = [
  RelayRpc.Exec,
  RelayRpc.AttachExec,
  RelayRpc.ReadFile,
  RelayRpc.WriteFile,
];

describe("relay origin of a grant", () => {
  test.each(RELAY_RPCS)(
    "%s goes to the relay origin of the grant with the credential",
    async (rpc) => {
      const h = setup();
      // A noncanonical spelling: the SDK uses the canonical origin.
      authorizeWithOrigins(h, ["HTTPS://OwnSand-Relay.API.test:443/"]);
      fakeRelay(h);

      await runOperation(h, rpc);

      const auths = h.api.callsOf("AuthorizeRelay");
      expect(auths).toHaveLength(1);
      expect(auths[0]?.origin).toBe(API_ORIGIN);
      const calls = h.api.callsOf(rpc);
      expect(calls).toHaveLength(1);
      expect(calls[0]?.origin).toBe(RELAY_ORIGIN);
      expect(calls[0]?.headers.get(GRANT_HEADER)).toBe("grant-1");
      expect(calls[0]?.headers.get("authorization")).toBe(`Bearer ${API_KEY}`);
    },
  );

  test.each(RELAY_RPCS)(
    "%s goes to the API origin when the relay origin is empty",
    async (rpc) => {
      const h = setup();
      authorizeWithOrigins(h, [""]);
      fakeRelay(h);

      await runOperation(h, rpc);

      const calls = h.api.callsOf(rpc);
      expect(calls).toHaveLength(1);
      expect(calls[0]?.origin).toBe(API_ORIGIN);
      expect(calls[0]?.headers.get(GRANT_HEADER)).toBe("grant-1");
    },
  );

  test("a renewal with another relay origin moves the next stream there", async () => {
    const h = setup();
    // A grant that cannot cover a second 14-minute stream: every rotation
    // renews it.
    authorizeWithOrigins(h, [RELAY_ORIGIN, OTHER_RELAY_ORIGIN, ""], 600n);
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
      // OK end without a final event: a rotation.
    });
    h.api.stream(RelayService, "AttachExec", function* (_req, call) {
      yield attachMsg(ev.accepted());
      if (call.index === 1) {
        yield attachMsg(ev.exited(0));
      }
    });

    await h.clock.run(
      h.client
        .sandbox(SANDBOX)
        .exec({ command: ["x"] })
        .wait(),
    );

    const auths = h.api.callsOf("AuthorizeRelay");
    expect(auths.map((c) => (c.request as any).replacesGrantId)).toEqual([
      undefined,
      "grant-1",
      "grant-2",
    ]);
    const relayCalls = h.api.calls.filter((c) =>
      ["Exec", "AttachExec"].includes(c.method),
    );
    expect(
      relayCalls.map((c) => [c.method, c.origin, c.headers.get(GRANT_HEADER)]),
    ).toEqual([
      ["Exec", RELAY_ORIGIN, "grant-1"],
      ["AttachExec", OTHER_RELAY_ORIGIN, "grant-2"],
      ["AttachExec", API_ORIGIN, "grant-3"],
    ]);
  });

  const INVALID_ORIGINS = [
    { name: "another scheme", value: "http://ownsand-relay.api.test" },
    { name: "a non-http scheme", value: "ftp://ownsand-relay.api.test" },
    { name: "a path", value: "https://ownsand-relay.api.test/relay" },
    { name: "a double slash path", value: "https://ownsand-relay.api.test//" },
    { name: "a query", value: "https://ownsand-relay.api.test?x=1" },
    { name: "an empty query", value: "https://ownsand-relay.api.test?" },
    { name: "a fragment", value: "https://ownsand-relay.api.test#x" },
    { name: "an empty fragment", value: "https://ownsand-relay.api.test#" },
    { name: "user information", value: "https://user@ownsand-relay.api.test" },
    {
      name: "a password",
      value: "https://user:secret@ownsand-relay.api.test",
    },
    { name: "an empty user", value: "https://@ownsand-relay.api.test" },
    { name: "port 0", value: "https://ownsand-relay.api.test:0" },
    {
      name: "an out-of-range port",
      value: "https://ownsand-relay.api.test:65536",
    },
    { name: "an empty port", value: "https://ownsand-relay.api.test:" },
    { name: "no host", value: "https://" },
    { name: "no scheme", value: "ownsand-relay.api.test" },
    { name: "no slashes", value: "https:ownsand-relay.api.test" },
    { name: "backslashes", value: "https:\\\\ownsand-relay.api.test" },
    { name: "edge whitespace", value: " https://ownsand-relay.api.test" },
    { name: "a tab", value: "https://ownsand-relay\t.api.test" },
    { name: "not a URL", value: "not a url" },
  ];

  test.each(INVALID_ORIGINS)(
    "ends the operation without a relay call for $name",
    async ({ value }) => {
      const h = setup();
      authorizeWithOrigins(h, [value]);
      fakeRelay(h);

      await expect(runOperation(h, RelayRpc.Exec)).rejects.toMatchObject({
        code: Code.Internal,
        rawMessage: "AuthorizeRelay response has an invalid relay origin",
      });
      expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(1);
      expect(h.api.callsOf("Exec")).toHaveLength(0);
      expect(h.api.callsOf("AttachExec")).toHaveLength(0);
      for (const url of h.api.fetchedUrls) {
        expect(new URL(url).origin).toBe(API_ORIGIN);
      }
    },
  );

  test.each(RELAY_RPCS)(
    "%s sends no relay call after an invalid relay origin",
    async (rpc) => {
      const h = setup();
      authorizeWithOrigins(h, ["http://ownsand-relay.api.test"]);
      fakeRelay(h);

      await expect(runOperation(h, rpc)).rejects.toMatchObject({
        code: Code.Internal,
      });
      expect(h.api.callsOf(rpc)).toHaveLength(0);
    },
  );

  test("an invalid renewal ends a rotating exec and sends no further relay call", async () => {
    const h = setup();
    authorizeWithOrigins(h, [RELAY_ORIGIN, "https://relay.test/path"], 600n);
    h.api.stream(RelayService, "Exec", function* () {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started());
    });
    h.api.stream(RelayService, "AttachExec", function* () {
      yield attachMsg(ev.accepted());
      yield attachMsg(ev.exited(0));
    });

    await expect(
      h.clock.run(
        h.client
          .sandbox(SANDBOX)
          .exec({ command: ["x"] })
          .wait(),
      ),
    ).rejects.toMatchObject({ code: Code.Internal });
    expect(h.api.callsOf("AuthorizeRelay")).toHaveLength(2);
    expect(h.api.callsOf("Exec")).toHaveLength(1);
    expect(h.api.callsOf("AttachExec")).toHaveLength(0);
  });

  test("keeps the last valid grant after an invalid relay origin", async () => {
    const h = setup();
    authorizeWithOrigins(h, [RELAY_ORIGIN, "http://relay.test", ""]);
    const ids = new UuidV7Generator();
    const keeper = new GrantKeeper(
      {
        clock: h.clock,
        ids,
        dataPath: h.client.dataPath,
        apiOrigin: h.client.origin,
        relayFor: () => h.client.relay,
        sandboxes: h.client.sandboxes,
        activity: new ActivityRegistry(),
        logger: undefined,
        organizationId: ORG,
        sandboxId: SANDBOX,
      },
      RelayOperationKind.EXEC,
      ids.next(),
      undefined,
    );
    const acquire = () =>
      h.clock.run(keeper.acquire(RelayCallKind.ServerStream, undefined));

    await expect(acquire()).resolves.toEqual({
      id: "grant-1",
      origin: RELAY_ORIGIN,
    });
    keeper.discard();
    await expect(acquire()).rejects.toMatchObject({ code: Code.Internal });
    await expect(acquire()).resolves.toEqual({
      id: "grant-3",
      origin: API_ORIGIN,
    });

    const auths = h.api.callsOf("AuthorizeRelay");
    expect(auths.map((c) => (c.request as any).replacesGrantId)).toEqual([
      undefined,
      "grant-1",
      "grant-1",
    ]);
  });
});

describe("resolveRelayOrigin", () => {
  test.each([
    { value: "", api: API_ORIGIN, expected: API_ORIGIN },
    { value: RELAY_ORIGIN, api: API_ORIGIN, expected: RELAY_ORIGIN },
    { value: `${RELAY_ORIGIN}/`, api: API_ORIGIN, expected: RELAY_ORIGIN },
    {
      value: "https://Relay.Example:443",
      api: API_ORIGIN,
      expected: "https://relay.example",
    },
    {
      value: "HTTPS://relay.example:8443",
      api: API_ORIGIN,
      expected: "https://relay.example:8443",
    },
    {
      value: "https://relay.example:1",
      api: API_ORIGIN,
      expected: "https://relay.example:1",
    },
    {
      value: "https://relay.example:65535/",
      api: API_ORIGIN,
      expected: "https://relay.example:65535",
    },
    {
      value: "https://[::1]:8443",
      api: API_ORIGIN,
      expected: "https://[::1]:8443",
    },
    {
      value: "http://127.0.0.1:8080",
      api: "http://127.0.0.1:9090",
      expected: "http://127.0.0.1:8080",
    },
    {
      value: "http://relay.example:80",
      api: "http://api.example",
      expected: "http://relay.example",
    },
  ])("accepts $value for $api", ({ value, api, expected }) => {
    expect(resolveRelayOrigin(value, api)).toBe(expected);
  });

  test.each([
    { value: "https://relay.example", api: "http://api.example" },
    { value: "http://relay.example", api: API_ORIGIN },
    { value: "https://[::1]:", api: API_ORIGIN },
    { value: "https://relay.example/.", api: API_ORIGIN },
    { value: "https://relay.example/%2e", api: API_ORIGIN },
    { value: "https://relay.example\n", api: API_ORIGIN },
    { value: "ws://relay.example", api: API_ORIGIN },
  ])("rejects $value for $api", ({ value, api }) => {
    expect(resolveRelayOrigin(value, api)).toBeUndefined();
  });
});

describe("RelayClients", () => {
  test("reuses one client for each distinct relay origin", () => {
    const h = setup();
    const built: string[] = [];
    const clients = new RelayClients(API_ORIGIN, h.client.relay, (origin) => {
      built.push(origin);
      return {} as Transport;
    });

    expect(clients.get(API_ORIGIN)).toBe(h.client.relay);
    const relay = clients.get(RELAY_ORIGIN);
    expect(relay).not.toBe(h.client.relay);
    expect(clients.get(RELAY_ORIGIN)).toBe(relay);
    const other = clients.get(OTHER_RELAY_ORIGIN);
    expect(other).not.toBe(relay);
    expect(clients.get(OTHER_RELAY_ORIGIN)).toBe(other);
    expect(built).toEqual([RELAY_ORIGIN, OTHER_RELAY_ORIGIN]);
  });

  test("consecutive operations reach the same relay origin", async () => {
    const h = setup();
    authorizeWithOrigins(h, [RELAY_ORIGIN]);
    fakeRelay(h);

    await runOperation(h, RelayRpc.ReadFile);
    await runOperation(h, RelayRpc.WriteFile);
    await runOperation(h, RelayRpc.Exec);

    for (const rpc of [RelayRpc.ReadFile, RelayRpc.WriteFile, RelayRpc.Exec]) {
      expect(h.api.callsOf(rpc).map((c) => c.origin)).toEqual([RELAY_ORIGIN]);
    }
  });
});
