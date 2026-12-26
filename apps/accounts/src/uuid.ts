// SPDX-License-Identifier: Apache-2.0

/**
 * A UUID v7 for the top-up `idempotency_key`, from the Web Crypto API. The
 * time stays a `number` of milliseconds; it is not money.
 */
export function uuidV7(now: number = Date.now()): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  let ms = now;
  for (let i = 5; i >= 0; i--) {
    bytes[i] = ms % 256;
    ms = Math.floor(ms / 256);
  }
  bytes[6] = 0x70 | (bytes[6]! & 0x0f);
  bytes[8] = 0x80 | (bytes[8]! & 0x3f);
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
    "",
  );
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/**
 * Whether two billing account IDs name the same account. UUIDs are
 * case-insensitive, so a route that keeps the case of a typed URL must still
 * match the lowercase ID that accounts-api returns.
 */
export function sameBillingAccountId(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}
