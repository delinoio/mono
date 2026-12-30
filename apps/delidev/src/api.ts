// SPDX-License-Identifier: Apache-2.0
import { createConnectTransport } from "@connectrpc/connect-web";
import { useRef } from "react";
import { call, ErrorCode, failedWith } from "./ipc.ts";

// The generated clients own serialization and Connect error handling. Only
// the native transport knows the actual origins and the bearer credentials.
export function sandTransport(
  session: string,
  expired: () => void,
  organizationId?: string,
) {
  return createConnectTransport({
    baseUrl: "https://sand.invalid",
    useBinaryFormat: false,
    fetch: async (url, init) => {
      init?.signal?.throwIfAborted();
      const path = new URL(String(url)).pathname;
      const body = await new Response(init?.body).json();
      init?.signal?.throwIfAborted();
      try {
        const args: Record<string, unknown> = { session, path, body };
        if (organizationId) args.organizationId = organizationId;
        const reply = await call<{ status: number; body: string }>(
          "sand_rpc",
          args,
        );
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

/**
 * Opens an allowlisted external HTTPS URL (checkout, invoice PDF, GitHub App
 * setup) in the system browser through the Rust shell.
 */
export function openExternalUrl(url: string): Promise<void> {
  return call<void>("sand_open_external", { url });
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

// Reuse the UUID after an uncertain response. Editing the request starts a
// separate action. A successful action always consumes its ID.
export function useRequestIds() {
  const ids = useRef(new Map<string, string>());
  function forAttempt(key: string) {
    const previous = ids.current.get(key);
    if (previous) return { id: previous, replayOnly: true };
    const id = uuidV7();
    ids.current.set(key, id);
    return { id, replayOnly: false };
  }
  return {
    forAttempt,
    forInput(key: string) {
      return forAttempt(key).id;
    },
    done(key: string) {
      ids.current.delete(key);
    },
  };
}

const MICRO_PER_CREDIT = 1_000n;

/**
 * Formats micro-USD as Delino prepaid credits (1 USD = 1,000 credits, 1 credit
 * = 1,000 micro-USD) with exact bigint arithmetic and up to 3 decimal places,
 * omitting trailing zeros per docs/repository-billing-contract.md.
 */
export function formatCredits(microUsd: bigint, lang: string): string {
  const negative = microUsd < 0n;
  const abs = negative ? -microUsd : microUsd;
  const whole = abs / MICRO_PER_CREDIT;
  const frac = Number(abs % MICRO_PER_CREDIT);
  const wholeFormatted = new Intl.NumberFormat(lang).format(whole);
  const sign = negative ? "-" : "";
  if (frac === 0) return `${sign}${wholeFormatted}`;
  const decimalSep =
    new Intl.NumberFormat(lang)
      .formatToParts(1.1)
      .find((part) => part.type === "decimal")?.value ?? ".";
  const fracStr = String(frac).padStart(3, "0").replace(/0+$/, "");
  return `${sign}${wholeFormatted}${decimalSep}${fracStr}`;
}

/**
 * Formats micro-USD as an actual USD payment amount (2 decimal places) with
 * exact bigint arithmetic.
 */
export function formatUsd(microUsd: bigint, lang: string): string {
  const negative = microUsd < 0n;
  const abs = negative ? -microUsd : microUsd;
  const cents = abs / 10_000n;
  const dollars = cents / 100n;
  const remCents = Number(cents % 100n);
  const formatted = new Intl.NumberFormat(lang, {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(Number(dollars) + remCents / 100);
  return negative ? `-${formatted}` : formatted;
}

/** Formats a protobuf Timestamp or unix seconds into a localized short date/time. */
export function formatTimestamp(
  ts: { seconds: bigint } | undefined,
  lang: string,
): string {
  if (!ts || ts.seconds === 0n) return "";
  return new Intl.DateTimeFormat(lang, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(new Date(Number(ts.seconds) * 1000));
}

export const MICRO_USD_PER_CREDIT = MICRO_PER_CREDIT;
