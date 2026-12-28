// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback } from "react";
import { call, hasBackend } from "./ipc.ts";
export interface TelemetryChoices {
  analytics: boolean;
  errorReports: boolean;
}

export interface TelemetryStatus extends TelemetryChoices {
  /** `false` until the user answered on this device. */
  answered: boolean;
}

/** What the user did. The Rust shell sends it only with the permission. */
export type UsageEvent = { name: "app-started" };

const telemetryKey = ["telemetry"];

export function useTelemetry() {
  return useQuery({
    queryKey: telemetryKey,
    queryFn: () => call<TelemetryStatus>("telemetry_read"),
    staleTime: Number.POSITIVE_INFINITY,
  });
}

export function useTelemetryUpdate() {
  const client = useQueryClient();
  return useCallback(
    async (changes: Partial<TelemetryChoices>) => {
      try {
        const status = await call<TelemetryStatus>("telemetry_update", {
          changes,
        });
        client.setQueryData(telemetryKey, status);
      } catch (error) {
        // The Rust shell stops sending also when it cannot store the choice.
        void client.invalidateQueries({ queryKey: telemetryKey });
        throw error;
      }
    },
    [client],
  );
}

/**
 * Continues without a stored answer, for example when the disk is full. The
 * Rust shell sends nothing then, and the app asks again at its next start.
 */
export function useTelemetrySkip() {
  const client = useQueryClient();
  return useCallback(async () => {
    // A failed update reads the choices again, which would ask again now.
    await client.cancelQueries({ queryKey: telemetryKey });
    client.setQueryData<TelemetryStatus>(telemetryKey, {
      answered: true,
      analytics: false,
      errorReports: false,
    });
  }, [client]);
}

/** Nothing in the app depends on the result. */
export function record(event: UsageEvent): void {
  if (!hasBackend()) return;
  call("telemetry_record", { event }).catch(() => {});
}

interface Frame {
  file: string;
  function: string | null;
  line: number;
  column: number;
}

/** What `telemetry_report` accepts. */
const code = /^[\w$.<>-]{1,200}$/;
const MAX_FRAMES = 50;

const chromiumFrame =
  /^[ \t]+at (?:(?:async )?(.+?) \()?([^\s()]+):(\d+):(\d+)\)?$/;
const webKitFrame = /^(?:([^@\s]*)@)?([^\s@]+):(\d+):(\d+)$/;
const webKitFirstLine =
  /^(?:[^@\n]*@)?(?:[^\s@]+:\d+:\d+|\[native code\])(?:\n|$)/;

/**
 * Reads Chromium frames after the message header, or WebKit frames from
 * the headerless trace.
 */
export function parseStack(
  stack: string | undefined,
  message: string,
): Frame[] {
  if (!stack) return [];

  let framePattern = webKitFrame;
  const chromiumName = /^[^:\r\n]+(?=: |\n)/.exec(stack)?.[0];
  if (
    (chromiumName && stack.startsWith(": ", chromiumName.length)) ||
    /^[ \t]+at /m.test(stack)
  ) {
    // The captured name can differ from error.name. Anchor the full message
    // to the beginning of the trace so a frame cannot masquerade as the header.
    if (!chromiumName) return [];
    const header = message
      ? `${chromiumName}: ${message}\n`
      : `${chromiumName}\n`;
    if (!stack.startsWith(header)) return [];
    stack = stack.slice(header.length);
    framePattern = chromiumFrame;
  } else if (!webKitFirstLine.test(stack)) {
    return [];
  }

  const frames: Frame[] = [];
  for (const line of stack.split("\n")) {
    const match = framePattern.exec(line);
    if (!match) continue;
    const [, name, url = "", row, column] = match;
    const file =
      url
        .replace(/[?#].*$/, "")
        .split("/")
        .at(-1) ?? "";
    if (!code.test(file)) continue;
    frames.push({
      file,
      function: name && code.test(name) ? name : null,
      line: Number(row),
      column: Number(column),
    });
    if (frames.length === MAX_FRAMES) break;
  }
  return frames;
}

/**
 * Reports a defect without its message, which can contain data of a service.
 * The user allows this in the settings, and the Rust shell checks it.
 */
export function reportError(error: unknown): void {
  // A failed command is a normal result, and the screen shows it.
  if (!hasBackend() || !(error instanceof Error)) return;
  if (error.name === "CommandError") return;
  const report = {
    name: code.test(error.name) ? error.name : "Error",
    frames: parseStack(error.stack, error.message),
  };
  call("telemetry_report", { error: report }).catch(() => {});
}

/** Reports the defects that no component handles. */
export function reportUnhandledErrors(): void {
  window.addEventListener("error", (event) => reportError(event.error));
  window.addEventListener("unhandledrejection", (event) =>
    reportError(event.reason),
  );
}
