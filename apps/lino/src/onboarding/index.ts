// SPDX-License-Identifier: Apache-2.0
import { useEffect, useMemo, useSyncExternalStore } from "react";
import { invoke } from "@tauri-apps/api/core";
import { linoTransport } from "../ipc.ts";
import { createSetup } from "./setup.ts";
import type { DeviceStatus } from "./types.ts";

export type {
  ComputerMode,
  DeviceStatus,
  Limits,
  SetupError,
  SetupState,
  SetupStep,
} from "./types.ts";

export function useOnboarding(
  auth: { sessionId: string; userId?: string } | null,
) {
  const sessionId = auth?.sessionId;
  const userId = auth?.userId;
  const controller = useMemo(
    () =>
      createSetup(
        linoTransport(sessionId ?? ""),
        (request) => invoke<DeviceStatus>("ownsand", request),
        userId,
      ),
    [sessionId, userId],
  );
  const state = useSyncExternalStore(controller.subscribe, controller.snapshot);
  useEffect(() => {
    controller.active(Boolean(sessionId));
    void controller.actions.refresh();
    const timer = setInterval(controller.actions.refresh, 30_000);
    return () => {
      controller.active(false);
      clearInterval(timer);
    };
  }, [controller, sessionId]);
  return { state, ...controller.actions };
}
