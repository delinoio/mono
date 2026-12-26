// SPDX-License-Identifier: FSL-1.1-ALv2
const encoder = new TextEncoder();
const mib = 1024 * 1024;
const ttl = 15 * 60 * 1000;
const cacheName = "lino-share-v1";

function check(value) {
  if (!value) throw new Error("Invalid share");
}

function field(text, limit) {
  check(
    typeof text === "string" &&
      !text.includes("\0") &&
      encoder.encode(text).length <= limit,
  );
  return text;
}

function requestId() {
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  let time = Date.now();
  for (let i = 5; i >= 0; i--) {
    bytes[i] = time % 256;
    time = Math.floor(time / 256);
  }
  bytes[6] = (bytes[6] & 15) | 112;
  bytes[8] = (bytes[8] & 63) | 128;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
    "",
  );
  return [
    hex.slice(0, 8),
    hex.slice(8, 12),
    hex.slice(12, 16),
    hex.slice(16, 20),
    hex.slice(20),
  ].join("-");
}

function isLink(value) {
  if (
    !/^https?:\/\/[^/\s]/i.test(value) ||
    /[\s\\]/.test(value) ||
    value.split("/")[2].includes("@")
  )
    return false;
  try {
    const url = new URL(value);
    return Boolean(url.hostname && !url.username && !url.password);
  } catch {
    return false;
  }
}

export function originals(form) {
  const text = field(form.get("text") ?? "", 32768);
  const title = field(form.get("title") ?? "", 512);
  let url = field(form.get("url") ?? "", 4096);
  check(!url || isLink(url));
  // Android senders often put a link in EXTRA_TEXT alone. Preserve that text too.
  if (!url && isLink(text.trim()) && encoder.encode(text.trim()).length <= 4096)
    url = text.trim();
  const files = form.getAll("files");
  check(files.length <= 24);
  let total = 0;
  const items = files.map((file) => {
    check(file instanceof File && file.size <= 16 * mib);
    total += file.size;
    check(total <= 32 * mib);
    const name = field(file.name, 512);
    check(
      name.trim() &&
        !/[/\\\p{Cc}]/u.test(name) &&
        name !== "." &&
        name !== "..",
    );
    const mimeType = field(file.type.split(";")[0].trim(), 255);
    check(
      !mimeType || /^[\w!#$%&'*+.^`|~-]+\/[\w!#$%&'*+.^`|~-]+$/.test(mimeType),
    );
    return { requestId: requestId(), name, mimeType, file };
  });
  if (!items.length) {
    check(text.trim() || url);
    items.push({ requestId: requestId() });
  }
  Object.assign(items[0], { text, title, url });
  return items;
}

export function base64url(bytes) {
  return btoa(String.fromCharCode(...bytes))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}

async function storage(handle) {
  check(
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.[\w-]{43}$/i.test(
      handle,
    ),
  );
  const [id, secret] = handle.split(".");
  const raw = Uint8Array.from(
    atob(secret.replaceAll("-", "+").replaceAll("_", "/") + "="),
    (value) => value.charCodeAt(0),
  );
  const key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, [
    "encrypt",
    "decrypt",
  ]);
  const cache = await caches.open(cacheName);
  const path = location.origin + "/share/drafts/" + id;
  return { cache, key, path };
}

async function persist(handle, draft) {
  const { cache, key, path } = await storage(handle);
  const iv = crypto.getRandomValues(new Uint8Array(12));
  // Keep file bytes binary on disk. Only encode each file when submitting it.
  const metadata = encoder.encode(
    JSON.stringify({
      ...draft,
      items: draft.items.map(({ file, ...item }) => ({
        ...item,
        size: file?.size,
      })),
    }),
  );
  const length = new DataView(new ArrayBuffer(4));
  length.setUint32(0, metadata.length);
  const data = new Blob([
    length,
    metadata,
    ...draft.items.flatMap((item) => (item.file ? [item.file] : [])),
  ]);
  const ciphertext = await crypto.subtle.encrypt(
    { name: "AES-GCM", iv, additionalData: encoder.encode(path) },
    key,
    await data.arrayBuffer(),
  );
  await cache.put(
    path,
    new Response(new Blob([iv, ciphertext]), {
      headers: { "X-Expires": String(draft.expires) },
    }),
  );
}

export async function capture(form) {
  const items = originals(form);
  const handle =
    crypto.randomUUID() +
    "." +
    base64url(crypto.getRandomValues(new Uint8Array(32)));
  await persist(handle, { items, expires: Date.now() + ttl });
  return handle;
}

export async function load(handle) {
  const { cache, key, path } = await storage(handle);
  const entry = await cache.match(path);
  check(entry);
  const bytes = new Uint8Array(await entry.arrayBuffer());
  const data = await crypto.subtle.decrypt(
    {
      name: "AES-GCM",
      iv: bytes.subarray(0, 12),
      additionalData: encoder.encode(path),
    },
    key,
    bytes.subarray(12),
  );
  let offset = 4 + new DataView(data).getUint32(0);
  const draft = JSON.parse(new TextDecoder().decode(data.slice(4, offset)));
  check(draft.expires > Date.now());
  for (const item of draft.items) {
    if (item.size !== undefined) {
      item.file = new Blob([new Uint8Array(data, offset, item.size)]);
      offset += item.size;
      delete item.size;
    }
  }
  return draft;
}

export async function claim(handle, userId) {
  return navigator.locks.request(
    "lino-share-" + handle.split(".")[0],
    async () => {
      const draft = await load(handle);
      if (draft.owner && draft.owner !== userId) return null;
      if (!draft.owner) {
        draft.owner = userId;
        await persist(handle, draft);
      }
      return draft;
    },
  );
}

export async function discard(handle) {
  const { cache, path } = await storage(handle);
  await cache.delete(path);
}

export async function prune() {
  const cache = await caches.open(cacheName);
  for (const key of await cache.keys()) {
    const entry = await cache.match(key);
    if (!(Number(entry?.headers.get("X-Expires")) > Date.now()))
      await cache.delete(key);
  }
}
