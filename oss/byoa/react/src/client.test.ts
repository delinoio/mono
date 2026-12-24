// SPDX-License-Identifier: Apache-2.0
import { TransportCloseReason } from "@delino/byoa-protocol/transport";
import { expect, test } from "@rstest/core";
import { ByoaClient, ConnectionStatus } from "./client.ts";
import { FakeByoa } from "./testing/fake-byoa.ts";

test("a connection that ends right after hello is not connected", async () => {
  const byoa = new FakeByoa();
  const answer = byoa.answer.bind(byoa);
  byoa.answer = (id, message) => {
    answer(id, message);
    if (message.case === "hello") byoa.end(TransportCloseReason.UnexpectedExit);
  };
  const client = new ByoaClient(byoa);
  await client.refresh();
  expect(client.getState()).toMatchObject({
    connection: ConnectionStatus.Failed,
    refreshing: false,
  });
  expect(client.getState().refreshError).toBeDefined();
});
