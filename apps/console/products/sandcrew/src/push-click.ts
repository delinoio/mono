// SPDX-License-Identifier: Apache-2.0

/** Message type that the worker posts to a console tab to open a chat. */
export const OPEN_CHAT_MESSAGE_TYPE = "open-chat";

/** How long the worker waits for a tab to confirm that it opened the chat. */
export const OPEN_CHAT_ACK_TIMEOUT_MS = 1500;

/** Both the tab and the worker must declare the claim-and-go protocol. */
export const OPEN_CHAT_PROTOCOL = 2;

/** Message that the worker posts on the channel to the tab it selected. */
export interface OpenChatCommit {
  commit: true;
  protocol: typeof OPEN_CHAT_PROTOCOL;
}

/** Message that the worker posts to a tab that answered `claimed`. */
export interface OpenChatGo {
  go: true;
}

export interface OpenChatMessage {
  type: typeof OPEN_CHAT_MESSAGE_TYPE;
  url: string;
}

/** The part of a service worker `WindowClient` that the click handler uses. */
export interface ClickWindowClient {
  url: string;
  focus(): Promise<unknown>;
  postMessage(message: unknown, transfer: Transferable[]): void;
}

/** The part of `Clients` that the click handler uses. */
export interface ClickClients {
  matchAll(options: {
    type: "window";
    includeUncontrolled: true;
  }): Promise<readonly ClickWindowClient[]>;
  openWindow(url: string): Promise<unknown>;
}

export function isOpenChatMessage(data: unknown): data is OpenChatMessage {
  if (data === null || typeof data !== "object") return false;
  const message = data as Partial<OpenChatMessage>;
  return (
    message.type === OPEN_CHAT_MESSAGE_TYPE && typeof message.url === "string"
  );
}

/**
 * One tab's probe of the notification handshake. `ready` resolves with the
 * channel port when the tab declared the protocol and answered ready within the shared
 * discovery budget, and with `undefined` otherwise (the port is closed then).
 * `cancel` closes the port in every state, so a tab that the worker did not
 * choose can no longer receive a commit.
 */
interface TabProbe {
  ready: Promise<MessagePort | undefined>;
  cancel(): void;
}

/**
 * Offers `url` to one tab over a private `MessageChannel` without asking it to
 * navigate. A ready tab declares the protocol and waits for the worker to
 * select it. A tab that answers after the timeout, or after the worker chose
 * another destination, finds a closed port and never receives the
 * commit, so it keeps its route and history. The tab navigates inside the
 * console, so the client URL that the browser reports (the URL at load time for
 * some browsers) does not matter.
 */
function probeTab(
  client: ClickWindowClient,
  url: string,
  timeoutMs: number,
): TabProbe {
  const channel = new MessageChannel();
  let settle: (tab: MessagePort | undefined) => void = () => {};
  const ready = new Promise<MessagePort | undefined>((resolve) => {
    settle = resolve;
  });
  const timer = setTimeout(() => finish(false), timeoutMs);
  function finish(isReady: boolean) {
    clearTimeout(timer);
    channel.port1.onmessage = null;
    if (isReady) {
      settle(channel.port1);
    } else {
      channel.port1.close();
      settle(undefined);
    }
  }
  channel.port1.onmessage = (event) => {
    const data = event.data as { ready?: unknown; protocol?: unknown } | null;
    finish(data?.ready === true && data.protocol === OPEN_CHAT_PROTOCOL);
  };
  try {
    const message: OpenChatMessage = { type: OPEN_CHAT_MESSAGE_TYPE, url };
    client.postMessage(message, [channel.port2]);
  } catch {
    finish(false);
  }
  return {
    ready,
    cancel: () => {
      clearTimeout(timer);
      channel.port1.onmessage = null;
      channel.port1.close();
      settle(undefined);
    },
  };
}

/**
 * Focuses one tab and resolves whether the focus succeeded within `timeoutMs`.
 * A rejected focus and a focus that never settles are both failed attempts, so
 * the caller can continue with another tab. The focus promise stays observed
 * after a timeout, so a later rejection is not unhandled.
 */
function focusTab(
  client: ClickWindowClient,
  timeoutMs: number,
): Promise<boolean> {
  return new Promise((resolve) => {
    let settled = false;
    const timer = setTimeout(() => finish(false), timeoutMs);
    function finish(focused: boolean) {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(focused);
    }
    try {
      void client.focus().then(
        () => finish(true),
        () => finish(false),
      );
    } catch {
      finish(false);
    }
  });
}

/**
 * Claims one tab for the chat in two steps, so that the worker never moves on
 * to another tab after the first one may have navigated.
 *
 * 1. The worker sends `{ commit: true, protocol }` and waits up to `timeoutMs`
 *    for the tab's `{ claimed: true }`. The tab answers without navigating, so
 *    a tab that never claims (it closed after it answered ready) has not
 *    navigated either and `false` lets the caller continue with another tab.
 * 2. After the claim, the worker sends `{ go: true }`. The tab navigates only
 *    on `go`, and the worker never treats this tab as failed again: it waits up
 *    to `timeoutMs` for the `{ committed: true }` acknowledgement only to keep
 *    the channel open until the tab received `go`, and resolves with `true`
 *    when the acknowledgement is late. A late acknowledgement means a slow tab
 *    that may already show the chat, and a second destination would break the
 *    click.
 *
 * A tab that claims after the timeout finds a closed port and never receives
 * `go`, so it keeps its route and history. Closes the port in every case.
 */
function commitToTab(port: MessagePort, timeoutMs: number): Promise<boolean> {
  return new Promise((resolve) => {
    let claimed = false;
    let timer = setTimeout(() => finish(false), timeoutMs);
    function finish(success: boolean) {
      clearTimeout(timer);
      port.onmessage = null;
      port.close();
      resolve(success);
    }
    port.onmessage = (event) => {
      const data = event.data as {
        claimed?: unknown;
        committed?: unknown;
      } | null;
      if (!claimed && data?.claimed === true) {
        claimed = true;
        clearTimeout(timer);
        // The tab is the destination from here on: neither a lost nor a late
        // acknowledgement may send the worker to another tab.
        timer = setTimeout(() => finish(true), timeoutMs);
        try {
          const go: OpenChatGo = { go: true };
          port.postMessage(go);
        } catch {
          finish(true);
        }
      } else if (claimed && data?.committed === true) {
        finish(true);
      }
    };
    const commit: OpenChatCommit = {
      commit: true,
      protocol: OPEN_CHAT_PROTOCOL,
    };
    try {
      port.postMessage(commit);
    } catch {
      finish(false);
    }
  });
}

/**
 * Shows the chat at `rawUrl` after a notification click in three phases.
 *
 * 1. Discovery: the worker offers the URL to every same-origin tab at once. A
 *    tab answers `ready` without navigating. All tabs share one budget of
 *    `timeoutMs`, so silent tabs delay the fallback window by at most that
 *    budget, however many tabs there are.
 * 2. Selection: the worker takes the ready tabs in the order they answered. It
 *    focuses the tab; a `focus()` call that rejects or does not settle within
 *    `timeoutMs` is a failed attempt. Then it sends `commit`, and the tab
 *    answers `claimed` without navigating. A tab
 *    that does not claim within `timeoutMs` (it closed after it answered ready)
 *    has not navigated, so it is a failed attempt and the worker continues with
 *    the next ready tab.
 * 3. Go: the worker answers a claim with `go` and the tab navigates only after
 *    that message and then confirms with `committed`. Once a tab claimed, the
 *    worker never continues with another tab or opens a window, also when the
 *    confirmation is late, because that tab may already show the chat.
 *
 * Only a tab that declares `OPEN_CHAT_PROTOCOL` is ready.
 * The worker closes the channel of every tab that it did not choose, so those
 * tabs never receive `commit`. When the browser cannot enumerate its windows,
 * no tab has claimed the notification and the worker continues with an empty
 * tab list. When no tab succeeds, one new window opens at the URL; a rejection
 * of `openWindow` (a browser denial) is not caught.
 */
export async function openNotifiedChat(
  clients: ClickClients,
  origin: string,
  rawUrl: string,
  timeoutMs: number = OPEN_CHAT_ACK_TIMEOUT_MS,
): Promise<void> {
  const url = new URL(rawUrl, origin).href;
  let windows: readonly ClickWindowClient[];
  try {
    windows = await clients.matchAll({
      type: "window",
      includeUncontrolled: true,
    });
  } catch {
    // A browser can refuse to enumerate windows. No tab claimed the
    // notification, so fall through to one new window at the chat URL.
    windows = [];
  }
  const probes = windows
    .filter((client) => new URL(client.url).origin === origin)
    .map((client) => ({ client, probe: probeTab(client, url, timeoutMs) }));
  try {
    // `then` callbacks run in the order the promises settle, so this queue keeps
    // the reply order, also for replies that arrive while another tab is tried.
    const answered: { entry: (typeof probes)[number]; tab: MessagePort }[] = [];
    let unanswered = probes.length;
    let wake = () => {};
    for (const entry of probes) {
      void entry.probe.ready.then((tab) => {
        unanswered -= 1;
        if (tab !== undefined) answered.push({ entry, tab });
        wake();
      });
    }
    while (unanswered > 0 || answered.length > 0) {
      const next = answered.shift();
      if (next === undefined) {
        await new Promise<void>((resolve) => {
          wake = resolve;
        });
        continue;
      }
      const { entry, tab } = next;
      if (!(await focusTab(entry.client, timeoutMs))) {
        entry.probe.cancel();
        continue;
      }
      if (await commitToTab(tab, timeoutMs)) return;
    }
  } finally {
    for (const { probe } of probes) probe.cancel();
  }
  await clients.openWindow(url);
}
