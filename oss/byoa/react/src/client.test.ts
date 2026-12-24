// SPDX-License-Identifier: Apache-2.0
import { TransportCloseReason } from "@delino/byoa-protocol/transport";
import {
  Agent,
  LoginMethod,
  LoginState,
} from "@delino/byoa-protocol/v1/agent_pb";
import { expect, rs, test } from "@rstest/core";
import { ByoaClient, ConnectionStatus } from "./client.ts";
import { FakeByoa, loggedOutAgent, readyAgent } from "./testing/fake-byoa.ts";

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

test("an earlier refresh does not replace a newer login state", async () => {
  const byoa = new FakeByoa();
  byoa.agents = [loggedOutAgent(Agent.GROK)];
  const client = new ByoaClient(byoa);
  await client.refresh();
  const loginState = () => client.getState().agents?.[0]?.loginState;

  // byoa reads the agents before the login ends, but answers after it.
  const answer = byoa.answer.bind(byoa);
  let release = () => {};
  byoa.answer = (id, message) => {
    if (message.case === "listAgents") release = () => answer(id, message);
    else answer(id, message);
  };
  byoa.onRequest = ({ id }) =>
    answer(id, { case: "login", value: { status: readyAgent(Agent.GROK) } });
  const refresh = client.refresh();
  await rs.waitFor(() =>
    expect(byoa.requests.at(-1)?.request.case).toBe("listAgents"),
  );
  await client.login(Agent.GROK, LoginMethod.DEVICE_CODE);
  expect(loginState()).toBe(LoginState.LOGGED_IN);
  release();
  await refresh;
  expect(loginState()).toBe(LoginState.LOGGED_IN);

  // A later refresh reads the state again.
  byoa.answer = answer;
  await client.refresh();
  expect(loginState()).toBe(LoginState.LOGGED_OUT);
});
