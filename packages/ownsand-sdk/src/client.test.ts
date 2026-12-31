// SPDX-License-Identifier: Apache-2.0
import { getEventListeners } from "node:events";
import { setImmediate as nextMacrotask } from "node:timers/promises";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, rstest, test } from "@rstest/core";
import { type CreateSandboxInput, OwnSandClient } from "./client.ts";
import {
  ActivityRegistry,
  createApiTransport,
  DEFAULT_API_ORIGIN,
  guardedFetch,
  resolveApiOrigin,
} from "./connection.ts";
import { OwnSandConfigError, OwnSandValidationError } from "./errors.ts";
import {
  Arch,
  BaseImage,
  DataPathTransport,
  HostOs,
  SandboxState,
  SandboxPriority,
} from "@delino/ownsand-protos/v1/common_pb";
import { OrganizationService } from "@delino/ownsand-protos/v1/organization_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import {
  CreateSandboxRequestSchema,
  PlacementSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { SnapshotService } from "@delino/ownsand-protos/v1/snapshot_pb";
import { ExecResultKind } from "./operations/exec.ts";
import type { Sandbox } from "./sandbox.ts";
import { LogEvent, type LogRecord } from "./logger.ts";
import { execBinding, requestDigest } from "./digest.ts";
import { isUuidV7 } from "./uuidv7.ts";
import { Hang, LostResponse, ownsandError } from "./testing/fake-api.ts";
import {
  API_KEY,
  ev,
  execMsg,
  file,
  type Harness,
  ORG,
  SANDBOX,
  setup,
} from "./testing/harness.ts";

const HOUR = 3_600_000;

const validCreate = {
  source: { baseImage: BaseImage.LINUX },
  resources: { vcpuCount: 2, memoryMib: 2048, diskGib: 10 },
  idleTtl: HOUR,
  maxTtl: 2 * HOUR,
};

describe("client construction", () => {
  test("exposes only the explicit device limits RPC", () => {
    const { client } = setup();
    expect(typeof client.devices.replaceDeviceLimits).toBe("function");
    expect("updateDeviceLimits" in client.devices).toBe(false);
  });

  test("reads OWNSAND_API_KEY and OWNSAND_ORG without explicit values", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", (req) => ({
      sandbox: { sandboxId: req.sandboxId, state: SandboxState.RUNNING },
    }));
    const client = new OwnSandClient({
      origin: h.api.origin,
      fetch: h.api.fetch,
      clock: h.clock,
      env: { OWNSAND_API_KEY: "osk_from_env", OWNSAND_ORG: ORG },
    });
    await client.sandbox(SANDBOX).get();
    const [call] = h.api.callsOf("GetSandbox");
    expect(call!.headers.get("authorization")).toBe("Bearer osk_from_env");
    expect((call!.request as any).organizationId).toBe(ORG);
  });

  test("fails without any credential", () => {
    expect(() => new OwnSandClient({ env: {} })).toThrow(OwnSandConfigError);
  });

  test("rejects a whitespace-only explicit API key", () => {
    expect(
      () =>
        new OwnSandClient({ apiKey: "   ", env: { OWNSAND_API_KEY: API_KEY } }),
    ).toThrow(new OwnSandConfigError("apiKey must not be empty"));
  });

  test("treats a whitespace-only OWNSAND_API_KEY as unset", () => {
    const env = { OWNSAND_API_KEY: "   " };
    expect(() => new OwnSandClient({ env })).toThrow(
      new OwnSandConfigError(
        "no credential: pass apiKey or accessToken, or set OWNSAND_API_KEY",
      ),
    );
  });

  test("uses an explicit API key when OWNSAND_API_KEY contains only whitespace", async () => {
    const h = setup({ apiKey: "osk_valid", env: { OWNSAND_API_KEY: "   " } });
    await h.client.sandbox(SANDBOX).get();
    const [call] = h.api.callsOf("GetSandbox");
    expect(call!.headers.get("authorization")).toBe("Bearer osk_valid");
  });

  test("uses the production origin by default and rejects origins with a path or credentials", () => {
    expect(resolveApiOrigin(undefined)).toBe(DEFAULT_API_ORIGIN);
    expect(resolveApiOrigin("http://127.0.0.1:8300/")).toBe(
      "http://127.0.0.1:8300",
    );
    expect(() => resolveApiOrigin("https://a.test/api")).toThrow(
      OwnSandConfigError,
    );
    expect(() => resolveApiOrigin("https://a.test/tenant@name/..")).toThrow(
      /^origin must not have a path, query or fragment$/,
    );
    expect(() => resolveApiOrigin("https://u:p@a.test")).toThrow(
      OwnSandConfigError,
    );
  });

  test.each([
    "https://@api.example.test",
    "https://:@api.example.test/",
    "https:@api.example.test",
  ])("rejects a written origin with empty userinfo (%s)", (origin) => {
    const fetch = rstest.fn<typeof globalThis.fetch>();
    const resolveOrigin = () => resolveApiOrigin(origin);
    const createClient = () =>
      new OwnSandClient({ origin, apiKey: API_KEY, env: {}, fetch });
    const expectedMessage = /^origin must not contain credentials$/;
    expect(resolveOrigin).toThrow(OwnSandConfigError);
    expect(resolveOrigin).toThrow(expectedMessage);
    expect(createClient).toThrow(OwnSandConfigError);
    expect(createClient).toThrow(expectedMessage);
    expect(fetch).not.toHaveBeenCalled();
  });

  test.each([
    ["https://api.example.test/", "https://api.example.test"],
    ["http://[::1]:8080/", "http://[::1]:8080"],
  ])("canonicalizes a valid explicit origin (%s)", (origin, expected) => {
    expect(resolveApiOrigin(origin)).toBe(expected);
    expect(new OwnSandClient({ origin, apiKey: API_KEY, env: {} }).origin).toBe(
      expected,
    );
  });

  test("gets a current Logto access token for every call", async () => {
    const h = setup();
    let n = 0;
    const client = new OwnSandClient({
      origin: h.api.origin,
      fetch: h.api.fetch,
      clock: h.clock,
      env: {},
      accessToken: async () => `token-${++n}`,
    });
    h.api.unary(OrganizationService, "ListOrganizations", () => ({}));
    await client.organizations.listOrganizations({});
    await client.organizations.listOrganizations({});
    expect(
      h.api
        .callsOf("ListOrganizations")
        .map((c) => c.headers.get("authorization")),
    ).toEqual(["Bearer token-1", "Bearer token-2"]);
  });
});

describe("organization", () => {
  test("exposes only organization reads", () => {
    const { client } = setup();
    expect(Object.keys(client.organizations).sort()).toEqual([
      "getOrganization",
      "listOrganizations",
    ]);
    expect(client).not.toHaveProperty("members");
  });

  test("uses OWNSAND_ORG when the client option is empty", async () => {
    const h = setup({ organizationId: "", env: { OWNSAND_ORG: ORG } });
    h.api.unary(SnapshotService, "GetSnapshot", (req) => ({
      snapshot: { snapshotId: req.snapshotId },
    }));

    expect(h.client.organizationId).toBe(ORG);
    await h.client.getSnapshot("snapshot");
    expect(h.api.callsOf("GetSnapshot")).toMatchObject([
      { request: { organizationId: ORG } },
    ]);
  });

  test("uses the client organization for empty helper overrides", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX },
    }));
    h.api.unary(SnapshotService, "GetSnapshot", (req) => ({
      snapshot: { snapshotId: req.snapshotId },
    }));
    h.api.unary(SnapshotService, "DeleteSnapshot", () => ({}));
    h.api.unary(SnapshotService, "ExportSnapshot", (req) => ({
      snapshot: { snapshotId: req.snapshotId },
    }));
    h.api.unary(SnapshotService, "CreateTemplate", () => ({
      template: { templateId: "template" },
    }));
    h.api.unary(SnapshotService, "DeleteTemplate", () => ({}));

    expect(
      h.client.sandbox(SANDBOX, { organizationId: "" }).organizationId,
    ).toBe(ORG);
    const created = await h.clock.run(
      h.client.createSandbox({ ...validCreate, organizationId: "" }),
    );
    expect(created.organizationId).toBe(ORG);
    await h.client.getSnapshot("snapshot", "");
    await h.client.deleteSnapshot("snapshot", "");
    await h.client.exportSnapshot("snapshot", "");
    await h.client.createTemplate("snapshot", "name", "");
    await h.client.deleteTemplate("template", "");
    await h.client.getSnapshot("snapshot", "other-org");

    expect(h.api.calls).toMatchObject([
      { method: "CreateSandbox", request: { organizationId: ORG } },
      { method: "GetSnapshot", request: { organizationId: ORG } },
      { method: "DeleteSnapshot", request: { organizationId: ORG } },
      { method: "ExportSnapshot", request: { organizationId: ORG } },
      { method: "CreateTemplate", request: { organizationId: ORG } },
      { method: "DeleteTemplate", request: { organizationId: ORG } },
      { method: "GetSnapshot", request: { organizationId: "other-org" } },
    ]);
  });

  test("rejects a helper call locally when the option and OWNSAND_ORG are empty", async () => {
    const h = setup({ organizationId: "", env: { OWNSAND_ORG: "" } });

    expect(h.client.organizationId).toBeUndefined();
    await expect(h.client.getSnapshot("snapshot", "")).rejects.toThrow(
      OwnSandConfigError,
    );
    expect(h.api.calls).toHaveLength(0);
  });

  test("fills the default organization and lets a call override it", async () => {
    const h = setup();
    h.api.unary(OrganizationService, "GetOrganization", () => ({}));
    await h.client.organizations.getOrganization({});
    await h.client.organizations.getOrganization({
      organizationId: "other-org",
    });
    expect(
      h.api
        .callsOf("GetOrganization")
        .map((c) => (c.request as any).organizationId),
    ).toEqual([ORG, "other-org"]);
  });

  test("fails before sending when an RPC needs an organization that is not set", async () => {
    const h = setup({ organizationId: undefined });
    h.api.unary(OrganizationService, "GetOrganization", () => ({}));
    const error = await h.client.organizations
      .getOrganization({})
      .catch((e) => e);
    expect(error).toBeInstanceOf(ConnectError);
    expect(error.code).toBe(Code.InvalidArgument);
    expect(h.api.calls).toHaveLength(0);
    expect(() => h.client.sandbox(SANDBOX)).toThrow(OwnSandConfigError);
  });

  test("does not need an organization for organization-less RPCs", async () => {
    const h = setup({ organizationId: undefined });
    h.api.unary(OrganizationService, "ListOrganizations", () => ({}));
    await h.client.organizations.listOrganizations({});
    expect(h.api.callsOf("ListOrganizations")).toHaveLength(1);
  });

  // Server-streaming relay calls carry their single request in an async
  // iterable, which the unary path does not see.
  describe.each([
    {
      method: "Exec",
      open: (h: ReturnType<typeof setup>, organizationId?: string) =>
        h.client.relay.exec({ sandboxId: SANDBOX, organizationId }),
    },
    {
      method: "AttachExec",
      open: (h: ReturnType<typeof setup>, organizationId?: string) =>
        h.client.relay.attachExec({ sandboxId: SANDBOX, organizationId }),
    },
    {
      method: "ReadFile",
      open: (h: ReturnType<typeof setup>, organizationId?: string) =>
        h.client.relay.readFile({ sandboxId: SANDBOX, organizationId }),
    },
  ])("relay $method", ({ method, open }) => {
    async function drain(call: AsyncIterable<unknown>): Promise<void> {
      for await (const _ of call) {
        // The fake ends the stream without a message.
      }
    }

    function fakeStream(h: ReturnType<typeof setup>) {
      h.api.stream(RelayService, method, function* () {});
    }

    function organizationsSent(h: ReturnType<typeof setup>): string[] {
      return h.api
        .callsOf(method)
        .map(
          (c) =>
            (c.request as unknown as { organizationId: string }).organizationId,
        );
    }

    test("fills the client organization when the request omits it or leaves it empty", async () => {
      const h = setup();
      fakeStream(h);
      await drain(open(h));
      await drain(open(h, ""));
      expect(organizationsSent(h)).toEqual([ORG, ORG]);
    });

    test("fills the OWNSAND_ORG organization when the client has no organization", async () => {
      const h = setup({
        organizationId: undefined,
        env: { OWNSAND_ORG: ORG },
      });
      fakeStream(h);
      await drain(open(h));
      expect(organizationsSent(h)).toEqual([ORG]);
    });

    test("keeps an explicit request organization", async () => {
      const h = setup();
      fakeStream(h);
      await drain(open(h, "other-org"));
      expect(organizationsSent(h)).toEqual(["other-org"]);
    });

    test("fails locally with InvalidArgument before any fetch when no organization is set", async () => {
      const h = setup({ organizationId: undefined });
      fakeStream(h);
      const error = await drain(open(h)).then(
        () => undefined,
        (e) => e,
      );
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.InvalidArgument);
      expect(error.message).toContain("needs an organization");
      expect(h.api.fetchedUrls).toHaveLength(0);
    });
  });
});

describe("direct relay opening failures are safe before the first read", () => {
  // Connect starts a relay stream when the method is called and first awaits
  // it on the first read, so an opening failure must not surface as an
  // unhandled rejection while no reader exists yet. The body runs with an
  // unhandledRejection listener; Node reports an unhandled rejection after a
  // macrotask turn, so wait for one before the listener is removed.
  async function expectNoUnhandled(body: () => Promise<void>) {
    const unhandled: unknown[] = [];
    const onUnhandled = (e: unknown) => unhandled.push(e);
    process.on("unhandledRejection", onUnhandled);
    try {
      await body();
      await nextMacrotask();
      await nextMacrotask();
    } finally {
      process.off("unhandledRejection", onUnhandled);
    }
    expect(unhandled).toEqual([]);
  }

  const methods = ["exec", "attachExec", "readFile"] as const;

  for (const method of methods) {
    test(`${method}: missing organization fails locally on a delayed read`, async () => {
      await expectNoUnhandled(async () => {
        const { api, client } = setup({ organizationId: undefined });
        const request = { sandboxId: SANDBOX };
        client.relay[method](request);
        const delayed = client.relay[method](request)[Symbol.asyncIterator]();
        await nextMacrotask();

        const error = await delayed.next().then(
          () => undefined,
          (e) => e,
        );
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(Code.InvalidArgument);
        expect(error.message).toContain("needs an organization");
        expect(api.fetchedUrls).toHaveLength(0);
      });
    });

    test(`${method}: a delayed read gets the same fetch error as an immediate read`, async () => {
      await expectNoUnhandled(async () => {
        const cause = new TypeError("fetch failed before response headers");
        let fetchCalls = 0;
        const { client } = setup({
          fetch: async () => {
            fetchCalls++;
            throw cause;
          },
        });
        const request = { sandboxId: SANDBOX };
        const open = () =>
          client.relay[method](request)[Symbol.asyncIterator]();
        const immediateError: unknown = await open()
          .next()
          .catch((e) => e);
        expect(immediateError).toBeInstanceOf(ConnectError);
        const immediate = immediateError as ConnectError;
        expect(immediate.cause).toBe(cause);

        open();
        const delayed = open();
        await nextMacrotask();
        expect(fetchCalls).toBe(3);

        const error = await delayed.next().then(
          () => undefined,
          (e) => e,
        );
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(immediate.code);
        expect(error.rawMessage).toBe(immediate.rawMessage);
        expect(error.cause).toBe(cause);
      });
    });
  }
});

describe("credentials", () => {
  test("never sends a request or the credential to another origin", async () => {
    const seen: string[] = [];
    const pending = Promise.withResolvers<Response>();
    const fetch = guardedFetch({
      origin: "https://ownsand.api.test",
      credential: { apiKey: API_KEY },
      organizationId: ORG,
      fetch: async (input) => {
        seen.push(String(input));
        return pending.promise;
      },
      logger: undefined,
      activity: new ActivityRegistry(),
      now: () => 0,
    });
    await expect(
      fetch("https://stun.example/delino.ownsand.v1.X/Y", {
        headers: { authorization: `Bearer ${API_KEY}` },
      }),
    ).rejects.toThrow("origin");
    expect(seen).toHaveLength(0);
    const abort = new AbortController();
    const reason = new Error("already canceled");
    abort.abort(reason);
    const url = `https://ownsand.api.test/${RelayService.typeName}/Exec`;
    await expect(fetch(url, { signal: abort.signal })).rejects.toBe(reason);
    expect(seen).toHaveLength(0);

    const live = new AbortController();
    const response = fetch(url, { signal: live.signal });
    expect(getEventListeners(live.signal, "abort")).toHaveLength(1);
    live.abort(reason);
    await expect(response).rejects.toBe(reason);
    expect(getEventListeners(live.signal, "abort")).toHaveLength(0);

    const timely = new AbortController();
    const timelyResponse = fetch(url, { signal: timely.signal });
    const received = new Response(null);
    pending.resolve(received);
    await expect(timelyResponse).resolves.toBe(received);
    expect(getEventListeners(timely.signal, "abort")).toHaveLength(0);
    expect(seen).toEqual([url, url]);
  });

  test("sends relay RPCs with the credential only to the configured origin", async () => {
    const h = setup();
    h.api.stream(RelayService, "Exec", function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.exited(0));
    });
    const handle = h.client.sandbox(SANDBOX).exec({ command: ["/bin/true"] });
    const result = await h.clock.run(handle.wait());
    expect(result.kind).toBe(ExecResultKind.Exited);

    const execCalls = h.api.callsOf("Exec");
    expect(execCalls).toHaveLength(1);
    expect(execCalls[0]!.headers.get("authorization")).toBe(
      `Bearer ${API_KEY}`,
    );
    const execUrls = h.api.fetchedUrls.filter((u) =>
      new URL(u).pathname.endsWith("/Exec"),
    );
    expect(execUrls).toHaveLength(1);
    expect(new URL(execUrls[0]!).origin).toBe(new URL(h.api.origin).origin);
    expect(
      h.api.fetchedUrls.every(
        (u) => new URL(u).origin === new URL(h.api.origin).origin,
      ),
    ).toBe(true);
  });

  test("redacts the credential from errors", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw new ConnectError(
        `bad key ${API_KEY} rejected`,
        Code.Unauthenticated,
      );
    });
    const error = await h.client
      .sandbox(SANDBOX)
      .get()
      .catch((e) => e);
    expect(error.code).toBe(Code.Unauthenticated);
    expect(error.message).not.toContain(API_KEY);
    expect(error.message).toContain("[redacted]");
    expect(String(error.stack)).not.toContain(API_KEY);
  });

  test("redacts the per-request access token from concurrent unary errors", async () => {
    const h = setup();
    let n = 0;
    const client = new OwnSandClient({
      origin: h.api.origin,
      fetch: h.api.fetch,
      clock: h.clock,
      env: {},
      organizationId: ORG,
      accessToken: async () => `sentinel-token-${"ABC"[n++ % 3]}`,
    });
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      throw new ConnectError(
        `rejected ${call.headers.get("authorization")}`,
        Code.Unauthenticated,
      );
    });
    const errors = await Promise.all(
      [0, 1, 2].map(() =>
        client
          .sandbox(SANDBOX)
          .get()
          .catch((e) => e),
      ),
    );
    for (const error of errors) {
      expect(error.message).toContain("[redacted]");
      for (const t of ["A", "B", "C"]) {
        expect(error.message).not.toContain(`sentinel-token-${t}`);
        expect(String(error.stack)).not.toContain(`sentinel-token-${t}`);
      }
    }
  });

  test("redacts the per-request access token from streaming errors", async () => {
    const h = setup();
    const transport = createApiTransport({
      origin: h.api.origin,
      credential: { accessToken: async () => "sentinel-token-stream" },
      organizationId: ORG,
      fetch: h.api.fetch,
      logger: undefined,
      activity: new ActivityRegistry(),
      now: () => 0,
    });
    h.api.stream(RelayService, "Exec", (_req, call) => {
      throw new ConnectError(
        `rejected ${call.headers.get("authorization")}`,
        Code.Unauthenticated,
      );
    });
    const res = await transport.stream(
      RelayService.method.exec,
      undefined,
      undefined,
      undefined,
      (async function* () {
        yield create(RelayService.method.exec.input, {});
      })(),
    );
    const error = await (async () => {
      try {
        for await (const _ of res.message) {
          // Drain until the stream error.
        }
      } catch (e) {
        return e as Error;
      }
      return undefined;
    })();
    expect(error).toBeInstanceOf(ConnectError);
    expect(error!.message).toContain("[redacted]");
    expect(error!.message).not.toContain("sentinel-token-stream");
  });

  describe("an access token callback", () => {
    function clientWithToken(accessToken: () => string | Promise<string>) {
      const h = setup();
      const records: LogRecord[] = [];
      h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
      const client = new OwnSandClient({
        origin: h.api.origin,
        accessToken,
        organizationId: ORG,
        fetch: h.api.fetch,
        clock: h.clock,
        env: {},
        logger: (record) => records.push(record),
      });
      const call = (signal?: AbortSignal, timeoutMs?: number) =>
        client.sandboxes.getSandbox(
          { sandboxId: SANDBOX },
          { signal, timeoutMs },
        );
      const expectLog = (code: string) =>
        expect(records).toEqual([
          expect.objectContaining({
            event: LogEvent.Rpc,
            rpc: "delino.ownsand.v1.SandboxService/GetSandbox",
            code,
          }),
        ]);
      return { h, call, expectLog };
    }

    test.each([
      ["the default abort reason", undefined, Code.Canceled],
      ["a plain Error", new Error("caller gave up"), Code.Canceled],
      [
        "a ConnectError",
        new ConnectError("caller gave up", Code.Aborted),
        Code.Aborted,
      ],
    ])(
      "ends a pending call with %s, logs once and starts no request",
      async (_name, reason, code) => {
        let resolveToken!: (token: string) => void;
        const { h, call, expectLog } = clientWithToken(
          () => new Promise<string>((resolve) => (resolveToken = resolve)),
        );
        const abort = new AbortController();
        const before = getEventListeners(abort.signal, "abort").length;
        const outcome = call(abort.signal).catch((e) => e);
        await h.clock.settle();
        abort.abort(reason);
        const error = await outcome;
        expect(error).toBeInstanceOf(ConnectError);
        expect(error.code).toBe(code);
        if (reason instanceof ConnectError) {
          expect(error).toBe(reason);
        } else if (reason === undefined) {
          expect(error.rawMessage).toBe(abort.signal.reason.message);
          expect(error.cause).toBeUndefined();
        } else {
          expect(error.cause).toBe(reason);
        }
        expect(getEventListeners(abort.signal, "abort")).toHaveLength(before);
        resolveToken("late-token");
        await h.clock.settle();
        expect(h.api.fetchedUrls).toHaveLength(0);
        expect(h.api.calls).toHaveLength(0);
        expectLog(Code[code]);
      },
    );

    test("logs DeadlineExceeded when the Connect deadline ends a token wait", async () => {
      let resolveToken!: (token: string) => void;
      const { h, call, expectLog } = clientWithToken(
        () => new Promise<string>((resolve) => (resolveToken = resolve)),
      );
      const abort = new AbortController();
      const before = getEventListeners(abort.signal, "abort").length;
      await expect(call(abort.signal, 10)).rejects.toMatchObject({
        code: Code.DeadlineExceeded,
      });
      expect(getEventListeners(abort.signal, "abort")).toHaveLength(before);
      resolveToken("late-token");
      await h.clock.settle();
      expect(h.api.fetchedUrls).toHaveLength(0);
      expectLog("DeadlineExceeded");
    });

    test("does not call the callback for a signal that is already aborted", async () => {
      let calls = 0;
      const { h, call } = clientWithToken(() => {
        calls++;
        return "token";
      });
      const abort = new AbortController();
      const reason = new Error("already aborted");
      abort.abort(reason);
      const error = await call(abort.signal).catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Canceled);
      expect(error.cause).toBe(reason);
      expect(calls).toBe(0);
      expect(h.api.calls).toHaveLength(0);
    });

    test("leaves no abort listener after a callback that resolves or rejects", async () => {
      const abort = new AbortController();
      const before = getEventListeners(abort.signal, "abort").length;
      const ok = clientWithToken(async () => "token");
      await ok.call(abort.signal);
      expect(ok.h.api.calls).toHaveLength(1);
      expect(ok.h.api.calls[0]!.headers.get("authorization")).toBe(
        "Bearer token",
      );
      ok.expectLog("ok");
      const failing = clientWithToken(async () => {
        throw new Error("token source failed");
      });
      const error = await failing.call(abort.signal).catch((e) => e);
      expect(error.message).toContain("token source failed");
      expect(failing.h.api.fetchedUrls).toHaveLength(0);
      failing.expectLog("unknown");
      expect(getEventListeners(abort.signal, "abort")).toHaveLength(before);
    });

    test("logs the wire error code after a token resolves", async () => {
      const { h, call, expectLog } = clientWithToken(async () => "token");
      h.api.unary(SandboxService, "GetSandbox", () => {
        throw new ConnectError("access denied", Code.PermissionDenied);
      });
      await expect(call()).rejects.toMatchObject({
        code: Code.PermissionDenied,
      });
      expect(h.api.fetchedUrls).toHaveLength(1);
      expectLog("PermissionDenied");
    });

    test("does not raise an unhandled rejection when the callback rejects after the abort", async () => {
      let rejectToken!: (error: Error) => void;
      const { h, call } = clientWithToken(
        () => new Promise<string>((_, r) => (rejectToken = r)),
      );
      const unhandled: unknown[] = [];
      const onUnhandled = (e: unknown) => unhandled.push(e);
      process.on("unhandledRejection", onUnhandled);
      try {
        const abort = new AbortController();
        const outcome = call(abort.signal).catch((e) => e);
        await h.clock.settle();
        abort.abort(new Error("caller gave up"));
        await outcome;
        rejectToken(new Error("token source failed late"));
        await h.clock.settle();
      } finally {
        process.off("unhandledRejection", onUnhandled);
      }
      expect(unhandled).toEqual([]);
    });
  });

  test("returns an error without the secret unchanged", async () => {
    const h = setup();
    const original = new ConnectError("plain failure", Code.Internal);
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw original;
    });
    const error = await h.client
      .sandbox(SANDBOX)
      .get()
      .catch((e) => e);
    expect(error.message).toContain("plain failure");
    expect(error.code).toBe(Code.Internal);
  });

  test("the logger receives RPC names and codes but no credential or content", async () => {
    const records: LogRecord[] = [];
    const h = setup({ logger: (r) => records.push(r) });
    h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
    await h.client.sandbox(SANDBOX).get();
    expect(records).toEqual([
      expect.objectContaining({
        rpc: "delino.ownsand.v1.SandboxService/GetSandbox",
        code: "ok",
      }),
    ]);
    expect(JSON.stringify(records)).not.toContain(API_KEY);
  });

  describe("a logger that returns a promise", () => {
    // Runs the body with an unhandledRejection listener and returns what it
    // saw. Node reports an unhandled rejection after a macrotask turn, so wait
    // for one before the listener is removed.
    async function collectUnhandled(body: () => Promise<void>) {
      const unhandled: unknown[] = [];
      const onUnhandled = (e: unknown) => unhandled.push(e);
      process.on("unhandledRejection", onUnhandled);
      try {
        await body();
        await new Promise((resolve) => setImmediate(resolve));
        await new Promise((resolve) => setImmediate(resolve));
      } finally {
        process.off("unhandledRejection", onUnhandled);
      }
      return unhandled;
    }

    const rejecting: Array<[string, (r: LogRecord) => unknown]> = [
      [
        "an async function that throws",
        async () => {
          throw new Error("log sink failed");
        },
      ],
      ["a rejected promise", () => Promise.reject(new Error("log sink down"))],
      [
        "a thenable that rejects",
        () => ({
          then: (_: unknown, onRejected: (e: unknown) => void) =>
            onRejected(new Error("log sink down")),
        }),
      ],
    ];

    for (const [name, logger] of rejecting) {
      test(`keeps a unary result and raises no unhandled rejection for ${name}`, async () => {
        const h = setup({ logger: logger as (r: LogRecord) => void });
        h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
        const unhandled = await collectUnhandled(async () => {
          const res = await h.client.sandbox(SANDBOX).get();
          expect(res).toBeDefined();
        });
        expect(unhandled).toEqual([]);
      });

      test(`keeps a unary error and raises no unhandled rejection for ${name}`, async () => {
        const records: LogRecord[] = [];
        const h = setup({
          // Return the logger's own result, so that the SDK handles its
          // rejection.
          logger: ((r: LogRecord) => {
            records.push(r);
            return logger(r);
          }) as (r: LogRecord) => void,
        });
        h.api.unary(SandboxService, "GetSandbox", () => {
          throw new ConnectError("plain failure", Code.Internal);
        });
        const unhandled = await collectUnhandled(async () => {
          const error = await h.client
            .sandbox(SANDBOX)
            .get()
            .catch((e) => e);
          expect(error.code).toBe(Code.Internal);
        });
        expect(unhandled).toEqual([]);
        const rpc = "delino.ownsand.v1.SandboxService/GetSandbox";
        expect(
          records.filter((r) => r.event === LogEvent.Rpc && r.rpc === rpc),
        ).toEqual([expect.objectContaining({ code: "Internal" })]);
      });

      test(`keeps a stream result and raises no unhandled rejection for ${name}`, async () => {
        const h = setup();
        const transport = createApiTransport({
          origin: h.api.origin,
          credential: { apiKey: API_KEY },
          organizationId: ORG,
          fetch: h.api.fetch,
          logger: logger as (r: LogRecord) => void,
          activity: new ActivityRegistry(),
          now: () => 0,
        });
        h.api.stream(RelayService, "Exec", function* () {
          yield execMsg(ev.accepted());
          yield execMsg(ev.exited(0));
        });
        const unhandled = await collectUnhandled(async () => {
          const res = await transport.stream(
            RelayService.method.exec,
            undefined,
            undefined,
            undefined,
            (async function* () {
              yield create(RelayService.method.exec.input, {});
            })(),
          );
          const seen: unknown[] = [];
          for await (const m of res.message) {
            seen.push(m);
          }
          expect(seen).toHaveLength(2);
        });
        expect(unhandled).toEqual([]);
      });
    }

    test("does not wait for a logger promise that never settles", async () => {
      const records: LogRecord[] = [];
      const h = setup({
        logger: (r) => {
          records.push(r);
          return new Promise<void>(() => {}) as unknown as void;
        },
      });
      h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
      await h.client.sandbox(SANDBOX).get();
      expect(records).toEqual([
        expect.objectContaining({ rpc: expect.stringContaining("GetSandbox") }),
      ]);
    });

    test("still isolates a synchronous throw and keeps the record format", async () => {
      const records: LogRecord[] = [];
      const h = setup({
        logger: (r) => {
          records.push(r);
          throw new Error("sync logger failure");
        },
      });
      h.api.unary(SandboxService, "GetSandbox", () => ({ sandbox: {} }));
      await h.client.sandbox(SANDBOX).get();
      expect(records).toEqual([
        expect.objectContaining({
          rpc: "delino.ownsand.v1.SandboxService/GetSandbox",
          code: "ok",
        }),
      ]);
    });
  });

  describe("streaming RPC outcomes", () => {
    const EXEC = "delino.ownsand.v1.RelayService/Exec";

    function streamHarness() {
      const records: LogRecord[] = [];
      const clock = { now: 0 };
      const h = setup();
      const transport = createApiTransport({
        origin: h.api.origin,
        credential: { apiKey: API_KEY },
        organizationId: ORG,
        fetch: h.api.fetch,
        logger: (r) => records.push(r),
        activity: new ActivityRegistry(),
        now: () => clock.now,
      });
      const open = async (signal?: AbortSignal) =>
        transport.stream(
          RelayService.method.exec,
          signal,
          undefined,
          undefined,
          (async function* () {
            yield create(RelayService.method.exec.input, {});
          })(),
        );
      return { h, records, open, clock };
    }

    test("logs nothing until the stream ends and then logs ok once", async () => {
      const { h, records, open, clock } = streamHarness();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });
      clock.now = 1_000;
      const res = await open();
      expect(records).toEqual([]);
      clock.now = 1_250;
      const seen: unknown[] = [];
      for await (const m of res.message) {
        seen.push(m);
      }
      expect(seen).toHaveLength(2);
      expect(records).toEqual([
        { event: "rpc", rpc: EXEC, durationMs: 250, code: "ok" },
      ]);
      expect(JSON.stringify(records)).not.toContain(API_KEY);
    });

    test("logs the Connect code of the error that ends the stream", async () => {
      const { h, records, open, clock } = streamHarness();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        throw new ConnectError(`rejected ${API_KEY}`, Code.Unavailable);
      });
      const res = await open();
      clock.now = 400;
      const error = await (async () => {
        try {
          for await (const _ of res.message) {
            // Drain until the stream error.
          }
        } catch (e) {
          return e as Error;
        }
        return undefined;
      })();
      expect(error).toBeInstanceOf(ConnectError);
      expect(records).toEqual([
        expect.objectContaining({ rpc: EXEC, code: "Unavailable" }),
      ]);
      expect(records[0]!.durationMs).toBe(400);
      expect(JSON.stringify(records)).not.toContain(API_KEY);
    });

    test("logs unknown when opening a stream fails with an error that is not a Connect error", async () => {
      const { records } = streamHarness();
      const failing = createApiTransport({
        origin: "https://ownsand.api.test",
        credential: { apiKey: API_KEY },
        organizationId: ORG,
        fetch: async () => {
          throw new TypeError("network down");
        },
        logger: (r) => records.push(r),
        activity: new ActivityRegistry(),
        now: () => 0,
      });
      await failing
        .stream(
          RelayService.method.exec,
          undefined,
          undefined,
          undefined,
          (async function* () {
            yield create(RelayService.method.exec.input, {});
          })(),
        )
        .catch(() => undefined);
      expect(records).toHaveLength(1);
      expect(records[0]!.rpc).toBe(EXEC);
      expect(records[0]!.code).toBe("unknown");
    });

    test("logs Canceled once when the consumer abandons the stream", async () => {
      const { h, records, open } = streamHarness();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield execMsg(ev.exited(0));
      });
      const res = await open();
      for await (const _ of res.message) {
        break;
      }
      expect(records).toEqual([
        expect.objectContaining({ rpc: EXEC, code: "Canceled" }),
      ]);
      // A second return of the iterator must not log again.
      await res.message[Symbol.asyncIterator]().return?.();
      expect(records).toHaveLength(1);
    });

    test("logs the cancellation code when the caller aborts the stream", async () => {
      const { h, records, open } = streamHarness();
      h.api.stream(RelayService, "Exec", function* () {
        yield execMsg(ev.accepted());
        yield new Hang();
      });
      const controller = new AbortController();
      const res = await open(controller.signal);
      const iterator = res.message[Symbol.asyncIterator]();
      await iterator.next();
      controller.abort();
      await iterator.next().catch(() => undefined);
      expect(records).toHaveLength(1);
      expect(records[0]).toEqual(
        expect.objectContaining({ rpc: EXEC, code: "Canceled" }),
      );
    });

    test("logs a failure that happens before the stream opens once", async () => {
      const { h, records, open } = streamHarness();
      h.api.stream(RelayService, "Exec", () => {
        throw new ConnectError("denied", Code.PermissionDenied);
      });
      const res = await open();
      await (async () => {
        for await (const _ of res.message) {
          // Drain until the stream error.
        }
      })().catch(() => undefined);
      expect(records).toEqual([
        expect.objectContaining({ rpc: EXEC, code: "PermissionDenied" }),
      ]);
    });
  });
});

describe("createSandbox", () => {
  const snapshotId = "0192f4b6-7c3a-7def-8abc-0123456789ac";
  const templateId = "0192f4b6-7c3a-7def-8abc-0123456789ad";
  const baseImage = BaseImage.LINUX;

  // @ts-expect-error A source cannot define both a base image and a snapshot.
  const literalConflict: CreateSandboxInput["source"] = {
    baseImage,
    snapshotId,
  };
  const templateSource = { templateId };
  const snapshotSource = { snapshotId };
  // @ts-expect-error Spreading two sources still defines two selectors.
  const spreadConflict: CreateSandboxInput["source"] = {
    ...templateSource,
    ...snapshotSource,
  };

  test.each([
    ["no source", undefined],
    ["an empty source", {}],
    ["only an undefined selector", { baseImage: undefined }],
    ["a base image and a snapshot", literalConflict],
    ["a base image and a template", { baseImage, templateId }],
    ["a snapshot and a template", spreadConflict],
    ["all three selectors", { baseImage, snapshotId, templateId }],
  ])("rejects %s before the request", async (_name, source) => {
    const h = setup();
    const failure = h.client.createSandbox({ ...validCreate, source } as never);
    await expect(failure).rejects.toBeInstanceOf(OwnSandValidationError);
    await expect(failure).rejects.toMatchObject({
      field: "source",
      message:
        "source must define exactly one of baseImage, snapshotId or templateId",
    });
    expect(h.api.calls).toHaveLength(0);
  });

  test.each([
    [
      "an unspecified base image",
      { baseImage: BaseImage.UNSPECIFIED },
      "source.base_image",
      "source.base_image must not be unspecified",
    ],
    [
      "an unknown base image",
      { baseImage: 9999 },
      "source.base_image",
      "source.base_image is unknown",
    ],
    [
      "a base image enum name",
      { baseImage: "LINUX" },
      "source.base_image",
      "source.base_image must be a base image enum number",
    ],
    [
      "a numeric string base image",
      { baseImage: "0" },
      "source.base_image",
      "source.base_image must be a base image enum number",
    ],
    [
      "a NaN base image",
      { baseImage: Number.NaN },
      "source.base_image",
      "source.base_image must be a base image enum number",
    ],
    [
      "a fractional base image",
      { baseImage: 1.5 },
      "source.base_image",
      "source.base_image must be a base image enum number",
    ],
    [
      "an empty snapshot ID",
      { snapshotId: "" },
      "source.snapshot_id",
      "source.snapshot_id is required",
    ],
    [
      "a snapshot ID that is not a UUID v7",
      { snapshotId: "not-a-uuid" },
      "source.snapshot_id",
      "source.snapshot_id must be a canonical UUID v7",
    ],
    [
      "a snapshot ID of another UUID version",
      { snapshotId: "0192f4b6-7c3a-4def-8abc-0123456789ac" },
      "source.snapshot_id",
      "source.snapshot_id must be a canonical UUID v7",
    ],
    [
      "an empty template ID",
      { templateId: "" },
      "source.template_id",
      "source.template_id is required",
    ],
    [
      "a template ID that is not a UUID v7",
      { templateId: "not-a-uuid" },
      "source.template_id",
      "source.template_id must be a canonical UUID v7",
    ],
  ])("rejects %s before the request", async (_name, source, field, message) => {
    const h = setup();
    const failure = h.client.createSandbox({
      ...validCreate,
      source,
    } as never);
    await expect(failure).rejects.toBeInstanceOf(OwnSandValidationError);
    await expect(failure).rejects.toMatchObject({ field, message });
    expect(h.api.calls).toHaveLength(0);
  });

  test.each([
    [{ baseImage }, { case: "baseImage", value: baseImage }],
    [{ snapshotId }, { case: "snapshotId", value: snapshotId }],
    [{ templateId }, { case: "templateId", value: templateId }],
    [
      { baseImage: undefined, snapshotId },
      { case: "snapshotId", value: snapshotId },
    ],
    [
      { baseImage, snapshotId: undefined, templateId: undefined },
      { case: "baseImage", value: baseImage },
    ],
    [
      { baseImage: undefined, snapshotId, templateId: undefined },
      { case: "snapshotId", value: snapshotId },
    ],
    [
      { baseImage: undefined, snapshotId: undefined, templateId },
      { case: "templateId", value: templateId },
    ],
  ] as const)(
    "sends source %j as the matching oneof",
    async (source, oneof) => {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", (request) => {
        expect(request.source?.source).toEqual(oneof);
        return {
          sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
        };
      });
      const sandbox = await h.client.createSandbox({ ...validCreate, source });
      expect(sandbox.sandboxId).toBe(SANDBOX);
      expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
      sandbox.close();
    },
  );

  test.each([
    ["an unknown priority", { priority: 4 }, "priority"],
    ["a zero queue wait", { maxQueueWait: 0 }, "max_queue_wait"],
    [
      "an excessive queue wait",
      { maxQueueWait: 24 * HOUR + 1 },
      "max_queue_wait",
    ],
    ["a subnanosecond queue wait", { maxQueueWait: 1e-7 }, "max_queue_wait"],
    ["a missing idle TTL", { idleTtl: undefined }, "idle_ttl"],
    ["a null max TTL", { maxTtl: null }, "max_ttl"],
    ["a zero max TTL", { maxTtl: 0 }, "max_ttl"],
    [
      "an idle TTL above 7 days without a max TTL",
      { idleTtl: 7 * 24 * HOUR + 1, maxTtl: undefined },
      "idle_ttl",
    ],
    ["a zero idle TTL", { idleTtl: 0 }, "idle_ttl"],
    ["an idle TTL below one nanosecond", { idleTtl: 1e-7 }, "idle_ttl"],
    [
      "a max TTL below one nanosecond",
      { maxTtl: 1e-7, idleTtl: 1e-6 },
      "max_ttl",
    ],
    ["an idle TTL above the max TTL", { idleTtl: 3 * HOUR }, "idle_ttl"],
    ["a max TTL above 7 days", { maxTtl: 7 * 24 * HOUR + 1 }, "max_ttl"],
    [
      "zero vCPUs",
      { resources: { vcpuCount: 0, memoryMib: 1, diskGib: 1 } },
      "resources.vcpu_count",
    ],
  ])("rejects %s before the request", async (_name, override, field) => {
    const h = setup();
    const error = await h.client
      .createSandbox({ ...validCreate, ...override } as never)
      .catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandValidationError);
    expect(error.field).toBe(field);
    expect(h.api.calls).toHaveLength(0);
  });

  test.each([
    ["a label key", { "a\0b": "v" }, "keys must not contain a NUL byte"],
    ["a label value", { k: "a\0b" }, "values must not contain a NUL byte"],
    [
      "a NUL key and a NUL value",
      { "a\0b": "c\0d" },
      "keys must not contain a NUL byte",
    ],
  ])(
    "rejects a NUL byte in %s before the request",
    async (_n, labels, rule) => {
      const h = setup();
      const error = await h.client
        .createSandbox({ ...validCreate, labels })
        .catch((e) => e);
      expect(error).toBeInstanceOf(OwnSandValidationError);
      expect(error.field).toBe("labels");
      expect(error.message).toContain(rule);
      // The message names the rule and never the label.
      expect(error.message).not.toContain("a\0b");
      expect(error.message).not.toContain("c\0d");
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test.each([
    ["key", { "\ud800": "first", "\ufffd": "second", example: "valid" }],
    ["value", { example: "label-value\udfff" }],
  ] as const)(
    "rejects a lone surrogate in a label %s before the request",
    async (_name, labels) => {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", () => ({
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      }));
      await expect(
        h.client.createSandbox({ ...validCreate, labels }),
      ).rejects.toMatchObject({
        name: "OwnSandValidationError",
        field: "labels",
        message: "labels must be valid UTF-8",
      });
      expect(h.api.calls).toHaveLength(0);
    },
  );

  test("preserves well-formed Unicode and other control characters in labels", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const labels = {
      "k\u0001": "a\u0001b\n",
      "key😀": "\ufffd",
      "key\ufffd": "😀",
    };
    await h.client.createSandbox({ ...validCreate, labels });
    const req = h.api.callsOf("CreateSandbox")[0]!.request as any;
    expect(req.labels).toEqual(labels);
  });

  const MAX_INT64 = 2n ** 63n - 1n;
  const goodResources = { vcpuCount: 2, memoryMib: 2048, diskGib: 10 };
  test.each([
    ["a fractional vCPU count", { vcpuCount: 1.5 }, "resources.vcpu_count"],
    ["a NaN vCPU count", { vcpuCount: NaN }, "resources.vcpu_count"],
    ["an infinite vCPU count", { vcpuCount: Infinity }, "resources.vcpu_count"],
    ["a vCPU count of 2**31", { vcpuCount: 2 ** 31 }, "resources.vcpu_count"],
    ["a negative vCPU count", { vcpuCount: -1 }, "resources.vcpu_count"],
    ["a fractional memory size", { memoryMib: 512.5 }, "resources.memory_mib"],
    ["a NaN memory size", { memoryMib: NaN }, "resources.memory_mib"],
    ["a zero memory size", { memoryMib: 0 }, "resources.memory_mib"],
    ["a negative memory size", { memoryMib: -1 }, "resources.memory_mib"],
    ["a zero bigint memory size", { memoryMib: 0n }, "resources.memory_mib"],
    [
      "a memory size of 2**63 as a number",
      { memoryMib: 2 ** 63 },
      "resources.memory_mib",
    ],
    [
      "a memory size of 2**53 as a number",
      { memoryMib: 2 ** 53 },
      "resources.memory_mib",
    ],
    [
      "a memory size of 2n**63n",
      { memoryMib: 2n ** 63n },
      "resources.memory_mib",
    ],
  ])("rejects %s before the request", async (_name, resources, field) => {
    const h = setup();
    const error = await h.client
      .createSandbox({
        ...validCreate,
        resources: { ...goodResources, ...resources },
      } as never)
      .catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandValidationError);
    expect(error.field).toBe(field);
    expect(h.api.calls).toHaveLength(0);
  });

  test.each([
    ["a number one GiB above the disk limit", 8_589_934_592],
    ["a bigint one GiB above the disk limit", 8_589_934_592n],
    ["a disk size of 2n**40n", 2n ** 40n],
    ["the signed int64 maximum as a disk size", MAX_INT64],
    ["an unsafe number disk size", Number.MAX_SAFE_INTEGER + 1],
    ["a fractional disk size", 0.5],
    ["a NaN disk size", NaN],
    ["a disk size of 2**63", 2 ** 63],
    ["a disk size of 2n**63n", 2n ** 63n],
  ])("rejects %s before the request", async (_name, diskGib) => {
    const h = setup();
    const error = await h.client
      .createSandbox({
        ...validCreate,
        resources: { ...goodResources, diskGib },
      })
      .catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandValidationError);
    expect(error.field).toBe("resources.disk_gib");
    expect(error.message).toBe(
      "resources.disk_gib must be an integer from 1 to 8589934591",
    );
    expect(h.api.calls).toHaveLength(0);
  });

  test("keeps the zero and negative resource messages", async () => {
    const h = setup();
    const messages = await Promise.all(
      [
        { vcpuCount: 0 },
        { memoryMib: -1 },
        { diskGib: 0 },
        { diskGib: 0n },
        { diskGib: -1 },
      ].map((resources) =>
        h.client
          .createSandbox({
            ...validCreate,
            resources: { ...goodResources, ...resources },
          })
          .catch((e) => e.message),
      ),
    );
    expect(messages).toEqual([
      "resources.vcpu_count must be greater than zero",
      "resources.memory_mib must be greater than zero",
      "resources.disk_gib must be greater than zero",
      "resources.disk_gib must be greater than zero",
      "resources.disk_gib must be greater than zero",
    ]);
    expect(h.api.calls).toHaveLength(0);
  });

  test("never puts the rejected resource value in the error", async () => {
    const h = setup();
    const error = await h.client
      .createSandbox({
        ...validCreate,
        resources: { ...goodResources, memoryMib: 123456.789 },
      } as never)
      .catch((e) => e);
    expect(error.message).not.toContain("123456");
  });

  type Resources = CreateSandboxInput["resources"];
  const acceptedResources: [
    name: string,
    resources: Partial<Resources>,
    want: { vcpuCount: number; memoryMib: bigint; diskGib: bigint },
  ][] = [
    [
      "the largest vCPU count",
      { vcpuCount: 2 ** 31 - 1 },
      { vcpuCount: 2 ** 31 - 1, memoryMib: 2048n, diskGib: 10n },
    ],
    [
      "the largest safe integer sizes",
      {
        memoryMib: Number.MAX_SAFE_INTEGER,
        diskGib: 8_589_934_591,
      },
      {
        vcpuCount: 2,
        memoryMib: BigInt(Number.MAX_SAFE_INTEGER),
        diskGib: 8_589_934_591n,
      },
    ],
    [
      "bigint sizes",
      { memoryMib: 4096n, diskGib: 20n },
      { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
    ],
    [
      "the largest bigint sizes",
      { memoryMib: MAX_INT64, diskGib: 8_589_934_591n },
      { vcpuCount: 2, memoryMib: MAX_INT64, diskGib: 8_589_934_591n },
    ],
    [
      "the disk limit as a number",
      { memoryMib: 4096, diskGib: 8_589_934_591 },
      { vcpuCount: 2, memoryMib: 4096n, diskGib: 8_589_934_591n },
    ],
    [
      "the disk limit as a bigint",
      { memoryMib: 4096n, diskGib: 8_589_934_591n },
      { vcpuCount: 2, memoryMib: 4096n, diskGib: 8_589_934_591n },
    ],
    [
      "the memory limit with a small disk",
      { memoryMib: MAX_INT64, diskGib: 1n },
      { vcpuCount: 2, memoryMib: MAX_INT64, diskGib: 1n },
    ],
    [
      "a bigint size next to a number size",
      { memoryMib: 4096n, diskGib: 20 },
      { vcpuCount: 2, memoryMib: 4096n, diskGib: 20n },
    ],
  ];
  test.each(acceptedResources)("accepts %s", async (_name, resources, want) => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    await h.client.createSandbox({
      ...validCreate,
      resources: { ...goodResources, ...resources },
    });
    const req = h.api.callsOf("CreateSandbox")[0]!.request as any;
    expect(req.resources.vcpuCount).toBe(want.vcpuCount);
    expect(req.resources.memoryMib).toBe(want.memoryMib);
    expect(req.resources.diskGib).toBe(want.diskGib);
  });

  test("accepts a max TTL of exactly 7 days", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const sandbox = await h.client.createSandbox({
      ...validCreate,
      maxTtl: 7 * 24 * HOUR,
    });
    expect(sandbox.sandboxId).toBe(SANDBOX);
    const req = h.api.callsOf("CreateSandbox")[0]!.request as any;
    expect(req.maxTtl.seconds).toBe(604800n);
  });

  test("sends no max TTL for a sandbox without a maximum lifetime", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const { maxTtl: _maxTtl, ...input } = validCreate;
    await h.client.createSandbox({ ...input, idleTtl: 7 * 24 * HOUR });
    const req = h.api.callsOf("CreateSandbox")[0]!.request as any;
    expect(req.maxTtl).toBeUndefined();
    expect(req.idleTtl.seconds).toBe(604800n);
  });

  test.each([
    [0.5, 0n, 500_000],
    [1.5, 0n, 1_500_000],
    [1000.25, 1n, 250_000],
    [1.0000004, 0n, 1_000_000 + 0],
  ])(
    "keeps the fractional part of a %s ms TTL on the wire",
    async (ms, seconds, nanos) => {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", () => ({
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      }));
      await h.client.createSandbox({
        ...validCreate,
        idleTtl: ms,
        maxTtl: HOUR,
      });
      const req = h.api.callsOf("CreateSandbox")[0]!.request as any;
      expect(req.idleTtl.seconds).toBe(seconds);
      expect(req.idleTtl.nanos).toBe(nanos);
    },
  );

  test("compares the TTL ordering on the precise values", async () => {
    const h = setup();
    const error = await h.client
      .createSandbox({ ...validCreate, idleTtl: 1.5, maxTtl: 1.4 })
      .catch((e) => e);
    expect(error).toBeInstanceOf(OwnSandValidationError);
    expect(error.field).toBe("idle_ttl");
    expect(h.api.calls).toHaveLength(0);
  });

  test("reuses one idempotency key for every retry of a create", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw new LostResponse();
      if (call.index === 1) throw new ConnectError("restart", Code.Unavailable);
      return { sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING } };
    });
    await h.clock.run(h.client.createSandbox(validCreate));
    const keys = h.api
      .callsOf("CreateSandbox")
      .map((c) => (c.request as any).idempotencyKey);
    expect(keys).toHaveLength(3);
    expect(new Set(keys).size).toBe(1);
    expect(isUuidV7(keys[0])).toBe(true);
    // A second logical create has a new key.
    await h.clock.run(h.client.createSandbox(validCreate));
    const all = h.api
      .callsOf("CreateSandbox")
      .map((c) => (c.request as any).idempotencyKey);
    expect(new Set(all).size).toBe(2);
  });

  test("hands the original create request to onCreateRequest once", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
      if (call.index === 0) throw new LostResponse();
      return { sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING } };
    });
    const seen: unknown[] = [];
    await h.clock.run(
      h.client.createSandbox({
        ...validCreate,
        onCreateRequest: (request) => {
          seen.push(request);
        },
      }),
    );
    const sent = h.api.callsOf("CreateSandbox").map((c) => c.request as any);
    expect(sent).toHaveLength(2);
    expect(seen).toHaveLength(1);
    expect((seen[0] as any).idempotencyKey).toBe(sent[0].idempotencyKey);
    expect((seen[0] as any).organizationId).toBe(sent[0].organizationId);
  });

  describe("keeps the placement of the invocation across retries", () => {
    const DEVICE_1 = "0190b5a0-0000-7000-8000-0000000000d1";
    const DEVICE_2 = "0190b5a0-0000-7000-8000-0000000000d2";

    // Creates a sandbox whose first attempt loses its reply. `afterFirst` runs
    // when the first request reaches the service, so a caller change to its
    // placement falls between the first attempt and the retry.
    async function createWithMutation(
      placement: CreateSandboxInput["placement"],
      afterFirst: () => void,
    ) {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
        if (call.index === 0) {
          afterFirst();
          throw new LostResponse();
        }
        return {
          sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
        };
      });
      await h.clock.run(h.client.createSandbox({ ...validCreate, placement }));
      const sent = h.api.callsOf("CreateSandbox").map((c) => c.request as any);
      expect(sent).toHaveLength(2);
      const bodies = sent.map((r) => toBinary(CreateSandboxRequestSchema, r));
      return { sent, bodies };
    }

    test("sends equal bodies when the caller changes a typed placement", async () => {
      const typed = create(PlacementSchema, {
        deviceId: DEVICE_1,
        hostOs: HostOs.LINUX,
      });
      const { sent, bodies } = await createWithMutation(typed, () => {
        typed.deviceId = DEVICE_2;
        typed.hostOs = undefined;
      });
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[1].placement.deviceId).toBe(DEVICE_1);
      expect(sent[1].placement.hostOs).toBe(HostOs.LINUX);
      expect(sent[1].idempotencyKey).toBe(sent[0].idempotencyKey);
    });

    test("keeps an optional field that was absent at the call absent", async () => {
      const typed = create(PlacementSchema, { deviceId: DEVICE_1 });
      const { sent, bodies } = await createWithMutation(typed, () => {
        typed.arch = Arch.AMD64;
      });
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[1].placement.deviceId).toBe(DEVICE_1);
      expect(sent[1].placement.arch).toBeUndefined();
    });

    test("sends equal bodies when the caller changes a plain placement", async () => {
      const plain = { deviceId: DEVICE_1, arch: Arch.AMD64 };
      const { sent, bodies } = await createWithMutation(plain, () => {
        plain.deviceId = DEVICE_2;
        (plain as { hostOs?: HostOs }).hostOs = HostOs.LINUX;
      });
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[1].placement.deviceId).toBe(DEVICE_1);
      expect(sent[1].placement.hostOs).toBeUndefined();
    });

    test("sends the same placement for a typed and a plain placement", async () => {
      const fields = {
        deviceId: DEVICE_1,
        hostOs: HostOs.LINUX,
        arch: Arch.AMD64,
      };
      const typed = await createWithMutation(
        create(PlacementSchema, fields),
        () => {},
      );
      const plain = await createWithMutation({ ...fields }, () => {});
      const placementBytes = (r: any) => toBinary(PlacementSchema, r.placement);
      expect(placementBytes(plain.sent[0])).toEqual(
        placementBytes(typed.sent[0]),
      );
      expect(placementBytes(typed.sent[1])).toEqual(
        placementBytes(typed.sent[0]),
      );
    });

    test("keeps an empty placement empty", async () => {
      const typed = create(PlacementSchema);
      const { sent, bodies } = await createWithMutation(typed, () => {
        typed.deviceId = DEVICE_2;
      });
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[0].placement).toBeDefined();
      expect(sent[1].placement).toBeDefined();
      expect(sent[1].placement.deviceId).toBeUndefined();
      const plain = await createWithMutation({}, () => {});
      expect(plain.sent[0].placement).toBeDefined();
    });

    test("keeps an omitted placement omitted", async () => {
      const { sent, bodies } = await createWithMutation(undefined, () => {});
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[0].placement).toBeUndefined();
      expect(sent[1].placement).toBeUndefined();
    });

    test("keeps the unknown fields of a typed placement", async () => {
      // Field 15 as a varint is not in the schema; decoding keeps it unknown.
      const wire = new Uint8Array([
        0x0a,
        DEVICE_1.length,
        ...Buffer.from(DEVICE_1),
      ]);
      const typed = fromBinary(
        PlacementSchema,
        new Uint8Array([...wire, 0x78, 0x07]),
      );
      const { sent, bodies } = await createWithMutation(typed, () => {
        typed.deviceId = DEVICE_2;
      });
      expect(bodies[1]).toEqual(bodies[0]);
      expect(sent[1].placement.deviceId).toBe(DEVICE_1);
      expect(sent[1].placement.$unknown).toHaveLength(1);
    });
  });

  test("does not call onCreateRequest when validation fails", async () => {
    const h = setup();
    const seen: unknown[] = [];
    await h.client
      .createSandbox({
        ...validCreate,
        idleTtl: 1.5,
        maxTtl: 1.4,
        onCreateRequest: (request) => {
          seen.push(request);
        },
      })
      .catch(() => {});
    expect(seen).toHaveLength(0);
    expect(h.api.calls).toHaveLength(0);
  });

  describe("an asynchronous onCreateRequest", () => {
    const answer = () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    });

    // Runs the body with an unhandledRejection listener. Node reports an
    // unhandled rejection after a macrotask turn, so wait for one before the
    // listener is removed.
    async function withoutUnhandled(body: () => Promise<void>) {
      const unhandled: unknown[] = [];
      const onUnhandled = (e: unknown) => unhandled.push(e);
      process.on("unhandledRejection", onUnhandled);
      try {
        await body();
        await nextMacrotask();
        await nextMacrotask();
      } finally {
        process.off("unhandledRejection", onUnhandled);
      }
      expect(unhandled).toEqual([]);
    }

    test("sends no request until the hook settles", async () => {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", answer);
      let release!: () => void;
      const held = new Promise<void>((resolve) => (release = resolve));
      const seen: unknown[] = [];
      const created = h.client.createSandbox({
        ...validCreate,
        onCreateRequest: async (request) => {
          seen.push(request);
          await held;
        },
      });
      await h.clock.settle();
      expect(seen).toHaveLength(1);
      expect(h.api.callsOf("CreateSandbox")).toHaveLength(0);
      release();
      await h.clock.run(created);
      const sent = h.api.callsOf("CreateSandbox").map((c) => c.request as any);
      expect(sent).toHaveLength(1);
      expect(sent[0].idempotencyKey).toBe((seen[0] as any).idempotencyKey);
      expect(seen).toHaveLength(1);
    });

    test("fails the create with the rejection and sends no request", async () => {
      await withoutUnhandled(async () => {
        const h = setup();
        h.api.unary(SandboxService, "CreateSandbox", answer);
        const failure = new Error("persist failed");
        await expect(
          h.clock.run(
            h.client.createSandbox({
              ...validCreate,
              onCreateRequest: async () => {
                throw failure;
              },
            }),
          ),
        ).rejects.toBe(failure);
        expect(h.api.calls).toHaveLength(0);
      });
    });

    test("fails the create with the abort reason while the hook is pending", async () => {
      await withoutUnhandled(async () => {
        const h = setup();
        h.api.unary(SandboxService, "CreateSandbox", answer);
        let rejectHook!: (error: Error) => void;
        const abort = new AbortController();
        const outcome = h.client
          .createSandbox({
            ...validCreate,
            signal: abort.signal,
            onCreateRequest: () =>
              new Promise<void>((_, reject) => (rejectHook = reject)),
          })
          .catch((e) => e);
        await h.clock.settle();
        const reason = new Error("caller gave up");
        abort.abort(reason);
        expect(await outcome).toBe(reason);
        // A rejection after the abort is consumed, not unhandled.
        rejectHook(new Error("persist failed late"));
        await h.clock.settle();
        expect(h.api.calls).toHaveLength(0);
      });
    });

    // Starts a create whose hook replaces the signal on the caller's input, as
    // a caller that reuses the input for another create does, and stays
    // pending until `release` is called.
    function createWithReplacedSignal() {
      const h = setup();
      h.api.unary(SandboxService, "CreateSandbox", answer);
      const original = new AbortController();
      const replacement = new AbortController();
      let release!: () => void;
      const held = new Promise<void>((resolve) => (release = resolve));
      const input: CreateSandboxInput = {
        ...validCreate,
        signal: original.signal,
        onCreateRequest: () => {
          input.signal = replacement.signal;
          return held;
        },
      };
      const created = h.client.createSandbox(input);
      let settled = false;
      const outcome = created
        .catch((e: unknown) => e)
        .finally(() => (settled = true));
      return {
        h,
        original,
        replacement,
        release,
        created,
        outcome,
        isSettled: () => settled,
      };
    }

    test("observes an abort of the original signal after the hook replaces it", async () => {
      await withoutUnhandled(async () => {
        const create = createWithReplacedSignal();
        await create.h.clock.settle();
        const reason = new Error("caller gave up");
        create.original.abort(reason);
        await create.h.clock.settle();
        expect(create.isSettled()).toBe(true);
        expect(await create.outcome).toBe(reason);
        expect(create.h.api.calls).toHaveLength(0);
      });
    });

    test("ignores an abort of a signal that replaced the original one", async () => {
      await withoutUnhandled(async () => {
        const create = createWithReplacedSignal();
        await create.h.clock.settle();
        create.replacement.abort(new Error("another create gave up"));
        await create.h.clock.settle();
        expect(create.isSettled()).toBe(false);
        expect(create.h.api.calls).toHaveLength(0);
        create.release();
        await create.h.clock.run(create.created);
        expect(create.h.api.callsOf("CreateSandbox")).toHaveLength(1);
      });
    });
  });

  describe("a forced PEER_TO_PEER transport without WebRTC", () => {
    const answer = () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    });

    test.each([
      ["webrtc: false", { webrtc: false as const }],
      // The Node.js test runtime has no RTCPeerConnection of its own.
      ["no runtime RTCPeerConnection", { webrtc: undefined }],
    ])(
      "rejects createSandbox with a config error before CreateSandbox (%s)",
      async (_name, webrtc) => {
        const h = setup({
          transport: DataPathTransport.PEER_TO_PEER,
          ...webrtc,
        });
        h.api.unary(SandboxService, "CreateSandbox", answer);
        const error = await h.clock
          .run(h.client.createSandbox(validCreate))
          .catch((e) => e);
        expect(error).toBeInstanceOf(OwnSandConfigError);
        expect(error.message).toBe(
          "PEER_TO_PEER transport needs a WebRTC implementation",
        );
        expect(h.api.callsOf("CreateSandbox")).toHaveLength(0);
        expect(h.api.calls).toHaveLength(0);
      },
    );

    test("still throws from sandbox(id)", () => {
      const h = setup({ transport: DataPathTransport.PEER_TO_PEER });
      expect(() => h.client.sandbox(SANDBOX)).toThrow(OwnSandConfigError);
      expect(h.api.calls).toHaveLength(0);
    });

    test.each([
      ["the default transport", undefined],
      ["the RELAY transport", DataPathTransport.RELAY],
    ])("still creates a sandbox with %s", async (_name, transport) => {
      const h = setup({ transport });
      h.api.unary(SandboxService, "CreateSandbox", answer);
      const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
      expect(sandbox.sandboxId).toBe(SANDBOX);
      expect(sandbox.transport).toBe(DataPathTransport.RELAY);
      expect(h.api.callsOf("CreateSandbox")).toHaveLength(1);
    });
  });

  describe("the 60-second retry window", () => {
    const created = {
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    };

    /** Registers a CreateSandbox fake and records the virtual time of each call. */
    function recorded(
      h: ReturnType<typeof setup>,
      handler: (call: { index: number }) => unknown,
    ): number[] {
      const times: number[] = [];
      h.api.unary(SandboxService, "CreateSandbox", (_req, call) => {
        times.push(h.clock.now());
        return handler(call) as never;
      });
      return times;
    }
    const gaps = (times: number[]) =>
      times.slice(1).map((t, i) => t - times[i]!);
    const keysOf = (h: ReturnType<typeof setup>) =>
      new Set(
        h.api
          .callsOf("CreateSandbox")
          .map((c) => (c.request as any).idempotencyKey),
      );

    test("retries more than four lost responses with one key and the back-off schedule", async () => {
      const h = setup();
      const times = recorded(h, (call) => {
        if (call.index >= 6) return created;
        if (call.index % 2 === 0) throw new LostResponse();
        throw new ConnectError("restart", Code.Unavailable);
      });
      const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
      expect(sandbox.sandboxId).toBe(SANDBOX);
      expect(times).toHaveLength(7);
      expect(gaps(times)).toEqual([250, 500, 1000, 2000, 4000, 5000]);
      expect(keysOf(h).size).toBe(1);
    });

    test("retries a deadline_exceeded with the same key", async () => {
      const h = setup();
      recorded(h, (call) => {
        if (call.index === 0) {
          throw new ConnectError("too slow", Code.DeadlineExceeded);
        }
        return created;
      });
      await h.clock.run(h.client.createSandbox(validCreate));
      expect(h.api.callsOf("CreateSandbox")).toHaveLength(2);
      expect(keysOf(h).size).toBe(1);
    });

    test("waits at least the retry_after of a rate limit", async () => {
      const h = setup();
      const times = recorded(h, (call) => {
        if (call.index === 0) {
          throw ownsandError(Code.ResourceExhausted, "rate limited", {
            retryAfterMs: 10_000,
          });
        }
        return created;
      });
      await h.clock.run(h.client.createSandbox(validCreate));
      expect(gaps(times)).toEqual([10_000]);
    });

    test("returns the failure at once when the retry_after is longer than the window", async () => {
      const h = setup();
      const times = recorded(h, () => {
        throw ownsandError(Code.ResourceExhausted, "rate limited", {
          retryAfterMs: 120_000,
        });
      });
      const error = await h.clock
        .run(h.client.createSandbox(validCreate))
        .catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.ResourceExhausted);
      expect(h.clock.now()).toBe(0);
      expect(times).toEqual([0]);
    });

    test("ends with the last failure within 60 seconds when every attempt is unavailable", async () => {
      const h = setup();
      const times = recorded(h, (call) => {
        throw new ConnectError(`down ${call.index}`, Code.Unavailable);
      });
      const error = await h.clock
        .run(h.client.createSandbox(validCreate))
        .catch((e) => e);
      expect(error).toBeInstanceOf(ConnectError);
      expect(error.code).toBe(Code.Unavailable);
      expect(error.rawMessage).toBe(`down ${times.length - 1}`);
      expect(h.clock.now()).toBeLessThanOrEqual(60_000);
      expect(times.length).toBeGreaterThan(4);
      expect(keysOf(h).size).toBe(1);
    });

    test("a caller abort during the back-off rejects with the caller's reason and sends no further call", async () => {
      const h = setup();
      const times = recorded(h, () => {
        throw new ConnectError("down", Code.Unavailable);
      });
      const abort = new AbortController();
      const reason = new Error("caller gave up");
      let settled = false;
      const outcome = h.client
        .createSandbox({ ...validCreate, signal: abort.signal })
        .catch((e) => e)
        .then((result) => {
          settled = true;
          return result;
        });
      await h.clock.advance(700);
      expect(times).toEqual([0, 250]);
      expect(settled).toBe(false);
      // The abort must end the call at once, with no virtual time passing.
      abort.abort(reason);
      await h.clock.settle();
      expect(settled).toBe(true);
      expect(await outcome).toBe(reason);
      expect(times).toEqual([0, 250]);
      await h.clock.advance(60_000);
      expect(times).toEqual([0, 250]);
    });

    test("keeps the signal of each create when the caller reuses and changes one input", async () => {
      const h = setup();
      const times = recorded(h, () => {
        throw new ConnectError("down", Code.Unavailable);
      });
      const first = new AbortController();
      const second = new AbortController();
      const reason = new Error("first gave up");
      const input: CreateSandboxInput = {
        ...validCreate,
        signal: first.signal,
      };
      const firstOutcome = h.client.createSandbox(input).catch((e) => e);
      // The second create changes the shared input while the first is still
      // in its first attempt, before the first reaches its back-off.
      input.signal = second.signal;
      const secondOutcome = h.client.createSandbox(input).catch((e) => e);
      await h.clock.advance(100);
      first.abort(reason);
      await h.clock.settle();
      expect(await firstOutcome).toBe(reason);
      const callsAfterAbort = times.length;
      // Only the second create keeps retrying.
      await h.clock.advance(3_000);
      expect(times.length).toBeGreaterThan(callsAfterAbort);
      const secondReason = new Error("second gave up");
      second.abort(secondReason);
      await h.clock.settle();
      expect(await secondOutcome).toBe(secondReason);
    });

    test("leaves no listener on the caller's signal and no timer after the create", async () => {
      const h = setup();
      // The retry-window timer only aborts a private controller, so advancing
      // the clock cannot show a leaked timer. Count the sleeps that have not
      // settled instead: the window timer settles only when its controller is
      // aborted or its time is up.
      let pending = 0;
      const sleep = h.clock.sleep.bind(h.clock);
      h.clock.sleep = (ms, signal) => {
        pending++;
        return sleep(ms, signal).finally(() => {
          pending--;
        });
      };
      recorded(h, (call) => {
        if (call.index === 0) throw new LostResponse();
        return created;
      });
      const abort = new AbortController();
      const before = getEventListeners(abort.signal, "abort").length;
      await h.clock.run(
        h.client.createSandbox({ ...validCreate, signal: abort.signal }),
      );
      await h.clock.settle();
      expect(getEventListeners(abort.signal, "abort")).toHaveLength(before);
      expect(pending).toBe(0);
    });
  });

  test("sends queue options and polls through queued and creating", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.QUEUED },
    }));
    const states = [
      SandboxState.QUEUED,
      SandboxState.CREATING,
      SandboxState.RUNNING,
    ];
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => ({
      sandbox: { sandboxId: SANDBOX, state: states[call.index]! },
    }));
    const sandbox = await h.client.createSandbox({
      ...validCreate,
      priority: SandboxPriority.HIGH,
      maxQueueWait: 24 * HOUR,
    });
    expect(h.api.callsOf("CreateSandbox")[0]!.request).toMatchObject({
      priority: SandboxPriority.HIGH,
      maxQueueWait: { seconds: 86400n },
    });
    expect((await h.clock.run(sandbox.waitUntilStable())).state).toBe(
      SandboxState.RUNNING,
    );
  });

  test("waits until the sandbox is stable", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    // Virtual time of every GetSandbox read, relative to the start of the wait.
    const readTimes: number[] = [];
    let waitStart = 0;
    h.api.unary(SandboxService, "GetSandbox", (_req, call) => {
      readTimes.push(h.clock.now() - waitStart);
      return {
        sandbox: {
          sandboxId: SANDBOX,
          state: call.index < 2 ? SandboxState.CREATING : SandboxState.RUNNING,
        },
      };
    });
    const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
    waitStart = h.clock.now();
    const stable = await h.clock.run(sandbox.waitUntilStable());
    expect(stable.state).toBe(SandboxState.RUNNING);
    expect(sandbox.info?.state).toBe(SandboxState.RUNNING);
    // The default interval is 1000 ms: reads happen at 0, 1000 and 2000 ms, so
    // a skipped or uneven wait fails even when the terminal state matches.
    expect(readTimes).toEqual([0, 1000, 2000]);
  });

  test("waitUntilStable() retries transient statuses and lost responses at the poll interval", async () => {
    const h = setup();
    const pollMs = 30_000;
    const readTimes: number[] = [];
    h.api.unary(SandboxService, "GetSandbox", (_request, call) => {
      readTimes.push(h.clock.now());
      if (call.index === 1) throw new ConnectError("down", Code.Unavailable);
      if (call.index === 2) throw new LostResponse();
      return {
        sandbox: {
          sandboxId: SANDBOX,
          state:
            call.index === 0 ? SandboxState.CREATING : SandboxState.RUNNING,
        },
      };
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const stable = await h.clock.run(sandbox.waitUntilStable({ pollMs }));
    expect(stable.state).toBe(SandboxState.RUNNING);
    expect(sandbox.info).toBe(stable);
    expect(readTimes).toEqual([0, pollMs, 2 * pollMs, 3 * pollMs]);
  });

  test.each([
    [
      "permission denied",
      () => {
        throw new ConnectError("forbidden", Code.PermissionDenied);
      },
      "[permission_denied] forbidden",
    ],
    ["missing sandbox", () => ({}), "the response carried no sandbox"],
  ] as const)(
    "waitUntilStable() stops on %s",
    async (_name, handler, message) => {
      const h = setup();
      h.api.unary(SandboxService, "GetSandbox", handler);
      const sandbox = h.client.sandbox(SANDBOX);
      await expect(h.clock.run(sandbox.waitUntilStable())).rejects.toThrow(
        message,
      );
      expect(h.clock.now()).toBe(0);
      expect(h.api.callsOf("GetSandbox")).toHaveLength(1);
    },
  );

  test("waitUntilStable() cancels a pending retry with the caller's reason", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", () => {
      throw new ConnectError("down", Code.Unavailable);
    });
    const sandbox = h.client.sandbox(SANDBOX);
    const controller = new AbortController();
    const outcome = sandbox
      .waitUntilStable({ signal: controller.signal })
      .catch((error) => error);
    await h.clock.advance(1000);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(2);
    const reason = new Error("caller gave up");
    controller.abort(reason);
    await h.clock.advance(5000);
    expect(await outcome).toBe(reason);
    expect(h.api.callsOf("GetSandbox")).toHaveLength(2);
  });

  test("rejects an unusable poll interval before any request", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    let gets = 0;
    h.api.unary(SandboxService, "GetSandbox", () => {
      gets++;
      return { sandbox: { sandboxId: SANDBOX, state: SandboxState.RUNNING } };
    });
    const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
    const before = gets;
    for (const pollMs of [Number.NaN, Number.POSITIVE_INFINITY, -1]) {
      await expect(sandbox.waitUntilStable({ pollMs })).rejects.toBeInstanceOf(
        OwnSandValidationError,
      );
    }
    expect(gets).toBe(before);
  });

  test("waitUntilStable() keeps the signal it was called with when the options change", async () => {
    const h = setup();
    h.api.unary(SandboxService, "CreateSandbox", () => ({
      sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
    }));
    const reason = new Error("caller gave up");
    const abort = new AbortController();
    const options: { pollMs: number; signal?: AbortSignal } = {
      pollMs: 1000,
      signal: abort.signal,
    };
    let gets = 0;
    h.api.unary(SandboxService, "GetSandbox", () => {
      gets++;
      // The caller replaces the signal while the poll waits for the interval.
      options.signal = undefined;
      return {
        sandbox: { sandboxId: SANDBOX, state: SandboxState.CREATING },
      };
    });
    const sandbox = await h.clock.run(h.client.createSandbox(validCreate));
    const outcome = sandbox.waitUntilStable(options).catch((e) => e);
    await nextMacrotask();
    expect(gets).toBe(1);
    abort.abort(reason);
    // Without the original signal the wait ignores the abort and polls again
    // after the interval, so the outcome stays pending past the advance.
    const settled = await Promise.race([
      outcome,
      h.clock.advance(5000).then(() => "still polling"),
    ]);
    expect(settled).toBe(reason);
    expect(gets).toBe(1);
  });

  describe("a poll reply after the caller canceled", () => {
    const reason = new Error("caller gave up");

    /**
     * A client whose fetch ignores the abort signal. While `hold()` is armed,
     * it holds every reply until `release()`.
     */
    function ignoringAbort() {
      let gate: Promise<void> | undefined;
      let open = (): void => {};
      const h: Harness = setup({
        fetch: async (input, init) => {
          await gate;
          return h.api.fetch(input, { ...init, signal: undefined });
        },
      });
      return {
        h,
        hold: () => {
          gate = new Promise<void>((resolve) => {
            open = resolve;
          });
        },
        release: () => open(),
      };
    }

    test("Sandbox.get() rejects and keeps the cache when a custom fetch ignores the abort", async () => {
      const { h, hold, release } = ignoringAbort();
      h.state.value = SandboxState.CREATING;
      const sandbox = h.client.sandbox(SANDBOX);
      await sandbox.get();
      const cached = sandbox.info;
      expect(cached?.state).toBe(SandboxState.CREATING);
      hold();
      h.state.value = SandboxState.RUNNING;
      const abort = new AbortController();
      const outcome = sandbox.get(abort.signal).catch((e) => e);
      await nextMacrotask();
      abort.abort(reason);
      release();
      expect(await outcome).toBe(reason);
      expect(sandbox.info).toBe(cached);
    });

    test("waitUntilStable() rejects and keeps the cache when a custom fetch ignores the abort", async () => {
      const { h, hold, release } = ignoringAbort();
      h.state.value = SandboxState.CREATING;
      const sandbox = h.client.sandbox(SANDBOX);
      await sandbox.get();
      const cached = sandbox.info;
      hold();
      h.state.value = SandboxState.RUNNING;
      const abort = new AbortController();
      const outcome = sandbox
        .waitUntilStable({ signal: abort.signal })
        .catch((e) => e);
      await nextMacrotask();
      abort.abort(reason);
      const settled = await Promise.race([
        outcome,
        h.clock.advance(5000).then(() => "still polling"),
      ]);
      release();
      await h.clock.settle();
      expect(settled).toBe(reason);
      expect(sandbox.info).toBe(cached);
    });

    test("rejects and keeps the cache when the logger aborts after the reply is decoded", async () => {
      const abort = new AbortController();
      let armed = false;
      const h = setup({
        logger: (record) => {
          if (armed && record.rpc?.endsWith("/GetSandbox")) {
            abort.abort(reason);
          }
        },
      });
      h.state.value = SandboxState.CREATING;
      const sandbox = h.client.sandbox(SANDBOX);
      await sandbox.get();
      const cached = sandbox.info;
      h.state.value = SandboxState.RUNNING;
      armed = true;
      await expect(sandbox.get(abort.signal)).rejects.toBe(reason);
      expect(sandbox.info).toBe(cached);
    });

    test("a timely reply resolves and updates the cache", async () => {
      const h = setup();
      const sandbox = h.client.sandbox(SANDBOX);
      const abort = new AbortController();
      const got = await sandbox.get(abort.signal);
      expect(got.state).toBe(SandboxState.RUNNING);
      expect(sandbox.info).toBe(got);
    });

    test("a pending fetch that rejects on abort leaves the cache unchanged", async () => {
      const h = setup();
      h.api.unary(SandboxService, "GetSandbox", () => new Promise(() => {}));
      const sandbox = h.client.sandbox(SANDBOX);
      const abort = new AbortController();
      const outcome = sandbox.get(abort.signal).catch((e) => e);
      await nextMacrotask();
      abort.abort(reason);
      expect(await outcome).toBeInstanceOf(Error);
      expect(sandbox.info).toBeUndefined();
    });
  });
});

describe("a lifecycle reply after the caller canceled", () => {
  const reason = new Error("caller gave up");

  const operations = [
    {
      name: "pause",
      rpc: "PauseSandbox",
      run: (sandbox: Sandbox, signal: AbortSignal) => sandbox.pause(signal),
    },
    {
      name: "resume",
      rpc: "ResumeSandbox",
      run: (sandbox: Sandbox, signal: AbortSignal) => sandbox.resume(signal),
    },
    {
      name: "delete",
      rpc: "DeleteSandbox",
      run: (sandbox: Sandbox, signal: AbortSignal) => sandbox.delete(signal),
    },
    {
      name: "snapshot",
      rpc: "CreateSnapshot",
      run: (sandbox: Sandbox, signal: AbortSignal) => sandbox.snapshot(signal),
    },
  ];

  function answerLifecycle(h: Harness): void {
    const reply = (req: { sandboxId: string }) => ({
      sandbox: { sandboxId: req.sandboxId, state: SandboxState.PAUSED },
    });
    h.api.unary(SandboxService, "PauseSandbox", reply);
    h.api.unary(SandboxService, "ResumeSandbox", reply);
    h.api.unary(SandboxService, "DeleteSandbox", reply);
    h.api.unary(SnapshotService, "CreateSnapshot", () => ({
      snapshot: { snapshotId: "snapshot-1" },
    }));
  }

  test.each(operations)(
    "$name() rejects when the logger aborts after the reply is decoded",
    async ({ rpc, run }) => {
      const abort = new AbortController();
      const h = setup({
        logger: (record) => {
          if (record.rpc?.endsWith(`/${rpc}`)) {
            abort.abort(reason);
          }
        },
      });
      answerLifecycle(h);
      const sandbox = h.client.sandbox(SANDBOX);
      await sandbox.get();
      const cached = sandbox.info;
      await expect(run(sandbox, abort.signal)).rejects.toBe(reason);
      expect(h.api.callsOf(rpc)).toHaveLength(1);
      expect(sandbox.info).toBe(cached);
    },
  );

  test.each(operations)(
    "$name() rejects a held reply when a custom fetch ignores the abort",
    async ({ rpc, run }) => {
      let release = (): void => {};
      let gate: Promise<void> | undefined;
      const h: Harness = setup({
        fetch: async (input, init) => {
          await gate;
          return h.api.fetch(input, { ...init, signal: undefined });
        },
      });
      answerLifecycle(h);
      const sandbox = h.client.sandbox(SANDBOX);
      await sandbox.get();
      const cached = sandbox.info;
      gate = new Promise<void>((resolve) => {
        release = resolve;
      });
      const abort = new AbortController();
      const outcome = run(sandbox, abort.signal).catch((e) => e);
      await nextMacrotask();
      abort.abort(reason);
      release();
      expect(await outcome).toBe(reason);
      expect(h.api.callsOf(rpc)).toHaveLength(1);
      expect(sandbox.info).toBe(cached);
    },
  );

  test.each(operations)(
    "$name() resolves a timely reply with a live signal",
    async ({ name, run }) => {
      const h = setup();
      answerLifecycle(h);
      const sandbox = h.client.sandbox(SANDBOX);
      const got = await run(sandbox, new AbortController().signal);
      if (name === "snapshot") {
        expect(got).toMatchObject({ snapshotId: "snapshot-1" });
      } else {
        expect(got).toMatchObject({ state: SandboxState.PAUSED });
        expect(sandbox.info).toBe(got);
      }
    },
  );
});

describe("sandbox ID canonicalization", () => {
  const UPPER = SANDBOX.toUpperCase();

  test("stores a UUID v7 in either hex case in lowercase", () => {
    const h = setup();
    expect(UPPER).not.toBe(SANDBOX);
    expect(h.client.sandbox(UPPER).sandboxId).toBe(SANDBOX);
    expect(h.client.sandbox(SANDBOX).sandboxId).toBe(SANDBOX);
    const mixed = `${SANDBOX.slice(0, 18)}${SANDBOX.slice(18).toUpperCase()}`;
    expect(h.client.sandbox(mixed).sandboxId).toBe(SANDBOX);
  });

  test("keeps a value that is not a UUID v7 unchanged", () => {
    const h = setup();
    for (const value of [
      "My-Sandbox",
      "",
      // A UUID v4 is not a UUID v7.
      "0192F4B6-7C3A-4DEF-8ABC-0123456789AB",
      // A trailing character is not part of a UUID.
      `${UPPER}\n`,
    ]) {
      expect(h.client.sandbox(value).sandboxId).toBe(value);
    }
  });

  test("sends the lowercase ID in unary requests, relay RPCs and the request digest", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", (req) => ({
      sandbox: { sandboxId: req.sandboxId, state: SandboxState.RUNNING },
    }));
    h.api.stream(RelayService, "Exec", function* (req) {
      yield execMsg(ev.accepted());
      yield execMsg(ev.started(req.execId));
      yield execMsg(ev.exited(0));
    });
    const sandbox = h.client.sandbox(UPPER);
    await sandbox.get();
    const handle = sandbox.exec({ command: ["/bin/true"] });
    await h.clock.run(handle.wait());

    expect((h.api.callsOf("GetSandbox")[0]!.request as any).sandboxId).toBe(
      SANDBOX,
    );
    const auth = h.api.callsOf("AuthorizeRelay")[0]!.request as any;
    const exec = h.api.callsOf("Exec")[0]!.request as any;
    expect(auth.sandboxId).toBe(SANDBOX);
    expect(exec.sandboxId).toBe(SANDBOX);
    // The digest equals the digest of the same request with the lowercase ID.
    expect(Buffer.from(auth.requestDigest)).toEqual(
      Buffer.from(requestDigest(execBinding(exec))),
    );
    expect(Buffer.from(auth.requestDigest)).toEqual(
      Buffer.from(requestDigest(execBinding({ ...exec, sandboxId: SANDBOX }))),
    );
  });

  test("sends the lowercase ID in file transfer relay requests", async () => {
    const h = setup();
    h.api.stream(RelayService, "ReadFile", function* () {
      yield file.accepted();
      yield file.chunk(0, "x");
      yield file.end(1);
    });
    h.api.unary(RelayService, "WriteFile", (req) => ({
      writeId: req.writeId,
      offset: req.offset,
      length: BigInt(req.data.length),
      finished: true,
      sizeBytes: req.finish?.sizeBytes ?? 0n,
    }));
    const sandbox = h.client.sandbox(UPPER);
    await h.clock.run(sandbox.readFileBytes("/f"));
    await h.clock.run(sandbox.writeFile("/f", "hello"));
    for (const name of ["ReadFile", "WriteFile"]) {
      expect((h.api.callsOf(name)[0]!.request as any).sandboxId).toBe(SANDBOX);
    }
    for (const call of h.api.callsOf("AuthorizeRelay")) {
      expect((call.request as any).sandboxId).toBe(SANDBOX);
    }
  });

  test("sends a value that is not a UUID v7 as given", async () => {
    const h = setup();
    h.api.unary(SandboxService, "GetSandbox", (req) => ({
      sandbox: { sandboxId: req.sandboxId, state: SandboxState.RUNNING },
    }));
    await h.client.sandbox("My-Sandbox").get();
    expect((h.api.callsOf("GetSandbox")[0]!.request as any).sandboxId).toBe(
      "My-Sandbox",
    );
  });
});
