// SPDX-License-Identifier: Apache-2.0
import type { MessageKey } from "../i18n.ts";
import { Region, type Server, ServiceId } from "../types.ts";

interface ServiceText {
  /** The product name, which no language translates. */
  name: string;
  /** What the app shows for the service. */
  summary: MessageKey;
  /** What the token needs. Services without a token have none. */
  tokenHint?: MessageKey;
  /** The page of the service where the user creates a token. */
  tokenPage?: (server: Server | null) => string | null;
}

/** A server can have a path, for example `https://example.com/grafana`. */
const pageOf = (serverUrl: string, path: string) =>
  new URL(path, serverUrl.trim().replace(/\/*$/, "/")).href;

const onServer = (path: string) => (server: Server | null) =>
  server?.type === "url" ? pageOf(server.url, path) : null;

const services: Record<ServiceId, ServiceText> = {
  [ServiceId.Sentry]: {
    name: "Sentry",
    summary: "service.issues",
    tokenHint: "token.sentry",
    tokenPage: (server) =>
      server?.type === "region" && server.region === Region.Eu
        ? "https://de.sentry.io/settings/account/api/auth-tokens/"
        : "https://us.sentry.io/settings/account/api/auth-tokens/",
  },
  [ServiceId.Glitchtip]: {
    name: "GlitchTip",
    summary: "service.issues",
    tokenHint: "token.glitchtip",
    tokenPage: onServer("profile/auth-tokens"),
  },
  [ServiceId.Grafana]: {
    name: "Grafana",
    summary: "service.grafana",
    tokenHint: "token.grafana",
    tokenPage: onServer("org/serviceaccounts"),
  },
  [ServiceId.Cloudflare]: {
    name: "Cloudflare",
    summary: "service.cloudflare",
    tokenHint: "token.cloudflare",
    tokenPage: () => "https://dash.cloudflare.com/profile/api-tokens",
  },
  [ServiceId.Posthog]: {
    name: "PostHog",
    summary: "service.posthog",
    tokenHint: "token.posthog",
    tokenPage: (server) =>
      server?.type === "url"
        ? pageOf(server.url, "settings/user-api-keys")
        : `https://${server?.region === Region.Eu ? "eu" : "us"}.posthog.com/settings/user-api-keys`,
  },
  [ServiceId.Supabase]: {
    name: "Supabase",
    summary: "service.supabase",
    tokenHint: "token.supabase",
    tokenPage: () => "https://supabase.com/dashboard/account/tokens",
  },
  [ServiceId.SearchConsole]: {
    name: "Google Search Console",
    summary: "service.searchConsole",
  },
  [ServiceId.Firebase]: {
    name: "Firebase",
    summary: "service.firebase",
  },
};

/** The texts of a service, or `undefined` for one that a newer app added. */
export function serviceText(serviceId: string): ServiceText | undefined {
  return Object.hasOwn(services, serviceId)
    ? services[serviceId as ServiceId]
    : undefined;
}

export function serviceName(serviceId: string): string {
  return serviceText(serviceId)?.name ?? serviceId;
}
