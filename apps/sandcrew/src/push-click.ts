// SPDX-License-Identifier: Apache-2.0

/** Message type that the worker posts to a console tab to open a chat. */
export const OPEN_CHAT_MESSAGE_TYPE = "open-chat";

/** How long the worker waits for a tab to confirm that it opened the chat. */
export const OPEN_CHAT_ACK_TIMEOUT_MS = 1500;

/** Message that the worker posts on the channel to the tab it selected. */
export interface OpenChatCommit {
  commit: true;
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
 * Offers `url` to one tab in two phases over a private `MessageChannel`. The
 * tab first answers `{ ready: true }` without navigating. The worker then
 * decides whether this tab is the destination: it posts `{ commit: true }` and
 * the tab navigates only after that message. A tab that answers after the
 * timeout, or after the worker chose another destination, finds a closed port
 * and never receives the commit, so it keeps its route and history.
 *
 * Resolves with the channel port when the tab is ready within `timeoutMs`, and
 * with `undefined` otherwise (the port is closed then). The tab navigates inside
 * the console, so the client URL that the browser reports (the URL at load time
 * for some browsers) does not matter.
 */
function offerToTab(
  client: ClickWindowClient,
  url: string,
  timeoutMs: number,
): Promise<MessagePort | undefined> {
  return new Promise((resolve) => {
    const channel = new MessageChannel();
    const timer = setTimeout(() => finish(false), timeoutMs);
    function finish(ready: boolean) {
      clearTimeout(timer);
      channel.port1.onmessage = null;
      if (ready) {
        resolve(channel.port1);
      } else {
        channel.port1.close();
        resolve(undefined);
      }
    }
    channel.port1.onmessage = (event) =>
      finish((event.data as { ready?: unknown } | null)?.ready === true);
    try {
      const message: OpenChatMessage = { type: OPEN_CHAT_MESSAGE_TYPE, url };
      client.postMessage(message, [channel.port2]);
    } catch {
      finish(false);
    }
  });
}

/**
 * Shows the chat at `rawUrl` after a notification click. The first same-origin
 * tab that is ready in time and whose focus succeeds is told to navigate; only
 * that tab navigates. A tab whose `focus()` rejects counts as a failed attempt
 * and the search continues with the next tab. When no tab succeeds, one new
 * window opens at the URL; a rejection of `openWindow` (a browser denial) is
 * not caught.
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
  for (const client of windows) {
    if (new URL(client.url).origin !== origin) continue;
    const port = await offerToTab(client, url, timeoutMs);
    if (port === undefined) continue;
    try {
      await client.focus();
    } catch {
      port.close();
      continue;
    }
    const commit: OpenChatCommit = { commit: true };
    port.postMessage(commit);
    return;
  }
  await clients.openWindow(url);
}
