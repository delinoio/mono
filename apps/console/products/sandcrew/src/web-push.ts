// SPDX-License-Identifier: Apache-2.0

/** The service worker at the site root. It handles Web Push only. */
const SERVICE_WORKER_URL = "/sw.js";

/** What this browser supports and allows for Web Push. */
export enum PushSupport {
  /** The browser has no service worker, Push API or Notification API. */
  Unsupported = "unsupported",
  /** The user blocked notifications for the site in the browser. */
  Denied = "denied",
  /** The browser can ask for permission or already granted it. */
  Available = "available",
}

/** The browser APIs that the opt-in uses. Tests pass a fake. */
export interface PushEnvironment {
  serviceWorker: Pick<ServiceWorkerContainer, "register"> | undefined;
  notification:
    | {
        permission: NotificationPermission;
        requestPermission(): Promise<NotificationPermission>;
      }
    | undefined;
  hasPushManager: boolean;
  /**
   * Calls `onChange` after the browser permission for notifications can have
   * changed, for example when the user allows them in the site settings. It
   * returns a function that stops the watch. It never asks for the permission
   * or registers anything. A fake without it never reports a change.
   */
  watchPermission?(onChange: () => void): () => void;
}

/**
 * Watches for a change of the browser notification permission.
 *
 * Workaround: Safari and some other browsers do not fire the `change` event
 * of the notification permission status, so the watch also reports when the
 * window gets focus or the tab becomes visible again, which is when the user
 * returns from the browser settings. Scope: only this watch. Remove the
 * focus and visibility fallback when every supported browser fires the
 * permission status `change` event.
 */
function watchBrowserPermission(onChange: () => void): () => void {
  if (typeof window === "undefined") return () => {};
  let stopped = false;
  let status: PermissionStatus | undefined;
  window.addEventListener("focus", onChange);
  document.addEventListener("visibilitychange", onChange);
  if (typeof navigator !== "undefined" && navigator.permissions) {
    navigator.permissions
      .query({ name: "notifications" })
      .then((result) => {
        if (stopped) return;
        status = result;
        status.addEventListener("change", onChange);
        // The permission can change between the first read and the query.
        onChange();
      })
      .catch((error: unknown) => {
        // Some browsers reject the "notifications" name. The focus and
        // visibility events still cover them.
        console.warn("push_permission_query_failed", { error });
      });
  }
  return () => {
    stopped = true;
    window.removeEventListener("focus", onChange);
    document.removeEventListener("visibilitychange", onChange);
    status?.removeEventListener("change", onChange);
  };
}

export function browserPushEnvironment(): PushEnvironment {
  const nav = typeof navigator === "undefined" ? undefined : navigator;
  return {
    serviceWorker:
      nav !== undefined && "serviceWorker" in nav
        ? nav.serviceWorker
        : undefined,
    notification:
      typeof Notification === "undefined" ? undefined : Notification,
    hasPushManager: typeof PushManager !== "undefined",
    watchPermission: watchBrowserPermission,
  };
}

export function pushSupport(env: PushEnvironment): PushSupport {
  if (
    env.serviceWorker === undefined ||
    env.notification === undefined ||
    !env.hasPushManager
  ) {
    return PushSupport.Unsupported;
  }
  return env.notification.permission === "denied"
    ? PushSupport.Denied
    : PushSupport.Available;
}

/**
 * Subscribes to changes of the push support state, for
 * `useSyncExternalStore`. A browser without push support never changes it,
 * so nothing is watched there.
 */
export function subscribeToPushSupport(
  env: PushEnvironment,
  onChange: () => void,
): () => void {
  if (pushSupport(env) === PushSupport.Unsupported) return () => {};
  return env.watchPermission?.(onChange) ?? (() => {});
}

/** Why turning on notifications did not complete. */
export enum PushOptInFailure {
  Unsupported = "unsupported",
  /** The browser permission prompt closed without granting permission. */
  PermissionNotGranted = "permission-not-granted",
  /** The browser blocks notifications for the site. */
  PermissionDenied = "permission-denied",
}

export class PushOptInError extends Error {
  constructor(readonly failure: PushOptInFailure) {
    super(
      failure === PushOptInFailure.Unsupported
        ? "This browser does not support notifications."
        : failure === PushOptInFailure.PermissionDenied
          ? "Notifications are blocked for this site. Allow them in the browser settings to turn them on."
          : "Notifications were not turned on because permission was not granted. You can try again from this page.",
    );
  }
}

/** The subscription values that RegisterPushSubscription takes. */
interface PushSubscriptionKeys {
  endpoint: string;
  p256dhKey: string;
  authKey: string;
}

/** Decodes a base64url string (with or without padding) into bytes. */
export function base64UrlToBytes(value: string): Uint8Array<ArrayBuffer> {
  const base64 = value.replaceAll("-", "+").replaceAll("_", "/");
  const padded = base64 + "=".repeat((4 - (base64.length % 4)) % 4);
  const binary = atob(padded);
  const bytes = new Uint8Array(new ArrayBuffer(binary.length));
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

/** Encodes bytes as base64url without padding. */
export function bytesToBase64Url(bytes: ArrayBuffer | null): string {
  if (bytes === null) return "";
  let binary = "";
  for (const byte of new Uint8Array(bytes)) binary += String.fromCharCode(byte);
  return btoa(binary)
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}

/** Waits until the registration has an active service worker. */
async function activeWorker(
  registration: Pick<
    ServiceWorkerRegistration,
    "active" | "installing" | "waiting"
  >,
): Promise<void> {
  if (registration.active) return;
  const worker = registration.installing ?? registration.waiting;
  // Without a worker there is nothing to wait for; subscribe() reports it.
  if (!worker) return;
  await new Promise<void>((resolve, reject) => {
    const check = () => {
      if (worker.state === "activated") {
        worker.removeEventListener("statechange", check);
        resolve();
      } else if (worker.state === "redundant") {
        worker.removeEventListener("statechange", check);
        reject(new Error("The notification service worker did not start."));
      }
    };
    worker.addEventListener("statechange", check);
    check();
  });
}

async function subscribeWithCurrentKey(
  registration: ServiceWorkerRegistration,
  applicationServerKey: Uint8Array<ArrayBuffer>,
): Promise<PushSubscription> {
  const { pushManager } = registration;
  const options = { userVisibleOnly: true, applicationServerKey };
  const previous = await pushManager.getSubscription();
  const previousKey = bytesToBase64Url(
    previous?.options.applicationServerKey ?? null,
  );
  try {
    return await pushManager.subscribe(options);
  } catch (error) {
    // The Push API also uses InvalidStateError when there is no active worker.
    if (
      !(error instanceof DOMException && error.name === "InvalidStateError") ||
      !registration.active ||
      !previous ||
      previousKey === bytesToBase64Url(applicationServerKey.buffer)
    ) {
      throw error;
    }

    // Check the endpoint and options again. Another tab can replace the
    // subscription, and getSubscription() can return a new object each time.
    const current = await pushManager.getSubscription();
    if (
      !registration.active ||
      !current ||
      current.endpoint !== previous.endpoint ||
      current.options.userVisibleOnly !== previous.options.userVisibleOnly ||
      bytesToBase64Url(current.options.applicationServerKey) !== previousKey
    ) {
      throw error;
    }

    if (
      !(await current.unsubscribe()) &&
      (await pushManager.getSubscription())
    ) {
      throw error;
    }
    return pushManager.subscribe(options);
  }
}

/**
 * Turns on Web Push for this browser after the user clicked the button:
 * asks for the browser permission, loads the VAPID public key, registers
 * the service worker and subscribes. The browser permission prompt
 * appears only here, never on page load.
 */
export async function subscribeToPush(
  loadVapidPublicKey: () => Promise<string>,
  env: PushEnvironment = browserPushEnvironment(),
): Promise<PushSubscriptionKeys> {
  if (pushSupport(env) === PushSupport.Unsupported) {
    throw new PushOptInError(PushOptInFailure.Unsupported);
  }
  // Ask before any network wait: Safari shows the permission prompt only
  // during the click's transient activation, which a slow request can use
  // up. So the VAPID key loads after the answer.
  const permission = await env.notification!.requestPermission();
  if (permission !== "granted") {
    throw new PushOptInError(
      permission === "denied"
        ? PushOptInFailure.PermissionDenied
        : PushOptInFailure.PermissionNotGranted,
    );
  }
  const vapidPublicKey = await loadVapidPublicKey();
  const registration = await env.serviceWorker!.register(SERVICE_WORKER_URL, {
    scope: "/",
  });
  // On the first opt-in, register() can resolve while the worker is still
  // installing, and subscribe() needs an active worker.
  await activeWorker(registration);
  const subscription = await subscribeWithCurrentKey(
    registration,
    base64UrlToBytes(vapidPublicKey),
  );
  return {
    endpoint: subscription.endpoint,
    p256dhKey: bytesToBase64Url(subscription.getKey("p256dh")),
    authKey: bytesToBase64Url(subscription.getKey("auth")),
  };
}

/** A short browser name for the subscription list, for example "Firefox on Linux". */
export function browserLabel(userAgent: string): string {
  const browser = /EdgA?\/|EdgiOS\//.test(userAgent)
    ? "Edge"
    : /Firefox\/|FxiOS\//.test(userAgent)
      ? "Firefox"
      : // Opera and Samsung Internet are Chromium forks whose user agents also
        // contain "Chrome/", so they must be matched before the Chrome branch.
        // Opera on iOS uses the OPT marker and a Safari compatibility marker.
        /OPR\/|OPT\//.test(userAgent)
        ? "Opera"
        : /SamsungBrowser\//.test(userAgent)
          ? "Samsung Internet"
          : /Chrome\/|CriOS\//.test(userAgent)
            ? "Chrome"
            : /Safari\//.test(userAgent)
              ? "Safari"
              : "Browser";
  const os = /Windows/.test(userAgent)
    ? "Windows"
    : /Android/.test(userAgent)
      ? "Android"
      : /iPhone|iPad/.test(userAgent)
        ? "iOS"
        : /Mac OS X|Macintosh/.test(userAgent)
          ? "macOS"
          : /Linux/.test(userAgent)
            ? "Linux"
            : undefined;
  return os === undefined ? browser : `${browser} on ${os}`;
}
