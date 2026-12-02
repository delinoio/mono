// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from "@rstest/core";
import {
  type ClickClients,
  type ClickWindowClient,
  isOpenChatMessage,
  openNotifiedChat,
} from "./push-click.ts";

const origin = "https://sandcrew.example";
const chatA = "/orgs/o1/sessions/a";

type Reaction = "ack" | "nack" | "silent";

function fakeClient(url: string, reaction: Reaction) {
  const calls = { messages: [] as unknown[], focused: 0 };
  const client: ClickWindowClient = {
    url,
    focus: async () => {
      calls.focused += 1;
    },
    postMessage: (message, transfer) => {
      calls.messages.push(message);
      const port = transfer[0] as MessagePort;
      if (reaction === "silent") return;
      port.postMessage({ ok: reaction === "ack" });
    },
  };
  return { client, calls };
}

function fakeClients(windows: ClickWindowClient[]) {
  const opened: string[] = [];
  const clients: ClickClients = {
    matchAll: async () => windows,
    openWindow: async (url) => {
      opened.push(url);
    },
  };
  return { clients, opened };
}

describe("openNotifiedChat", () => {
  it("asks a tab with a stale initial URL to open the chat and focuses it", async () => {
    const stale = fakeClient(`${origin}${chatA}`, "ack");
    const { clients, opened } = fakeClients([stale.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    expect(stale.calls.messages).toEqual([
      { type: "open-chat", url: `${origin}${chatA}` },
    ]);
    expect(stale.calls.focused).toBe(1);
    expect(opened).toEqual([]);
  });

  it("focuses a tab that already shows the chat without a duplicate window", async () => {
    const same = fakeClient(`${origin}${chatA}`, "ack");
    const other = fakeClient(`${origin}/orgs/o1/sessions/b`, "ack");
    const { clients, opened } = fakeClients([same.client, other.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    expect(same.calls.focused).toBe(1);
    expect(other.calls.focused).toBe(0);
    expect(opened).toEqual([]);
  });

  it("opens a window when no tab acknowledges within the bound", async () => {
    const silent = fakeClient(`${origin}/`, "silent");
    const refusing = fakeClient(`${origin}/`, "nack");
    const { clients, opened } = fakeClients([silent.client, refusing.client]);
    const started = Date.now();
    await openNotifiedChat(clients, origin, chatA, 50);
    expect(Date.now() - started).toBeLessThan(1000);
    expect(opened).toEqual([`${origin}${chatA}`]);
    expect(silent.calls.focused + refusing.calls.focused).toBe(0);
  });

  it("opens a window when there is no tab and skips other origins", async () => {
    const foreign = fakeClient("https://other.example/", "ack");
    const { clients, opened } = fakeClients([foreign.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    expect(foreign.calls.messages).toEqual([]);
    expect(opened).toEqual([`${origin}${chatA}`]);
  });
});

describe("isOpenChatMessage", () => {
  it("accepts only the open-chat shape", () => {
    expect(isOpenChatMessage({ type: "open-chat", url: "/x" })).toBe(true);
    expect(isOpenChatMessage({ type: "open-chat" })).toBe(false);
    expect(isOpenChatMessage(null)).toBe(false);
  });
});
