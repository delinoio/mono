// SPDX-License-Identifier: Apache-2.0
import { alertBody, type AlertEvent, type AlertType } from "./body.ts";

// The result of one alert, as the log names it.
export const ForwardResult = Object.freeze({
  Sent: "sent",
  TooOld: "too_old",
  InvalidUrl: "invalid_url",
  Rejected: "rejected",
  Temporary: "temporary",
});
export type ForwardResult = (typeof ForwardResult)[keyof typeof ForwardResult];

// Cloud Functions repeats a failed event for up to 24 hours. The relay detects a
// repeated event for one hour, and an old alert has little use.
export const maxAgeMs = 60 * 60 * 1000;
const timeoutMs = 20_000;

export interface ForwardOptions {
  // The endpoint URL. It contains the endpoint secret, so no log and no error
  // contains it.
  url: string;
  now?: () => number;
  log: (
    severity: "INFO" | "ERROR",
    fields: {
      result: ForwardResult;
      alertType: AlertType;
      eventId: string;
      status?: number;
    },
  ) => void;
}

function endpoint(text: string): URL | undefined {
  try {
    const url = new URL(text.trim());
    return url.protocol === "https:" && /\/v1\/hooks\/[^/]+$/.test(url.pathname)
      ? url
      : undefined;
  } catch {
    return undefined;
  }
}

// Sends one alert to the relay. It throws only when another attempt can help,
// because Cloud Functions then repeats the event.
export async function forward(
  alertType: AlertType,
  event: AlertEvent,
  { url, now = Date.now, log }: ForwardOptions,
): Promise<ForwardResult> {
  const report = (result: ForwardResult, status?: number) => {
    log(result === ForwardResult.Sent ? "INFO" : "ERROR", {
      result,
      alertType,
      eventId: event.id,
      ...(status === undefined ? {} : { status }),
    });
    return result;
  };
  if (now() - Date.parse(event.time) > maxAgeMs)
    return report(ForwardResult.TooOld);
  const target = endpoint(url);
  if (!target) return report(ForwardResult.InvalidUrl);

  let status: number | undefined;
  try {
    const response = await fetch(target, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(alertBody(alertType, event)),
      // The URL is a secret, so do not send the alert to another address.
      redirect: "manual",
      signal: AbortSignal.timeout(timeoutMs),
    });
    status = response.status;
    await response.body?.cancel();
  } catch {
    // The error can contain the address. A missing status stands for it.
  }
  if (status !== undefined && status >= 200 && status < 300)
    return report(ForwardResult.Sent, status);
  if (status !== undefined && status !== 429 && status < 500)
    return report(ForwardResult.Rejected, status);
  report(ForwardResult.Temporary, status);
  throw new Error("The relay did not accept the alert. Try again.");
}
