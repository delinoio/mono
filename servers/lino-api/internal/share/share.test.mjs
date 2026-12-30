// SPDX-License-Identifier: FSL-1.1-ALv2
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { authorizationURL, signIn } from "./assets/auth.js";
import {
  capture,
  claim,
  discard,
  load,
  originals,
  prune,
} from "./assets/drafts.js";

const origin = "https://lino.api.delino.io";
const config = { appId: "phone", logtoEndpoint: "https://login.example.com" };
const asset = async (name) =>
  JSON.parse(
    await readFile(new URL("./assets/" + name, import.meta.url), "utf8"),
  );

function installBrowser(t, browser = {}) {
  const entries = new Map();
  const tab = new Map();
  const cache = {
    keys: () => entries.keys(),
    delete: (key) => entries.delete(key),
    put: (key, value) => entries.set(key, value),
    match: (key) => entries.get(key)?.clone(),
  };
  for (const [name, value] of Object.entries({
    location: { origin },
    ...browser,
    caches: { open: () => cache },
    sessionStorage: {
      getItem: (key) => tab.get(key) ?? null,
      setItem: (key, value) => tab.set(key, value),
      removeItem: (key) => tab.delete(key),
    },
  })) {
    const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, configurable: true });
    t.after(() => {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    });
  }
  return { entries, tab };
}

function form() {
  const data = new FormData();
  data.append("text", "https://example.org/secret");
  data.append("title", "<script>not a command</script>");
  data.append(
    "files",
    new File(["first attachment"], "one.txt", { type: "text/plain" }),
  );
  data.append(
    "files",
    new File([new Uint8Array(30000).fill(255), "tail"], "two.bin"),
  );
  return data;
}

test("the installable manifest submits multipart data to the scoped worker and has complete translations", async () => {
  const { scope, share_target: target } = await asset("manifest.webmanifest");
  assert.equal(scope, "/share/");
  assert.equal(target.action, scope + "receive");
  assert.equal(target.method, "POST");
  assert.equal(target.enctype, "multipart/form-data");
  assert.equal(target.params.files[0].name, "files");
  const { locales, messages } = await asset("messages.json");
  assert.equal(locales.length, 8);
  for (const { lang } of locales)
    assert.deepEqual(
      Object.keys(messages[lang]).sort(),
      Object.keys(messages.en).sort(),
    );
});

test("text and URLs are preserved as inert originals, oversized and malformed shares are rejected", () => {
  const data = new FormData();
  assert.throws(() => originals(data));
  data.set("text", "  hello  ");
  assert.equal(originals(data)[0].text, "  hello  ");
  for (const url of [
    "file:///etc",
    "javascript:alert(0)",
    "https://user@example.com/",
  ]) {
    data.set("url", url);
    assert.throws(() => originals(data));
  }
  data.delete("url");
  data.set("text", "안".repeat(11000));
  assert.throws(() => originals(data));
  data.delete("text");
  data.set("files", new File(["hello"], "../escape"));
  assert.throws(() => originals(data));
  data.set(
    "files",
    new File([new Uint8Array(16 * 1024 * 1024 + 1)], "too-large"),
  );
  assert.throws(() => originals(data));
  const big = new File([new Uint8Array(12 * 1024 * 1024)], "big");
  data.set("files", big);
  data.append("files", big);
  data.append("files", big);
  assert.throws(() => originals(data));
  data.delete("files");
  for (let i = 0; i < 25; i++) data.append("files", new File([], "ok"));
  assert.throws(() => originals(data));
});

test("share POST is handled locally with a fragment redirect, other requests pass through", async (t) => {
  installBrowser(t);
  const events = {};
  globalThis.self = {
    addEventListener: (name, listener) => {
      events[name] = listener;
    },
  };
  t.after(() => {
    delete globalThis.self;
  });
  await import("./assets/sw.js");
  const body = new Response(form());
  const request = {
    url: origin + "/share/receive",
    method: "POST",
    mode: "navigate",
    headers: body.headers,
    body: body.body,
  };
  let response;
  const respondWith = (value) => {
    response = value;
  };
  events.fetch({
    request: { ...request, url: origin + "/other" },
    respondWith,
  });
  assert.equal(response, undefined);
  events.fetch({ request, respondWith });
  const redirect = await response;
  assert.equal(redirect.status, 303);
  const url = new URL(redirect.headers.get("Location"));
  assert.equal(url.origin + url.pathname, origin + "/share/");
  assert.equal(url.search, "");
  assert.doesNotMatch(url.hash, /secret/);
  const draft = await load(url.hash.slice(1));
  assert.equal(draft.items[0].url, draft.items[0].text);
  events.fetch({ request: { ...request, mode: "cors" }, respondWith });
  assert.equal(
    (await response).headers.get("Location"),
    origin + "/share/#invalid",
  );
});

test("cache entries hide the payload and key, authenticate bytes and expire", async (t) => {
  const { entries } = installBrowser(t);
  const handle = await capture(form());
  const [[path, response]] = entries;
  assert(!path.includes(handle.split(".")[1]));
  const ciphertext = new Uint8Array(await response.arrayBuffer());
  assert.doesNotMatch(
    new TextDecoder().decode(ciphertext),
    /secret|first attachment|one.txt/,
  );
  ciphertext[17] ^= 255;
  entries.set(path, new Response(ciphertext));
  await assert.rejects(load(handle));
  await discard(handle);
  assert.equal(entries.size, 0);
  const fresh = await capture(form());
  const { expires } = await load(fresh);
  t.mock.method(Date, "now", () => expires);
  await assert.rejects(load(fresh));
  await prune();
  assert.equal(entries.size, 0);
});

test("PKCE state is one-time and bound to the tenant, tab, draft and time", async (t) => {
  installBrowser(t);
  const send = t.mock.method(globalThis, "fetch", () =>
    assert.fail("no exchange expected"),
  );
  const handle = await capture(form());
  for (const mismatch of ["state", "tenant", "draft", "expired"]) {
    const url = await authorizationURL(config, handle);
    const query = new URLSearchParams({
      code: "code",
      state: url.searchParams.get("state"),
    });
    const options = { ...config };
    if (mismatch === "state") query.set("state", "wrong");
    if (mismatch === "tenant")
      options.logtoEndpoint = "https://different.example.com";
    if (mismatch === "expired") {
      const now = Date.now();
      t.mock.method(Date, "now", () => now + 610000);
    }
    await assert.rejects(
      signIn(options, mismatch === "draft" ? "other" : handle, query),
    );
    await assert.rejects(signIn(config, handle, query));
  }
  assert.equal(send.mock.callCount(), 0);
});

test("user approval binds the account and retries use stable IDs and exact attachment bytes", async (t) => {
  const { tab } = installBrowser(t);
  const handle = await capture(form());
  const login = await authorizationURL(config, handle);
  assert.equal(
    login.origin + login.pathname,
    config.logtoEndpoint + "/oidc/auth",
  );
  assert.equal(login.searchParams.get("scope"), "openid lino:share");
  assert.equal(login.searchParams.get("resource"), origin);
  assert.equal(login.searchParams.get("redirect_uri"), origin + "/share/");
  assert.equal(login.searchParams.get("code_challenge_method"), "S256");
  const posts = [];
  t.mock.method(globalThis, "fetch", async (url, options) => {
    assert.equal(options.credentials, "omit");
    assert.equal(options.redirect, "error");
    if (String(url) === config.logtoEndpoint + "/oidc/token") {
      const challenge = await crypto.subtle.digest(
        "SHA-256",
        new TextEncoder().encode(options.body.get("code_verifier")),
      );
      assert.equal(
        login.searchParams.get("code_challenge"),
        Buffer.from(challenge).toString("base64url"),
      );
      return Response.json({ access_token: "temporary" });
    }
    assert.equal(options.headers.Authorization, "Bearer temporary");
    assert.equal(options.headers["Connect-Protocol-Version"], "1");
    if (url === "/delino.lino.v1.LinoService/GetHome")
      return Response.json({ userId: "alice" });
    assert.equal(url, "/delino.lino.v1.LinoService/SaveMemory");
    posts.push(JSON.parse(options.body));
    if (posts.length === 2) return new Response(null, { status: 503 });
    return Response.json({ memory: { memoryId: "saved" } });
  });
  const session = await signIn(
    config,
    handle,
    new URLSearchParams({
      state: login.searchParams.get("state"),
      code: "code",
    }),
  );
  assert.equal(tab.size, 0);
  assert.equal(session.userId, "alice");
  assert.equal(posts.length, 0);
  await assert.rejects(session.save(await load(handle)));
  const first = await claim(handle, "alice");
  await assert.rejects(session.save(first));
  assert.equal(await claim(handle, "bob"), null);
  await session.save(await claim(handle, "alice"));
  assert.deepEqual(posts.slice(0, 2), posts.slice(2));
  assert.match(
    posts[0].requestId,
    /^[\da-f]{8}-[\da-f]{4}-7[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/,
  );
  assert.notEqual(posts[0].requestId, posts[1].requestId);
  assert.equal(posts[0].title, form().get("title"));
  assert.equal(posts[0].url, form().get("text"));
  assert.equal(posts[0].mimeType, "text/plain");
  assert.equal(
    posts[1].content,
    Buffer.from(await form().getAll("files")[1].arrayBuffer()).toString(
      "base64",
    ),
  );
});

test("the phone page keeps its draft through sign-in and save failures and retries with the same IDs", async (t) => {
  const preview = [];
  const schedule = setTimeout;
  t.mock.method(globalThis, "setTimeout", (...args) =>
    schedule(...args).unref(),
  );
  const fields = {
    language: { add() {}, setAttribute() {} },
    primary: {},
    cancel: {},
    account: {},
    heading: {},
    message: {},
    draft: {
      replaceChildren: () => (preview.length = 0),
      append: (line) => preview.push(line.textContent),
    },
  };
  const history = [];
  const { tab } = installBrowser(t, {
    history: { replaceState: (_state, _title, path) => history.push(path) },
    navigator: {
      languages: ["en"],
      locks: navigator.locks,
      serviceWorker: { register: async () => {}, ready: Promise.resolve() },
    },
    localStorage: { getItem: () => null },
    Option: class {},
    document: {
      documentElement: {},
      getElementById: (id) => fields[id],
      createElement: () => ({}),
      head: { append() {} },
    },
    window: new EventTarget(),
  });
  const catalog = await asset("messages.json");
  const tEn = catalog.messages.en;
  const saved = [];
  const rateLimit = { type: "delino.lino.v1.RateLimitDetail", value: "" };
  const rejected = (details = []) =>
    Response.json({ code: "resource_exhausted", details }, { status: 429 });
  let signInFailure = rejected([rateLimit]);
  let saveFailure = rejected([rateLimit]);
  let nextLogin;
  location.assign = (url) => (nextLogin = url);
  t.mock.method(globalThis, "fetch", async (url, options) => {
    if (url === "./config.json") return Response.json(config);
    if (url === "./messages.json") return Response.json(catalog);
    if (String(url) === config.logtoEndpoint + "/oidc/token")
      return Response.json({ access_token: "temporary" });
    if (url === "/delino.lino.v1.LinoService/GetHome")
      return signInFailure ?? Response.json({ userId: "alice" });
    assert.equal(url, "/delino.lino.v1.LinoService/SaveMemory");
    saved.push(JSON.parse(options.body));
    if (saved.length % 2 === 0 && saveFailure) return saveFailure;
    return Response.json({ memory: { memoryId: "saved" } });
  });
  const first = await capture(form());
  location.hash = "#" + first;
  location.search = "";
  await import("./assets/share.js?discard");
  assert.equal(fields.primary.textContent, tEn.signIn);
  assert.equal(preview[0], form().get("title"));
  fields.cancel.onclick();
  assert.equal(preview.length, 0);
  assert.equal(tab.size, 0);
  assert.equal(fields.heading.textContent, tEn.canceled);
  const second = await capture(form());
  tab.set("lino.share.draft", second);
  nextLogin = await authorizationURL(config, second);
  location.hash = "";
  const callback = (attempt) => {
    location.search = "?code=code&state=" + nextLogin.searchParams.get("state");
    return import(`./assets/share.js?callback=${attempt}`);
  };
  for (const [attempt, response, message] of [
    ["typed-sign-in", signInFailure, tEn.rateLimited],
    ["generic-sign-in", rejected(), tEn.failed],
  ]) {
    signInFailure = response;
    await callback(attempt);
    assert.equal(fields.message.textContent, message);
    assert.equal(fields.primary.textContent, tEn.signIn);
    assert.equal(preview[0], form().get("title"));
    assert.equal(tab.get("lino.share.draft"), second);
    assert.equal(saved.length, 0);
    await fields.primary.onclick();
  }
  signInFailure = undefined;
  await callback("first-save");
  assert.equal(fields.account.textContent, tEn.account + "\nalice");
  assert.equal(fields.primary.textContent, tEn.save);
  assert.equal(saved.length, 0);
  for (const [attempt, response, message, writes] of [
    ["typed-save", saveFailure, tEn.rateLimited, 2],
    ["generic-save", rejected(), tEn.retry, 4],
  ]) {
    saveFailure = response;
    await fields.primary.onclick();
    assert.equal(fields.message.textContent, message);
    assert.equal(fields.primary.textContent, tEn.signIn);
    assert.equal(preview[0], form().get("title"));
    assert.equal(tab.get("lino.share.draft"), second);
    assert.equal(saved.length, writes);
    await fields.primary.onclick();
    await callback(attempt);
  }
  saveFailure = undefined;
  await fields.primary.onclick();
  assert.equal(saved.length, 6);
  assert.deepEqual(saved.slice(0, 2), saved.slice(2, 4));
  assert.deepEqual(saved.slice(0, 2), saved.slice(4));
  assert.equal(fields.heading.textContent, tEn.done);
  assert.equal(tab.size, 0);
  assert.equal(preview.length, 0);
  assert.deepEqual(history, Array(6).fill("/share/"));
});

test("the redesigned share shell updates status attributes and item classes", async (t) => {
  const html = await readFile(
    new URL("./assets/index.html", import.meta.url),
    "utf8",
  );
  assert.match(html, /viewport-fit=cover/);
  assert.match(html, /id="shell"/);
  assert.match(html, /class="actions"/);

  const schedule = setTimeout;
  t.mock.method(globalThis, "setTimeout", (...args) =>
    schedule(...args).unref(),
  );
  const appended = [];
  const fields = {
    shell: { dataset: {} },
    language: { add() {}, setAttribute() {} },
    primary: {},
    cancel: {},
    account: {},
    heading: {},
    message: {},
    draft: {
      replaceChildren: () => (appended.length = 0),
      append: (el) => appended.push(el),
    },
  };
  installBrowser(t, {
    history: { replaceState() {} },
    navigator: {
      languages: ["en"],
      locks: navigator.locks,
      serviceWorker: { register: async () => {}, ready: Promise.resolve() },
    },
    localStorage: { getItem: () => null },
    Option: class {},
    document: {
      documentElement: {},
      getElementById: (id) => fields[id],
      createElement: () => ({}),
      head: { append() {} },
    },
    window: new EventTarget(),
  });
  const catalog = await asset("messages.json");
  t.mock.method(globalThis, "fetch", async (url) => {
    if (url === "./config.json") return Response.json(config);
    if (url === "./messages.json") return Response.json(catalog);
    return new Response(null, { status: 404 });
  });
  const handle = await capture(form());
  location.hash = "#" + handle;
  location.search = "";
  await import("./assets/share.js?styled");
  assert.equal(fields.shell.dataset.status, "note");
  assert.equal(appended[0].className, "draft-title");
  assert.equal(appended.at(-1).className, "draft-meta");
  fields.cancel.onclick();
  assert.equal(fields.shell.dataset.status, "canceled");
});

test("the share page restores and updates one language selection record", async (t) => {
  const key = "delino.language.selection";
  const generation = Number.MAX_SAFE_INTEGER - 1;
  const storage = new Map([[key, JSON.stringify({ lang: "ko", generation })]]);
  const language = { add() {}, setAttribute() {} };
  installBrowser(t, {
    location: { origin, hash: "", search: "" },
    history: { replaceState() {} },
    navigator: { languages: ["fr"] },
    localStorage: {
      getItem: (name) => storage.get(name) ?? null,
      setItem: (name, value) => storage.set(name, value),
    },
    Option: class {},
    document: {
      documentElement: {},
      getElementById: (id) =>
        id === "language" ? language : { replaceChildren() {} },
    },
    window: new EventTarget(),
  });
  const catalog = await asset("messages.json");
  t.mock.method(globalThis, "fetch", async () => Response.json(catalog));

  await import("./assets/share.js?language");
  assert.equal(document.documentElement.lang, "ko");
  language.value = "ja";
  language.onchange();
  assert.equal(document.documentElement.lang, "ja");
  assert.equal(storage.size, 1);
  assert.deepEqual(JSON.parse(storage.get(key)), {
    lang: "ja",
    generation: generation + 1,
  });

  storage.set(key, "not json");
  await import("./assets/share.js?invalid-language");
  assert.equal(document.documentElement.lang, "fr");
  t.mock.method(localStorage, "setItem", () => {
    throw new Error("quota");
  });
  language.value = "ko";
  language.onchange();
  assert.equal(document.documentElement.lang, "ko");
});
