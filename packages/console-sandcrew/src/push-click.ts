// SPDX-License-Identifier: Apache-2.0

/** Message type that the worker posts to a console tab to open a chat. */
export const OPEN_CHAT_MESSAGE_TYPE = "open-chat";

/** How long the worker waits for a tab to confirm that it opened the chat. */
export const OPEN_CHAT_ACK_TIMEOUT_MS = 1500;

/**
 * Version of the claim-and-go handshake. A tab declares it in its `ready`
 * answer and the worker repeats it in `commit`. A page and a service worker of
 * different releases can run side by side, because an updated worker waits
 * while the previous one controls clients. Each side therefore uses the claim
 * and go steps only when the other side declared this version, and otherwise
 * falls back to the earlier two-step protocol: `commit`, then navigate and
 * `committed`.
 */
export const OPEN_CHAT_PROTOCOL = 2;

/** Message that the worker posts on the channel to the tab it selected. */
export interface OpenChatCommit {
  commit: true;
  /** Present only when the tab declared the claim-and-go protocol. */
  protocol?: typeof OPEN_CHAT_PROTOCOL;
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

/** A tab that answered ready, with the protocol it declared. */
interface ReadyTab {
  port: MessagePort;
  /** `OPEN_CHAT_PROTOCOL` when declared; `undefined` for an earlier tab. */
  protocol: number | undefined;
}

/**
 * One tab's probe of the notification handshake. `ready` resolves with the
 * channel port when the tab answered `{ ready: true }` within the shared
 * discovery budget, and with `undefined` otherwise (the port is closed then).
 * `cancel` closes the port in every state, so a tab that the worker did not
 * choose can no longer receive a commit.
 */
interface TabProbe {
  ready: Promise<ReadyTab | undefined>;
  cancel(): void;
}

/**
 * Offers `url` to one tab over a private `MessageChannel` without asking it to
 * navigate. The tab answers `{ ready: true }` and waits. The worker decides
 * later whether this tab is the destination: only a `{ commit: true }` message
 * makes the tab navigate. A tab that answers after the timeout, or after the
 * worker chose another destination, finds a closed port and never receives the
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
  let settle: (tab: ReadyTab | undefined) => void = () => {};
  const ready = new Promise<ReadyTab | undefined>((resolve) => {
    settle = resolve;
  });
  const timer = setTimeout(() => finish(false), timeoutMs);
  function finish(isReady: boolean, protocol?: number) {
    clearTimeout(timer);
    channel.port1.onmessage = null;
    if (isReady) {
      settle({ port: channel.port1, protocol });
    } else {
      channel.port1.close();
      settle(undefined);
    }
  }
  channel.port1.onmessage = (event) => {
    const data = event.data as { ready?: unknown; protocol?: unknown } | null;
    finish(
      data?.ready === true,
      data?.protocol === OPEN_CHAT_PROTOCOL ? OPEN_CHAT_PROTOCOL : undefined,
    );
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
 * Claims one tab for the chat in two steps, so that the worker never moves on
 * to another tab after the first one may have navigated. This applies to a tab
 * that declared `OPEN_CHAT_PROTOCOL`; see `commitToEarlierTab` for the others.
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
 * Commits a tab of an earlier release, which did not declare a protocol. Such a
 * tab navigates as soon as it receives `{ commit: true }` and then answers
 * `{ committed: true }`. It cannot claim first, so the worker keeps the earlier
 * rule: no `committed` within `timeoutMs` makes the attempt fail and the caller
 * continues with another tab. Only this fallback can still open a second
 * destination when such a tab confirms late. Remove it when no earlier release
 * can remain installed. Closes the port in every case.
 */
function commitToEarlierTab(
  port: MessagePort,
  timeoutMs: number,
): Promise<boolean> {
  return new Promise((resolve) => {
    const timer = setTimeout(() => finish(false), timeoutMs);
    function finish(committed: boolean) {
      clearTimeout(timer);
      port.onmessage = null;
      port.close();
      resolve(committed);
    }
    port.onmessage = (event) => {
      if ((event.data as { committed?: unknown } | null)?.committed === true) {
        finish(true);
      }
    };
    const commit: OpenChatCommit = { commit: true };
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
 *    focuses the tab; a `focus()` call that rejects is a failed attempt. Then it
 *    sends `commit`, and the tab answers `claimed` without navigating. A tab
 *    that does not claim within `timeoutMs` (it closed after it answered ready)
 *    has not navigated, so it is a failed attempt and the worker continues with
 *    the next ready tab.
 * 3. Go: the worker answers a claim with `go` and the tab navigates only after
 *    that message and then confirms with `committed`. Once a tab claimed, the
 *    worker never continues with another tab or opens a window, also when the
 *    confirmation is late, because that tab may already show the chat.
 *
 * A tab that did not declare `OPEN_CHAT_PROTOCOL` in its `ready` answer (an
 * earlier release) gets the earlier protocol instead: `commit` without a
 * protocol, then the wait for `committed`.
 *
 * The worker closes the channel of every tab that it did not choose, so those
 * tabs never receive `commit`. When no tab succeeds, one new window opens at
 * the URL; a rejection of `openWindow` (a browser denial) is not caught.
 */
export async function openNotifiedChat(
  clients: ClickClients,
  origin: string,
  rawUrl: string,
  timeoutMs: number = OPEN_CHAT_ACK_TIMEOUT_MS,
): Promise<void> {
  const url = new URL(rawUrl, origin).href;
  const windows = await clients.matchAll({
    type: "window",
    includeUncontrolled: true,
  });
  const probes = windows
    .filter((client) => new URL(client.url).origin === origin)
    .map((client) => ({ client, probe: probeTab(client, url, timeoutMs) }));
  try {
    // `then` callbacks run in the order the promises settle, so this queue keeps
    // the reply order, also for replies that arrive while another tab is tried.
    const answered: { entry: (typeof probes)[number]; tab: ReadyTab }[] = [];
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
      try {
        await entry.client.focus();
      } catch {
        entry.probe.cancel();
        continue;
      }
      const committed =
        tab.protocol === OPEN_CHAT_PROTOCOL
          ? await commitToTab(tab.port, timeoutMs)
          : await commitToEarlierTab(tab.port, timeoutMs);
      if (committed) return;
    }
  } finally {
    for (const { probe } of probes) probe.cancel();
  }
  await clients.openWindow(url);
}
