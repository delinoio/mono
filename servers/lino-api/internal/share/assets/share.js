// SPDX-License-Identifier: FSL-1.1-ALv2
import { claim, discard, load, prune } from "./drafts.js";
import {
  authorizationURL,
  forgetFlow,
  json,
  RateLimitError,
  signIn,
} from "./auth.js";

const query = new URLSearchParams(location.search);
const incoming = location.hash.slice(1);
history.replaceState(null, "", "/share/");
const draftKey = "lino.share.draft";
if (incoming && incoming !== "invalid") {
  forgetFlow();
  sessionStorage.setItem(draftKey, incoming);
}
const byId = (id) => document.getElementById(id);
const shell = byId("shell");
const language = byId("language");
const primary = byId("primary");
const cancel = byId("cancel");
const preview = byId("draft");
const catalog = await json("./messages.json");
const { locales, messages } = catalog;
const selectionKey = "delino.language.selection";

// The server serves this page without the React runtime. Keep its record
// format and generation order in sync with delino-i18n.
function readSelection() {
  try {
    const selection = JSON.parse(localStorage.getItem(selectionKey));
    if (
      typeof selection?.lang === "string" &&
      Number.isSafeInteger(selection.generation) &&
      selection.generation > 0
    )
      return selection;
  } catch {
    // Storage may be blocked or contain malformed JSON.
  }
  return null;
}

const saved = readSelection()?.lang.toLowerCase();
const stored = locales.find(({ lang }) => lang.toLowerCase() === saved);
for (const { lang, label } of locales) language.add(new Option(label, lang));
language.value =
  stored?.lang ??
  navigator.languages
    .map(
      (value) =>
        locales.find(
          ({ lang }) =>
            lang === value || lang.split("-")[0] === value.split("-")[0],
        )?.lang,
    )
    .find(Boolean) ??
  "en";
language.hidden = false;
language.onchange = () => {
  const previous = readSelection()?.generation ?? 0;
  const generation = Math.min(
    Number.MAX_SAFE_INTEGER,
    Math.max(Date.now(), previous + 1),
  );
  try {
    localStorage.setItem(
      selectionKey,
      JSON.stringify({ lang: language.value, generation }),
    );
  } catch {
    // The selected language still applies to this page.
  }
  render();
};

let handle = sessionStorage.getItem(draftKey);
let config;
let draft;
let account;
let timer;
let status = "busy";

function render() {
  const t = messages[language.value];
  document.documentElement.lang = language.value;
  if (shell?.dataset) shell.dataset.status = status;
  else shell?.setAttribute?.("data-status", status);
  language.setAttribute("aria-label", t.language);
  byId("heading").textContent = draft
    ? t.review
    : status === "instructions"
      ? t.install
      : t[status];
  byId("message").textContent =
    draft || status === "instructions" ? t[status] : "";
  byId("account").textContent = account
    ? t.account + "\n" + account.userId
    : "";
  preview.replaceChildren();
  preview.hidden = !draft;
  if (draft) {
    for (const item of draft.items) {
      const entries = [
        [item.title, "draft-title"],
        [item.text, ""],
        [item.url !== item.text && item.url, "draft-meta"],
        [
          item.file &&
            item.name +
              " · " +
              item.file.size.toLocaleString(language.value) +
              " B",
          "draft-meta",
        ],
      ];
      for (const [value, kind] of entries) {
        if (!value) continue;
        const line = document.createElement("p");
        if (kind) line.className = kind;
        line.textContent = value;
        preview.append(line);
      }
    }
  }
  primary.textContent = account ? t.save : t.signIn;
  cancel.textContent = t.cancel;
  primary.hidden = cancel.hidden = !draft;
  primary.disabled = cancel.disabled = status === "busy";
}

function finish(result) {
  clearTimeout(timer);
  forgetFlow();
  sessionStorage.removeItem(draftKey);
  if (handle) void discard(handle).catch(() => {});
  handle = draft = account = null;
  status = result;
  render();
}

cancel.onclick = () => finish("canceled");
primary.onclick = async () => {
  if (!draft || status === "busy") return;
  if (Date.now() >= draft.expires) return finish("expired");
  status = "busy";
  render();
  const current = handle;
  try {
    if (!account) {
      const url = await authorizationURL(config, current);
      if (handle === current) location.assign(url);
      return;
    }
    const confirmed = await claim(current, account.userId);
    if (handle !== current) return;
    if (confirmed) {
      await account.save(confirmed);
      if (handle === current) finish("done");
      return;
    }
    status = "different";
  } catch (error) {
    if (handle !== current) return;
    status =
      error instanceof RateLimitError
        ? "rateLimited"
        : account
          ? "retry"
          : "failed";
  }
  account = null;
  render();
};

// The browser may restore a prior review page from its back/forward cache.
window.addEventListener("pagehide", () => {
  account = draft = null;
  status = "busy";
  render();
});
window.addEventListener("pageshow", (event) => {
  if (event.persisted) location.reload();
});

async function start() {
  render();
  if (incoming === "invalid") {
    status = "invalid";
    return render();
  }
  if (!navigator.serviceWorker || !navigator.locks) {
    status = "instructions";
    return render();
  }
  config = await json("./config.json");
  await navigator.serviceWorker.register("./sw.js", {
    type: "module",
    scope: "/share/",
  });
  await navigator.serviceWorker.ready;
  // Only advertise the share target after a worker can intercept its POST.
  const manifest = document.createElement("link");
  manifest.rel = "manifest";
  manifest.href = "./manifest.webmanifest";
  document.head.append(manifest);
  await prune();
  if (!handle) {
    status = query.has("state") ? "expired" : "instructions";
    return render();
  }
  try {
    draft = await load(handle);
  } catch {
    return finish("expired");
  }
  timer = setTimeout(() => finish("expired"), draft.expires - Date.now());
  status = "note";
  if (query.has("state") || query.has("code") || query.has("error")) {
    try {
      const result = await signIn(config, handle, query);
      if (!draft) return;
      if (draft.owner && draft.owner !== result.userId) status = "different";
      else account = result;
    } catch (error) {
      if (!draft) return;
      status = error instanceof RateLimitError ? "rateLimited" : "failed";
    }
  }
  render();
}

await start().catch(() => {
  status = "failed";
  render();
});
