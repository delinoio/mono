// SPDX-License-Identifier: Apache-2.0

/** Message type that the worker posts to a console tab to open a chat. */
export const OPEN_CHAT_MESSAGE_TYPE = "open-chat";

/** How long the worker waits for a tab to confirm that it opened the chat. */
export const OPEN_CHAT_ACK_TIMEOUT_MS = 1500;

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
 * Asks one tab to show `url` and resolves true when the tab confirms it within
 * `timeoutMs`. The tab navigates inside the console, so the client URL that the
 * browser reports (the URL at load time for some browsers) does not matter.
 */
function askToOpen(
  client: ClickWindowClient,
  url: string,
  timeoutMs: number,
): Promise<boolean> {
  return new Promise((resolve) => {
    const channel = new MessageChannel();
    const timer = setTimeout(() => finish(false), timeoutMs);
    function finish(acked: boolean) {
      clearTimeout(timer);
      channel.port1.close();
      resolve(acked);
    }
    channel.port1.onmessage = (event) =>
      finish((event.data as { ok?: unknown } | null)?.ok === true);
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
 * tab that confirms the in-app navigation is focused; when no tab confirms in
 * time, a new window opens at the URL.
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
    if (await askToOpen(client, url, timeoutMs)) {
      await client.focus();
      return;
    }
  }
  await clients.openWindow(url);
}
