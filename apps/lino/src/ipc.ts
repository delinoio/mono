// SPDX-License-Identifier: Apache-2.0
import { base64Encode } from "@bufbuild/protobuf/wire";
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { RateLimitDetailSchema } from "@delino/lino-protos/v1/lino_pb";
import { invoke, isTauri } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import { createContext, useContext } from "react";

export type Platform = "linux" | "macos" | "windows" | "ios" | "android";
export const PlatformContext = createContext<Platform | undefined>(undefined);

export function supportsSetup(platform?: Platform) {
  return platform === "macos" || platform === "windows";
}

export function useDesktop() {
  const platform = useContext(PlatformContext);
  return platform === "linux" || supportsSetup(platform);
}

export interface Session {
  platform: Platform;
  configured: boolean;
  sessionId: string | null;
}

export function isRateLimited(error: unknown): boolean {
  if (error instanceof ConnectError)
    return (
      error.code === Code.ResourceExhausted &&
      error.findDetails(RateLimitDetailSchema).length > 0
    );
  // The native share commands reject with the Connect JSON envelope directly.
  return (
    typeof error === "object" &&
    error !== null &&
    "code" in error &&
    error.code === "resource_exhausted" &&
    "details" in error &&
    Array.isArray(error.details) &&
    error.details.some(
      (detail) => detail?.type === RateLimitDetailSchema.typeName,
    )
  );
}

async function shareCommand<T>(sessionId: string, command: string, args = {}) {
  try {
    return await invoke<T>(command, { sessionId, ...args });
  } catch (error) {
    if ((error as { code?: string } | null)?.code === "unauthenticated") {
      expired.dispatchEvent(new CustomEvent("expired", { detail: sessionId }));
    }
    throw error;
  }
}

export const native = {
  available: isTauri,
  status: () => invoke<Session>("lino_status"),
  signIn: () => invoke<string>("lino_sign_in"),
  signOut: () => invoke<void>("lino_sign_out"),
  share: (sessionId: string) =>
    shareCommand<{ id: string; items: string[] } | null>(
      sessionId,
      "lino_share",
    ),
  finishShare: (
    sessionId: string,
    account: string,
    id: string,
    save: boolean,
  ) =>
    shareCommand<void>(sessionId, "lino_finish_share", { account, id, save }),
  open: (url: string) => invoke<void>("lino_open", { url }),
  save: (name: string, content: Uint8Array) =>
    invoke<boolean>("lino_save_file", { name, content: base64Encode(content) }),
  uninstall: () => invoke<void>("lino_uninstall"),
  recognize: (bytes: Uint8Array, mime: string) =>
    invoke<string>("lino_recognize", {
      contentBase64: base64Encode(bytes),
      mime,
    }),
  tray: (labels: Record<string, string>) =>
    invoke<void>("lino_tray", { labels }),
  notify: (body: string) =>
    invoke<void>("lino_notify", { title: "Lino", body }),
  onComputer: (show: () => void) => listen("lino-computer", show),
};

export const expired = new EventTarget();

// Use the constructor until all supported system webviews have Response.json.
function jsonResponse(value: unknown, status = 200) {
  const body = JSON.stringify(value);
  if (body === undefined) throw new TypeError("Expected a JSON response body");
  return new Response(body, {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

// iOS 15.0 lacks both throwIfAborted and reason. Use throwIfAborted once
// all supported webviews provide it.
function checkAborted(signal?: AbortSignal | null) {
  if (!signal?.aborted) return;
  const reason: unknown = signal.reason;
  throw reason === undefined
    ? new DOMException("This operation was aborted", "AbortError")
    : reason;
}

// The native host chooses the destination from a procedure allowlist. The
// fetch adapter keeps Connect's JSON encoding, including error details.
export function linoTransport(sessionId: string) {
  return createConnectTransport({
    baseUrl: "https://lino.invalid",
    useBinaryFormat: false,
    fetch: async (url, init) => {
      const signal = init?.signal;
      checkAborted(signal);
      const procedure = new URL(String(url)).pathname;
      const message = await new Response(init?.body).json();
      checkAborted(signal);
      try {
        const result = await invoke("lino_rpc", {
          sessionId,
          procedure,
          message,
        });
        checkAborted(signal);
        return jsonResponse(result);
      } catch (error) {
        checkAborted(signal);
        if (typeof error !== "object" || !error || !("code" in error)) {
          return jsonResponse({ code: "unavailable" }, 503);
        }
        if (error.code === "unauthenticated") {
          expired.dispatchEvent(
            new CustomEvent("expired", { detail: sessionId }),
          );
        }
        return jsonResponse(error, 500);
      }
    },
  });
}

export function uuidV7(now = Date.now()) {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  for (let i = 5; i >= 0; i--) {
    bytes[i] = now % 256;
    now = Math.floor(now / 256);
  }
  bytes[6] = (bytes[6] & 15) | 112;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
  return [
    hex.slice(0, 8),
    hex.slice(8, 12),
    hex.slice(12, 16),
    hex.slice(16, 20),
    hex.slice(20),
  ].join("-");
}
