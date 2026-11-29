// SPDX-License-Identifier: Apache-2.0
/// <reference lib="webworker" />
import { isRegistered, matchLanguage } from "delino-i18n";
import registry from "../i18n/locales.json";
import { type PushCatalog, pushBodyKey } from "./push-copy.ts";
import { readPushLanguage } from "./push-language.ts";

const worker = self as unknown as ServiceWorkerGlobalScope;

// Rsbuild embeds only the notification keys in the standalone worker.
declare const PUSH_CATALOGS: Record<string, PushCatalog>;
const catalogs = PUSH_CATALOGS;

interface PushPayload {
  organization_id?: unknown;
  session_id?: unknown;
  label?: unknown;
  reason?: unknown;
}

async function notificationCatalog(): Promise<PushCatalog> {
  const stored = await readPushLanguage();
  const lang =
    stored && isRegistered(registry, stored)
      ? stored
      : matchLanguage(registry, worker.navigator.languages);
  return catalogs[lang] ?? catalogs[registry.sourceLang];
}

function readPayload(event: PushEvent): PushPayload {
  try {
    const data = event.data ? event.data.json() : {};
    return data !== null && typeof data === "object" ? data : {};
  } catch {
    return {};
  }
}

function sessionUrl(payload: PushPayload) {
  const org = payload.organization_id;
  const session = payload.session_id;
  if (typeof org !== "string" || typeof session !== "string") return "/";
  return `/orgs/${encodeURIComponent(org)}/sessions/${encodeURIComponent(session)}`;
}

worker.addEventListener("push", (event) => {
  const payload = readPayload(event);
  event.waitUntil(
    notificationCatalog().then((catalog) => {
      const title =
        typeof payload.label === "string" && payload.label !== ""
          ? payload.label
          : catalog["session.untitled"];
      return worker.registration.showNotification(title, {
        body: catalog[pushBodyKey(payload.reason)],
        tag:
          typeof payload.session_id === "string"
            ? payload.session_id
            : undefined,
        data: { url: sessionUrl(payload) },
      });
    }),
  );
});

worker.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = new URL(
    event.notification.data?.url ?? "/",
    worker.location.origin,
  ).href;
  event.waitUntil(
    worker.clients
      .matchAll({ type: "window", includeUncontrolled: true })
      .then((windows) => {
        for (const client of windows) {
          if (client.url === url && "focus" in client) return client.focus();
        }
        return worker.clients.openWindow(url);
      }),
  );
});
