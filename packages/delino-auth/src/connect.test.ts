// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError, type UnaryRequest } from "@connectrpc/connect";
import { describe, expect, it, rs } from "@rstest/core";
import { createAccessTokenInterceptor } from "./connect.ts";
import { TokenRefreshError } from "./token-refresh.ts";

const ORIGIN = "https://api.example.test";

function call(
  getAccessToken: () => Promise<string | undefined>,
  {
    url = `${ORIGIN}/example.v1.Service/Method`,
    checkBeforeSend,
  }: {
    url?: string;
    checkBeforeSend?: (request: { header: Headers }) => void;
  } = {},
) {
  const request = { url, header: new Headers() } as unknown as UnaryRequest;
  const next = rs.fn(async () => ({}) as never);
  const result = createAccessTokenInterceptor(
    ORIGIN,
    getAccessToken,
    checkBeforeSend,
  )(next)(request);
  return { request, next, result };
}

async function failure(result: Promise<unknown>): Promise<ConnectError> {
  const error = await result.then(
    () => undefined,
    (reason: unknown) => reason,
  );
  expect(error).toBeInstanceOf(ConnectError);
  return error as ConnectError;
}

describe("createAccessTokenInterceptor", () => {
  it("sends the request with the access token", async () => {
    const { request, next, result } = call(async () => "token");
    await result;
    expect(request.header.get("Authorization")).toBe("Bearer token");
    expect(next).toHaveBeenCalledTimes(1);
  });

  it("asks for no token for another origin", async () => {
    const getAccessToken = rs.fn(async () => "token");
    const { next, result } = call(getAccessToken, {
      url: "https://other.example.test/example.v1.Service/Method",
    });
    expect((await failure(result)).code).toBe(Code.PermissionDenied);
    expect(getAccessToken).not.toHaveBeenCalled();
    expect(next).not.toHaveBeenCalled();
  });

  it("does not send without a session", async () => {
    const { next, result } = call(async () => undefined);
    expect((await failure(result)).code).toBe(Code.Unauthenticated);
    expect(next).not.toHaveBeenCalled();
  });

  it("reports a transient refresh failure as unavailable", async () => {
    const refresh = new TokenRefreshError(new TypeError("offline"));
    const { next, result } = call(async () => {
      throw refresh;
    });
    const error = await failure(result);
    expect(error.code).toBe(Code.Unavailable);
    expect(error.cause).toBe(refresh);
    expect(next).not.toHaveBeenCalled();
  });

  it("passes another token error on unchanged", async () => {
    const cause = new Error("unexpected");
    const { next, result } = call(async () => {
      throw cause;
    });
    await expect(result).rejects.toBe(cause);
    expect(next).not.toHaveBeenCalled();
  });

  it("does not send a request that the send check stops", async () => {
    const stopped = new ConnectError("stopped", Code.Canceled);
    let authorization: string | null = null;
    const { next, result } = call(async () => "token", {
      checkBeforeSend: (request) => {
        authorization = request.header.get("Authorization");
        throw stopped;
      },
    });
    await expect(result).rejects.toBe(stopped);
    expect(authorization).toBe("Bearer token");
    expect(next).not.toHaveBeenCalled();
  });
});
