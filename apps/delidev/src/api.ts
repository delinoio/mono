// SPDX-License-Identifier: Apache-2.0
import { createConnectTransport } from "@connectrpc/connect-web";
import { call, failedWith, ErrorCode } from "./ipc.ts";

// The generated clients own serialization and Connect error handling. Only
// the native transport knows the actual origins and the bearer credentials.
export function sandTransport(session: string, expired: () => void) {
  return createConnectTransport({
    baseUrl: "https://sand.invalid",
    useBinaryFormat: false,
    fetch: async (url, init) => {
      init?.signal?.throwIfAborted();
      const path = new URL(String(url)).pathname;
      const body = await new Response(init?.body).json();
      init?.signal?.throwIfAborted();
      try {
        const reply = await call<{ status: number; body: string }>("sand_rpc", {
          session,
          path,
          body,
        });
        return new Response(reply.body, {
          status: reply.status,
          headers: { "content-type": "application/json" },
        });
      } catch (error) {
        if (failedWith(error, ErrorCode.CredentialExpired)) expired();
        throw error;
      }
    },
  });
}

export async function pages<T>(
  signal: AbortSignal,
  read: (pageToken: string) => Promise<{ items: T[]; nextPageToken: string }>,
) {
  const items: T[] = [];
  const seen = new Set<string>();
  let token = "";
  do {
    signal.throwIfAborted();
    if (seen.has(token)) throw new Error("Repeated page token");
    seen.add(token);
    const page = await read(token);
    items.push(...page.items);
    token = page.nextPageToken;
  } while (token);
  return items;
}
export function uuidV7(now = Date.now()): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  let ms = now;
  for (let i = 5; i >= 0; i--) {
    bytes[i] = ms % 256;
    ms = Math.floor(ms / 256);
  }
  bytes[6] = (bytes[6]! & 0x0f) | 0x70;
  bytes[8] = (bytes[8]! & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
    "",
  );
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
