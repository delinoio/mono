// SPDX-License-Identifier: Apache-2.0
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect } from "react";
import { type MessageKey, useI18n } from "../i18n.ts";
import { call, type CommandFailure } from "../ipc.ts";
import { ServiceId } from "../types.ts";

export enum EventSource {
  Webhook = "webhook",
  CheckRequest = "check-request",
}

export enum NotificationState {
  Active = "active",
  Pending = "pending",
  Off = "off",
  Missing = "missing",
  OtherRelay = "other-relay",
}

export interface Registration {
  id: string;
  kind: string;
  name: string;
  createdAtMs: number;
}

export interface ConnectionNotifications {
  connectionId: string;
  serviceId: ServiceId;
  eventSource: EventSource;
  state: NotificationState;
  registrations: Registration[];
  createdAtMs: number;
}

export interface DeletedNotifications {
  remaining: (Registration & { failure: CommandFailure })[];
}

export interface RelayInfo {
  url: string;
  acceptInsecureHttp: boolean;
  isDefault: boolean;
  connection: "idle" | "connecting" | "connected" | "failed";
  failure: CommandFailure | null;
}

/** What the notifications of a service are about, and how to set them up. */
export interface NotificationText {
  intro: MessageKey;
  /** The app can register the webhook itself. */
  automatic?: MessageKey;
  /** The steps for a user who registers the webhook. None for checks. */
  steps?: readonly MessageKey[];
  guide?: string;
}

const texts: Record<ServiceId, NotificationText> = {
  [ServiceId.Sentry]: {
    intro: "notify.intro.issues",
    automatic: "notify.auto.project",
    steps: ["notify.steps.sentry1", "notify.steps.sentry2"],
  },
  [ServiceId.Glitchtip]: {
    intro: "notify.intro.issues",
    automatic: "notify.auto.project",
    steps: ["notify.steps.glitchtip1", "notify.steps.glitchtip2"],
  },
  [ServiceId.Grafana]: {
    intro: "notify.intro.alerts",
    automatic: "notify.auto.grafana",
    steps: ["notify.steps.grafana1", "notify.steps.grafana2"],
  },
  [ServiceId.Cloudflare]: {
    intro: "notify.intro.cloudflare",
    automatic: "notify.auto.cloudflare",
    steps: ["notify.steps.cloudflare1", "notify.steps.cloudflare2"],
  },
  [ServiceId.Posthog]: {
    intro: "notify.intro.posthog",
    automatic: "notify.auto.posthog",
    steps: ["notify.steps.posthog1", "notify.steps.posthog2"],
  },
  [ServiceId.Supabase]: {
    intro: "notify.intro.supabase",
    automatic: "notify.auto.supabase",
    steps: ["notify.steps.supabase1", "notify.steps.supabase2"],
  },
  [ServiceId.SearchConsole]: { intro: "notify.intro.searchConsole" },
  [ServiceId.Firebase]: {
    intro: "notify.intro.firebase",
    steps: ["notify.steps.firebase1", "notify.steps.firebase2"],
    guide:
      "https://github.com/delinoio/mono/blob/main/oss-servers/delidev/firebase/README.md",
  },
};

/** `undefined` for a service of a newer version. */
export function notificationText(
  serviceId: string,
): NotificationText | undefined {
  return Object.hasOwn(texts, serviceId)
    ? texts[serviceId as ServiceId]
    : undefined;
}

export function useNotifications() {
  return useQuery({
    queryKey: ["notifications"],
    queryFn: () => call<ConnectionNotifications[]>("notifications_list"),
    staleTime: 0,
    // The app tries a relay that did not answer again without the frontend.
    refetchInterval: (query) =>
      query.state.data?.some(({ state }) => state === NotificationState.Pending)
        ? 5_000
        : 30_000,
  });
}

export function useNotificationsChanged() {
  const client = useQueryClient();
  return useCallback(
    () =>
      Promise.all([
        client.invalidateQueries({ queryKey: ["notifications"] }),
        client.invalidateQueries({ queryKey: ["relay"] }),
      ]),
    [client],
  );
}

export function useRelay() {
  return useQuery({
    queryKey: ["relay"],
    queryFn: () => call<RelayInfo>("relay_read"),
    staleTime: 0,
    // The stream connects by itself.
    refetchInterval: (query) =>
      query.state.data?.connection === "connecting" ? 2_000 : 15_000,
  });
}

/**
 * Gives the Rust shell the translated texts for the notifications of a check,
 * because a check runs without the frontend.
 */
export function useCheckTexts(enabled: boolean) {
  const { t } = useI18n();
  useEffect(() => {
    if (!enabled) return;
    const checkTexts = {
      sitemapErrors: t("check.sitemapErrors"),
      sitemapWarnings: t("check.sitemapWarnings"),
      projectHealthy: t("check.projectHealthy"),
      projectUnhealthy: t("check.projectUnhealthy"),
      projectInactive: t("check.projectInactive"),
      projectFailed: t("check.projectFailed"),
      projectRemoved: t("check.projectRemoved"),
    };
    call("notification_texts_set", { texts: checkTexts }).catch(
      (error: unknown) => {
        // A notification then contains the name of the connection.
        console.error("notification_texts_failed", error);
      },
    );
  }, [enabled, t]);
}
