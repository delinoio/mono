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

type Reaction = "ready" | "refuse" | "silent" | "hold";

interface FakeOptions {
  focusFails?: boolean;
  /** The tab closes after it answered ready: it never claims a commit. */
  dropsCommit?: boolean;
  /**
   * The tab navigates on `go` but sends its `committed` acknowledgement only
   * after this many milliseconds, like a throttled or busy tab.
   */
  ackDelayMs?: number;
  /** The tab claims a commit only when the test calls `claim()`. */
  holdsClaim?: boolean;
  omitProtocol?: boolean;
  /** Replaces the outcome of `focus()`, to hold or reject it from the test. */
  focusResult?: () => Promise<unknown>;
}

/**
 * A tab that follows the protocol: it answers ready, claims a commit without
 * navigating, navigates only on `go`, acknowledges it and records what it
 * received. "hold" delays the ready answer until `release()`, like a throttled
 * background tab.
 */
function fakeClient(
  url: string,
  reaction: Reaction,
  options: FakeOptions = {},
) {
  const calls = {
    messages: [] as unknown[],
    focused: 0,
    commits: 0,
    navigations: 0,
    protocols: [] as unknown[],
    log: [] as string[],
  };
  let held: MessagePort | undefined;
  let claim: () => void = () => {};
  const answer = (port: MessagePort) => {
    port.onmessage = (event) => {
      const data = event.data as {
        commit?: unknown;
        go?: unknown;
        protocol?: unknown;
      } | null;
      if (data?.commit === true) {
        calls.commits += 1;
        calls.log.push(`commit:${url}`);
        calls.protocols.push(data.protocol);
        const claimed = () => {
          try {
            port.postMessage({ claimed: true });
          } catch {
            // The worker closed the port: the tab never gets `go`.
          }
        };
        if (options.holdsClaim === true) claim = claimed;
        else if (options.dropsCommit !== true) claimed();
      } else if (data?.go === true) {
        calls.navigations += 1;
        calls.log.push(`go:${url}`);
        const ack = () => {
          try {
            port.postMessage({ committed: true });
          } catch {
            // The worker closed the port: nothing is left to acknowledge.
          }
        };
        if (options.ackDelayMs === undefined) ack();
        else setTimeout(ack, options.ackDelayMs);
      }
    };
    port.postMessage(
      options.omitProtocol === true
        ? { ready: true }
        : { ready: true, protocol: 2 },
    );
  };
  const client: ClickWindowClient = {
    url,
    focus: async () => {
      calls.focused += 1;
      calls.log.push(`focus:${url}`);
      if (options.focusFails) throw new Error("focus denied");
      await options.focusResult?.();
    },
    postMessage: (message, transfer) => {
      calls.messages.push(message);
      const port = transfer[0] as MessagePort;
      if (reaction === "silent") return;
      if (reaction === "refuse") {
        port.postMessage({ ready: false });
        return;
      }
      if (reaction === "hold") {
        held = port;
        return;
      }
      answer(port);
    },
  };
  return {
    client,
    calls,
    claim: () => claim(),
    release: () => {
      if (held !== undefined) answer(held);
    },
  };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 30));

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
  it("offers the chat to a tab with a stale initial URL, focuses it, then commits", async () => {
    const stale = fakeClient(`${origin}${chatA}`, "ready");
    const { clients, opened } = fakeClients([stale.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    await settle();
    expect(stale.calls.messages).toEqual([
      { type: "open-chat", url: `${origin}${chatA}` },
    ]);
    expect(stale.calls.log).toEqual([
      `focus:${origin}${chatA}`,
      `commit:${origin}${chatA}`,
      `go:${origin}${chatA}`,
    ]);
    expect(opened).toEqual([]);
  });

  it("commits only the first ready tab and closes the channel of the others", async () => {
    const same = fakeClient(`${origin}${chatA}`, "ready");
    const other = fakeClient(`${origin}/orgs/o1/sessions/b`, "ready");
    const { clients, opened } = fakeClients([same.client, other.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    await settle();
    expect(same.calls.commits).toBe(1);
    expect(other.calls.focused).toBe(0);
    expect(other.calls.commits).toBe(0);
    expect(opened).toEqual([]);
  });

  it("opens one window and never commits when no tab is ready in time", async () => {
    const silent = fakeClient(`${origin}/`, "silent");
    const refusing = fakeClient(`${origin}/`, "refuse");
    const { clients, opened } = fakeClients([silent.client, refusing.client]);
    const started = Date.now();
    await openNotifiedChat(clients, origin, chatA, 50);
    expect(Date.now() - started).toBeLessThan(1000);
    expect(opened).toEqual([`${origin}${chatA}`]);
    expect(silent.calls.focused + refusing.calls.focused).toBe(0);
  });

  it("offers the chat to the next tab when a tab declines, such as one on the sign-in callback", async () => {
    const declining = fakeClient(`${origin}/callback`, "refuse");
    const healthy = fakeClient(`${origin}/orgs/o1/settings`, "ready");
    const { clients, opened } = fakeClients([declining.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    await settle();
    expect(declining.calls.focused).toBe(0);
    expect(declining.calls.commits).toBe(0);
    expect(healthy.calls.commits).toBe(1);
    expect(opened).toEqual([]);
  });

  it("opens one window when the only tab declines", async () => {
    const declining = fakeClient(`${origin}/callback`, "refuse");
    const { clients, opened } = fakeClients([declining.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    await settle();
    expect(declining.calls.commits).toBe(0);
    expect(opened).toEqual([`${origin}${chatA}`]);
  });

  it("does not commit a tab that becomes ready after the worker timed out", async () => {
    const late = fakeClient(`${origin}/orgs/o1/settings`, "hold");
    const healthy = fakeClient(`${origin}/`, "ready");
    const { clients, opened } = fakeClients([late.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    late.release();
    await settle();
    expect(late.calls.commits).toBe(0);
    expect(late.calls.focused).toBe(0);
    expect(healthy.calls.commits).toBe(1);
    expect(opened).toEqual([]);
  });

  it("does not commit a late tab when the worker opened a window", async () => {
    const late = fakeClient(`${origin}/orgs/o1/settings`, "hold");
    const { clients, opened } = fakeClients([late.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    late.release();
    await settle();
    expect(late.calls.commits).toBe(0);
    expect(opened).toEqual([`${origin}${chatA}`]);
  });

  it("continues with the next tab when focus rejects", async () => {
    const broken = fakeClient(`${origin}/a`, "ready", { focusFails: true });
    const healthy = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([broken.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    await settle();
    expect(broken.calls.focused).toBe(1);
    expect(broken.calls.commits).toBe(0);
    expect(healthy.calls.log).toEqual([
      `focus:${origin}/b`,
      `commit:${origin}/b`,
      `go:${origin}/b`,
    ]);
    expect(opened).toEqual([]);
  });

  it("opens exactly one window at the original URL when every focus rejects", async () => {
    const one = fakeClient(`${origin}/a`, "ready", { focusFails: true });
    const two = fakeClient(`${origin}/b`, "ready", { focusFails: true });
    const { clients, opened } = fakeClients([one.client, two.client]);
    await openNotifiedChat(clients, origin, `${chatA}?x=1#h`, 200);
    await settle();
    expect(one.calls.commits + two.calls.commits).toBe(0);
    expect(opened).toEqual([`${origin}${chatA}?x=1#h`]);
  });

  it("keeps a browser denial of openWindow observable", async () => {
    const broken = fakeClient(`${origin}/a`, "ready", { focusFails: true });
    const clients: ClickClients = {
      matchAll: async () => [broken.client],
      openWindow: async () => {
        throw new Error("popup denied");
      },
    };
    await expect(openNotifiedChat(clients, origin, chatA, 200)).rejects.toThrow(
      "popup denied",
    );
  });

  it("opens exactly one window when tab enumeration fails or listed tabs stay silent", async () => {
    for (let attempt = 0; attempt < 2; attempt += 1) {
      const enumerated: string[] = [];
      const failing: ClickClients = {
        matchAll: async () => {
          throw new Error("enumeration denied");
        },
        openWindow: async (url) => {
          enumerated.push(url);
        },
      };
      await openNotifiedChat(failing, origin, `${chatA}?x=1#h`, 50);
      expect(enumerated).toEqual([`${origin}${chatA}?x=1#h`]);

      const one = fakeClient(`${origin}/a`, "silent");
      const two = fakeClient(`${origin}/b`, "silent");
      const { clients, opened } = fakeClients([one.client, two.client]);
      await openNotifiedChat(clients, origin, `${chatA}?x=1#h`, 50);
      expect(one.calls.focused + two.calls.focused).toBe(0);
      expect(opened).toEqual([`${origin}${chatA}?x=1#h`]);
    }
  });

  it("keeps a browser denial of openWindow observable when tab enumeration fails", async () => {
    const clients: ClickClients = {
      matchAll: async () => {
        throw new Error("enumeration denied");
      },
      openWindow: async () => {
        throw new Error("popup denied");
      },
    };
    await expect(openNotifiedChat(clients, origin, chatA, 50)).rejects.toThrow(
      "popup denied",
    );
  });

  it("opens a window when there is no tab and skips other origins", async () => {
    const foreign = fakeClient("https://other.example/", "ready");
    const { clients, opened } = fakeClients([foreign.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    expect(foreign.calls.messages).toEqual([]);
    expect(opened).toEqual([`${origin}${chatA}`]);
  });
});

describe("openNotifiedChat with a tab that closes or stalls", () => {
  it("continues with the next tab when a ready tab never claims the commit", async () => {
    const dying = fakeClient(`${origin}/a`, "ready", { dropsCommit: true });
    const healthy = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([dying.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 100);
    await settle();
    expect(dying.calls.commits).toBe(1);
    expect(dying.calls.navigations).toBe(0);
    expect(healthy.calls.commits).toBe(1);
    expect(healthy.calls.navigations).toBe(1);
    expect(opened).toEqual([]);
  });

  it("opens exactly one window when the only ready tab never claims the commit", async () => {
    const dying = fakeClient(`${origin}/a`, "ready", { dropsCommit: true });
    const { clients, opened } = fakeClients([dying.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    await settle();
    expect(dying.calls.commits).toBe(1);
    expect(dying.calls.navigations).toBe(0);
    expect(opened).toEqual([`${origin}${chatA}`]);
  });

  it("continues with the next tab when focus never settles", async () => {
    for (let attempt = 0; attempt < 2; attempt += 1) {
      let rejectFocus: (error: Error) => void = () => {};
      const held = fakeClient(`${origin}/a`, "ready", {
        focusResult: () =>
          new Promise((_, reject) => {
            rejectFocus = reject;
          }),
      });
      const healthy = fakeClient(`${origin}/b`, "ready");
      const { clients, opened } = fakeClients([held.client, healthy.client]);
      const done = openNotifiedChat(clients, origin, chatA);
      let timer: ReturnType<typeof setTimeout> | undefined;
      const delivered = await Promise.race([
        done.then(() => true),
        new Promise<false>((resolve) => {
          timer = setTimeout(() => resolve(false), 3350);
        }),
      ]);
      clearTimeout(timer);
      expect(delivered).toBe(true);
      await settle();
      expect(healthy.calls.log).toEqual([
        `focus:${origin}/b`,
        `commit:${origin}/b`,
        `go:${origin}/b`,
      ]);
      expect(held.calls.commits).toBe(0);
      expect(opened).toEqual([]);
      rejectFocus(new Error("focus denied"));
      await done;
      await settle();
      expect(healthy.calls.navigations).toBe(1);
      expect(held.calls.commits).toBe(0);
      expect(opened).toEqual([]);
    }
  });

  it("does not open a window after the tab claimed and acknowledged the commit", async () => {
    const healthy = fakeClient(`${origin}/a`, "ready");
    const { clients, opened } = fakeClients([healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    expect(healthy.calls.commits).toBe(1);
    expect(opened).toEqual([]);
  });

  it("does not move on when the selected tab navigated but its acknowledgement is late", async () => {
    const slow = fakeClient(`${origin}/a`, "ready", { ackDelayMs: 200 });
    const second = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([slow.client, second.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    await settle();
    expect(slow.calls.navigations).toBe(1);
    // The second tab keeps its route and history: it never even gets focus.
    expect(second.calls.focused).toBe(0);
    expect(second.calls.commits).toBe(0);
    expect(second.calls.navigations).toBe(0);
    expect(opened).toEqual([]);
  });

  it("opens no extra window when the only ready tab navigated with a late acknowledgement", async () => {
    const slow = fakeClient(`${origin}/a`, "ready", { ackDelayMs: 200 });
    const { clients, opened } = fakeClients([slow.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    await settle();
    expect(slow.calls.navigations).toBe(1);
    expect(opened).toEqual([]);
  });

  it("reaches another tab when the selected tab closes before it navigates, but not twice", async () => {
    const dying = fakeClient(`${origin}/a`, "ready", { dropsCommit: true });
    const second = fakeClient(`${origin}/b`, "ready", { ackDelayMs: 200 });
    const third = fakeClient(`${origin}/c`, "ready");
    const { clients, opened } = fakeClients([
      dying.client,
      second.client,
      third.client,
    ]);
    await openNotifiedChat(clients, origin, chatA, 50);
    await settle();
    expect(dying.calls.navigations).toBe(0);
    expect(second.calls.navigations).toBe(1);
    expect(third.calls.commits).toBe(0);
    expect(third.calls.navigations).toBe(0);
    expect(opened).toEqual([]);
  });

  it("does not navigate a tab that claims after the worker gave up on it", async () => {
    const laggard = fakeClient(`${origin}/a`, "ready", { holdsClaim: true });
    const healthy = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([laggard.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 50);
    laggard.claim();
    await settle();
    expect(laggard.calls.commits).toBe(1);
    expect(laggard.calls.navigations).toBe(0);
    expect(healthy.calls.navigations).toBe(1);
    expect(opened).toEqual([]);
  });

  it("shares one discovery budget across silent tabs", async () => {
    const tabs = Array.from({ length: 6 }, (_, index) =>
      fakeClient(`${origin}/${index}`, "silent"),
    );
    const { clients, opened } = fakeClients(tabs.map((tab) => tab.client));
    const started = Date.now();
    await openNotifiedChat(clients, origin, chatA, 150);
    // Sequential waits would take 6 * 150 ms.
    expect(Date.now() - started).toBeLessThan(450);
    expect(opened).toEqual([`${origin}${chatA}`]);
    for (const tab of tabs) expect(tab.calls.messages).toHaveLength(1);
  });

  it("commits a responsive tab without waiting for silent tabs before it", async () => {
    const silent = fakeClient(`${origin}/a`, "silent");
    const healthy = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([silent.client, healthy.client]);
    const started = Date.now();
    await openNotifiedChat(clients, origin, chatA, 400);
    expect(Date.now() - started).toBeLessThan(300);
    expect(healthy.calls.commits).toBe(1);
    expect(silent.calls.commits).toBe(0);
    expect(opened).toEqual([]);
  });

  it("tries the earlier responder first after a focus rejection", async () => {
    let rejectFocus: (error: Error) => void = () => {};
    const first = fakeClient(`${origin}/first`, "hold", {
      focusResult: () =>
        new Promise((_, reject) => {
          rejectFocus = reject;
        }),
    });
    const later = fakeClient(`${origin}/later`, "hold");
    const earlier = fakeClient(`${origin}/earlier`, "hold");
    // The enumeration order differs from the reply order.
    const { clients, opened } = fakeClients([
      first.client,
      later.client,
      earlier.client,
    ]);
    const done = openNotifiedChat(clients, origin, chatA, 500);
    for (const tab of [first, earlier, later]) {
      await settle();
      tab.release();
    }
    await settle();
    rejectFocus(new Error("focus denied"));
    await done;
    await settle();
    expect(earlier.calls.focused).toBe(1);
    expect(earlier.calls.commits).toBe(1);
    expect(later.calls.focused).toBe(0);
    expect(later.calls.commits).toBe(0);
    expect(first.calls.focused).toBe(1);
    expect(first.calls.commits).toBe(0);
    expect(opened).toEqual([]);
  });

  it("tries the earlier responder first after a missing commit claim", async () => {
    const first = fakeClient(`${origin}/first`, "hold", { dropsCommit: true });
    const later = fakeClient(`${origin}/later`, "hold");
    const earlier = fakeClient(`${origin}/earlier`, "hold");
    const { clients, opened } = fakeClients([
      first.client,
      later.client,
      earlier.client,
    ]);
    const done = openNotifiedChat(clients, origin, chatA, 500);
    for (const tab of [first, earlier, later]) {
      await settle();
      tab.release();
    }
    await done;
    await settle();
    expect(first.calls.commits).toBe(1);
    expect(earlier.calls.commits).toBe(1);
    expect(later.calls.focused).toBe(0);
    expect(later.calls.commits).toBe(0);
    expect(opened).toEqual([]);
  });

  it("never commits a tab that answers ready after the worker committed another tab", async () => {
    const late = fakeClient(`${origin}/a`, "hold");
    const healthy = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([late.client, healthy.client]);
    await openNotifiedChat(clients, origin, chatA, 400);
    late.release();
    await settle();
    expect(healthy.calls.commits).toBe(1);
    expect(late.calls.commits).toBe(0);
    expect(late.calls.focused).toBe(0);
    expect(opened).toEqual([]);
  });
});

describe("openNotifiedChat requires the claim protocol", () => {
  it("opens one window when no tab declares the protocol", async () => {
    const tab = fakeClient(`${origin}/a`, "ready", { omitProtocol: true });
    const { clients, opened } = fakeClients([tab.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    expect(tab.calls.focused).toBe(0);
    expect(tab.calls.commits).toBe(0);
    expect(opened).toEqual([origin + chatA]);
  });

  it("selects only a tab that declares the protocol", async () => {
    const other = fakeClient(`${origin}/a`, "ready", { omitProtocol: true });
    const current = fakeClient(`${origin}/b`, "ready");
    const { clients, opened } = fakeClients([other.client, current.client]);
    await openNotifiedChat(clients, origin, chatA, 200);
    expect(other.calls.focused).toBe(0);
    expect(other.calls.commits).toBe(0);
    expect(current.calls.protocols).toEqual([2]);
    expect(current.calls.navigations).toBe(1);
    expect(opened).toEqual([]);
  });
});

describe("isOpenChatMessage", () => {
  it("accepts only the open-chat shape", () => {
    expect(isOpenChatMessage({ type: "open-chat", url: "/x" })).toBe(true);
    expect(isOpenChatMessage({ type: "open-chat" })).toBe(false);
    expect(isOpenChatMessage(null)).toBe(false);
  });
});
