// SPDX-License-Identifier: Apache-2.0
import { create } from "@bufbuild/protobuf";
import {
  createClient,
  createHandlerContext,
  createRouterTransport,
  type ServiceImpl,
} from "@connectrpc/connect";
import * as actualConnect from "@connectrpc/connect" with {
  rstest: "importActual",
};
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import {
  SessionService,
  WatchSessionRequestSchema,
  WatchSessionsRequestSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { expect, rs, test } from "@rstest/core";
import { createMockTransport, MOCK_IDS } from "./mock-api.ts";

rs.mock(import("@connectrpc/connect"), () => ({
  ...actualConnect,
  createRouterTransport: rs.fn(actualConnect.createRouterTransport),
}));

const organization = { organizationId: MOCK_IDS.acme };
const session = { ...organization, sessionId: MOCK_IDS.activeSession };
type WatchMethod = "watchSession" | "watchSessions";

function openWatch(method: WatchMethod, afterSequence = 0n) {
  const client = createClient(SessionService, createMockTransport());
  const register = rs.mocked(createRouterTransport).mock.lastCall?.[0];
  if (!register) throw new Error("Expected mock route registration");
  const router = actualConnect.createConnectRouter();
  const registerService = rs.spyOn(router, "service");
  register(router);
  const service = registerService.mock.calls.find(
    ([desc]) => desc === SessionService,
  )?.[1] as ServiceImpl<typeof SessionService> | undefined;
  if (!service) throw new Error("Expected the mock session service");

  // Read the handler directly so transport shutdown cannot mask a leak.
  const context = createHandlerContext({
    service: SessionService,
    method: SessionService.method[method],
    protocolName: "connect",
    requestMethod: "POST",
    url: "https://in-memory",
  });
  const add = rs.spyOn(context.signal, "addEventListener");
  const remove = rs.spyOn(context.signal, "removeEventListener");
  const stream = (
    method === "watchSession"
      ? service.watchSession(
          create(WatchSessionRequestSchema, { ...session, afterSequence }),
          context,
        )
      : service.watchSessions(
          create(WatchSessionsRequestSchema, organization),
          context,
        )
  )[Symbol.asyncIterator]();

  return {
    stream,
    client,
    context,
    pendingAbortListeners: () =>
      add.mock.calls.filter(
        ([type, listener]) =>
          type === "abort" &&
          !remove.mock.calls.some(
            ([removedType, removed]) =>
              removedType === type && removed === listener,
          ),
      ).length,
  };
}

function startWatch(
  stream: ReturnType<typeof openWatch>["stream"],
  method: WatchMethod,
) {
  const subscriberName = method === "watchSession" ? "push" : "listener";
  let subscriberSet: Set<unknown> | undefined;
  const addToSet = Set.prototype.add;
  const add = rs.spyOn(Set.prototype, "add").mockImplementation(function (
    this: Set<unknown>,
    value: unknown,
  ) {
    if (typeof value === "function" && value.name === subscriberName) {
      subscriberSet = this;
    }
    return addToSet.call(this, value);
  });
  const initial = stream.next();
  add.mockRestore();
  expect(subscriberSet?.size).toBe(1);
  return { initial, subscriberSet };
}

test.each(["watchSession", "watchSessions"] as const)(
  "%s removes its subscriber and wait listener on idle abort",
  async (method) => {
    const { client, stream, context, pendingAbortListeners } =
      openWatch(method);
    const { events } = await client.listSessionEvents(session);
    const { initial, subscriberSet } = startWatch(stream, method);

    let marker = await initial;
    if (method === "watchSession") {
      for (const event of events) {
        expect(marker).toMatchObject({
          done: false,
          value: { event: { case: "transcriptEvent", value: event } },
        });
        marker = await stream.next();
      }
    }
    expect(marker.value?.event?.case).toBe(
      method === "watchSession" ? "caughtUp" : "keepalive",
    );

    const idle = stream.next();
    expect(pendingAbortListeners()).toBe(1);
    context.abort();
    await expect(idle).resolves.toMatchObject({ done: true });
    expect(pendingAbortListeners()).toBe(0);
    expect(subscriberSet?.size).toBe(0);
  },
);

test.each(["watchSession", "watchSessions"] as const)(
  "%s releases ordinary waits and stops between live deliveries",
  async (method) => {
    const { client, stream, context, pendingAbortListeners } = openWatch(
      method,
      1000n,
    );
    const { initial, subscriberSet } = startWatch(stream, method);
    await initial;

    for (const permissionMode of [
      PermissionMode.AUTO_APPROVE,
      PermissionMode.ASK,
    ]) {
      const next = stream.next();
      expect(pendingAbortListeners()).toBe(1);
      const { session: changedSession } = await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value: permissionMode },
      });
      if (method === "watchSession") {
        await expect(next).resolves.toMatchObject({
          done: false,
          value: {
            event: {
              case: "transcriptEvent",
              value: {
                event: { case: "modeChanged", value: { permissionMode } },
              },
            },
          },
        });
      }
      await expect(
        method === "watchSession" ? stream.next() : next,
      ).resolves.toMatchObject({
        done: false,
        value: { event: { case: "session", value: changedSession } },
      });
      expect(pendingAbortListeners()).toBe(0);
    }

    context.abort();
    await expect(stream.next()).resolves.toMatchObject({ done: true });
    expect(pendingAbortListeners()).toBe(0);
    expect(subscriberSet?.size).toBe(0);
  },
);

test.each(["watchSession", "watchSessions"] as const)(
  "%s stops with live events still buffered",
  async (method) => {
    const { client, stream, context } = openWatch(method, 1000n);
    await stream.next();
    for (const value of [PermissionMode.AUTO_APPROVE, PermissionMode.ASK]) {
      await client.setSessionMode({
        ...session,
        mode: { case: "permissionMode", value },
      });
    }
    await expect(stream.next()).resolves.toMatchObject({
      done: false,
      value: {
        event: {
          case: method === "watchSession" ? "transcriptEvent" : "session",
        },
      },
    });

    context.abort();
    await expect(stream.next()).resolves.toMatchObject({ done: true });
  },
);

test("watchSession stops during transcript replay", async () => {
  const { stream, context } = openWatch("watchSession");
  await expect(stream.next()).resolves.toMatchObject({
    done: false,
    value: { event: { case: "transcriptEvent" } },
  });

  context.abort();
  await expect(stream.next()).resolves.toMatchObject({ done: true });
});
