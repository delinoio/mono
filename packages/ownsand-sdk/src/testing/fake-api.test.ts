// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { Code, ConnectError } from "@connectrpc/connect";
import { create, toBinary } from "@bufbuild/protobuf";
import { ErrorDetailSchema } from "@delino/ownsand-protos/v1/common_pb";
import {
  GetSandboxRequestSchema,
  SandboxService,
} from "@delino/ownsand-protos/v1/sandbox_pb";
import { RelayService } from "@delino/ownsand-protos/v1/relay_pb";
import { retryAfterMs } from "../errors.ts";
import { FakeApi } from "./fake-api.ts";
import { VirtualClock } from "./virtual-clock.ts";

describe("FakeApi unary errors", () => {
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

describe("FakeApi HTTP methods", () => {
  const PATH = `/${SandboxService.typeName}/GetSandbox`;
  const body = toBinary(
    GetSandboxRequestSchema,
    create(GetSandboxRequestSchema, { sandboxId: "sbx" }),
  );

  function setup() {
    const api = new FakeApi(new VirtualClock());
    const seen: string[] = [];
    api.unary(SandboxService, "GetSandbox", (request) => {
      seen.push(request.sandboxId);
      return { sandbox: { sandboxId: request.sandboxId } };
    });
    return { api, seen, url: `${api.origin}${PATH}` };
  }

  test("answers POST through the handler and records the call", async () => {
    const { api, seen, url } = setup();
    const first = await api.fetch(url, { method: "POST", body });
    const second = await api.fetch(new Request(url, { method: "POST", body }));
    expect(first.status).toBe(200);
    expect(second.status).toBe(200);
    expect(seen).toEqual(["sbx", "sbx"]);
    expect(api.callsOf("GetSandbox")).toHaveLength(2);
  });

  test("rejects GET with 405 before it invokes the handler", async () => {
    const { api, seen, url } = setup();
    // A bare fetch without a method is a GET with an empty body, which would
    // decode as a default message.
    const bare = await api.fetch(url);
    const explicit = await api.fetch(url, { method: "GET" });
    const request = await api.fetch(new Request(url));
    for (const response of [bare, explicit, request]) {
      expect(response.status).toBe(405);
      expect(response.headers.get("allow")).toBe("POST");
    }
    expect(seen).toEqual([]);
    expect(api.calls).toHaveLength(0);
    expect(api.fetchedUrls).toHaveLength(3);
  });

  test("rejects every other method and lets an init method override a Request", async () => {
    const { api, seen, url } = setup();
    for (const method of ["PUT", "DELETE", "HEAD", "OPTIONS", "PATCH"]) {
      const response = await api.fetch(url, { method });
      expect(response.status).toBe(405);
    }
    const overridden = await api.fetch(
      new Request(url, { method: "POST", body }),
      { method: "PUT", body },
    );
    expect(overridden.status).toBe(405);
    expect(seen).toEqual([]);
  });

  test("a rejected method does not consume the per-method call index", async () => {
    const { api, url } = setup();
    const indexes: number[] = [];
    api.unary(SandboxService, "GetSandbox", (request, call) => {
      indexes.push(call.index);
      return { sandbox: { sandboxId: request.sandboxId } };
    });
    await api.fetch(url, { method: "GET" });
    await api.fetch(url, { method: "POST", body });
    expect(indexes).toEqual([0]);
  });

  test("rejects GET on a server-streaming method before its handler runs", async () => {
    const api = new FakeApi(new VirtualClock());
    let started = false;
    api.stream(RelayService, "Exec", () => {
      started = true;
      return [];
    });
    const response = await api.fetch(
      `${api.origin}/${RelayService.typeName}/Exec`,
    );
    expect(response.status).toBe(405);
    expect(response.headers.get("allow")).toBe("POST");
    expect(started).toBe(false);
    expect(api.calls).toHaveLength(0);
  });
});
