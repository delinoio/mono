// SPDX-License-Identifier: Apache-2.0
import "./in-app-browser.css";

const mobileApp =
  /\b(?:Instagram|FBAN|FBAV|FB_IAB|Messenger|NAVER|DaumApps|KAKAOSTORY|TikTok|musical_ly|BytedanceWebview|MicroMessenger|Twitter|Threads|Snapchat|Telegram)\b/i;

// Sign-in must finish in the browser that started it. Never put a one-time
// code or invitation credential into an external app's launch URL.
function isPrivateEntry(url: URL): boolean {
  // Match the routers even when a path segment is percent encoded.
  let path: string;
  try {
    path = decodeURIComponent(url.pathname)
      .replace(/\/+/g, "/")
      .replace(/\/$/, "");
  } catch {
    return true;
  }
  if (
    /^\/(?:callback|github\/setup|(?:billing\/)?invitations\/accept)$/i.test(
      path,
    )
  ) {
    return true;
  }
  for (const params of [
    url.searchParams,
    new URLSearchParams(url.hash.slice(1)),
  ]) {
    for (const key of params.keys()) {
      if (
        /^(?:code|state|secret|token|access_token|id_token|refresh_token)$/i.test(
          key,
        )
      )
        return true;
    }
  }
  return false;
}

/** Resolve only the current document, never a destination supplied by a query parameter. */
export function externalBrowserUrl(
  url: URL,
  userAgent: string,
): string | undefined {
  const android = /\bAndroid\b/i.test(userAgent);
  if (
    (!android && !/\b(?:iPhone|iPad|iPod)\b/i.test(userAgent)) ||
    !/^https?:$/.test(url.protocol) ||
    url.username ||
    url.password ||
    isPrivateEntry(url)
  )
    return;

  if (/\bKAKAOTALK\b/i.test(userAgent)) {
    return "kakaotalk://web/openExternal?url=" + encodeURIComponent(url.href);
  }
  if (/\bLine\//i.test(userAgent)) {
    // LINE may load the marked URL in place. Never repeat that navigation.
    if (url.searchParams.has("openExternalBrowser")) return;
    const target = new URL(url);
    target.search += (target.search ? "&" : "") + "openExternalBrowser=1";
    return target.href;
  }
  if (!mobileApp.test(userAgent)) return;

  if (android) {
    // Keep hash routes intact, but never accept intent directives from the page.
    if (url.href.includes("#Intent;")) return;
    const scheme = url.protocol.slice(0, -1);
    return `intent:${url.href.slice(url.protocol.length)}#Intent;scheme=${scheme};package=com.android.chrome;end`;
  }
  if (url.protocol === "https:") return "x-safari-" + url.href;
}

let attempted = false;

/**
 * Call once at startup, before automatic sign-in. A webview can silently
 * ignore launches without a user gesture, so keep a real link and a way to
 * stay in the app. Native dialog dismissal also handles Escape.
 */
export async function escapeInAppBrowser({
  lang,
  messages,
}: {
  lang: string;
  messages: Readonly<Record<string, string>>;
}): Promise<void> {
  if (typeof window === "undefined" || window.top !== window || attempted)
    return;
  const target = externalBrowserUrl(
    new URL(window.location.href),
    navigator.userAgent,
  );
  if (!target) return;
  attempted = true;

  const dialog = document.createElement("dialog");
  dialog.lang = lang;
  dialog.className = "dui-browser";
  dialog.setAttribute("aria-label", messages["browser.open"]);
  const open = document.createElement("a");
  open.href = target;
  open.textContent = messages["browser.open"];
  const help = document.createElement("p");
  help.textContent = messages["browser.help"];
  const stay = document.createElement("button");
  stay.type = "button";
  stay.textContent = messages["browser.continue"];
  stay.onclick = () => dialog.close();
  dialog.append(help, open, stay);

  const launch = () => {
    try {
      window.location.replace(target);
    } catch {
      // Some hosts reject custom schemes synchronously. Allow manual opening.
    }
  };
  // A custom-scheme navigation during startup can cancel the original
  // document's load event in Chromium, even when the host blocks the launch.
  if (document.readyState === "complete") {
    launch();
  } else {
    window.addEventListener("load", launch, { once: true });
    open.onclick = () => window.removeEventListener("load", launch);
  }
  if (!dialog.showModal) return;
  document.body.append(dialog);
  try {
    dialog.showModal();
  } catch {
    // A host can disable modal dialogs. Never block app startup in that case.
    dialog.remove();
    return;
  }
  await new Promise<void>((resolve) => {
    dialog.onclose = () => resolve();
  });
  window.removeEventListener("load", launch);
  dialog.remove();
}
