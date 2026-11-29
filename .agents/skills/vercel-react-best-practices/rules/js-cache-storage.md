---
title: Cache Storage API Calls
impact: LOW-MEDIUM
impactDescription: reduces expensive I/O
tags: javascript, localStorage, storage, caching, performance
---

## Cache Storage API Calls

`localStorage`, `sessionStorage`, and `document.cookie` are synchronous and expensive. Cache reads in memory.

**Incorrect (reads storage on every call):**

```typescript
function getTheme() {
  return localStorage.getItem('theme') ?? 'light'
}
// Called 10 times = 10 storage reads
```

**Correct (Map cache):**

```typescript
const storageCache = new Map<string, string | null>()

function getLocalStorage(key: string) {
  if (!storageCache.has(key)) {
    storageCache.set(key, localStorage.getItem(key))
  }
  return storageCache.get(key)
}

function setLocalStorage(key: string, value: string) {
  localStorage.setItem(key, value)
  storageCache.set(key, value)  // keep cache in sync
}
```

Use a Map (not a hook) so it works everywhere: utilities, event handlers, not just React components.

**Cookie caching:**

```typescript
let cookieCache: Map<string, string> | null = null

function parseCookies(cookieString: string) {
  const cookies = new Map<string, string>()
  if (cookieString === '') return cookies
  for (const pair of cookieString.split('; ')) {
    // Split at the first '=' only: a value may contain '=' (for example base64 padding)
    const separator = pair.indexOf('=')
    if (separator === -1) cookies.set('', pair)  // a cookie sent without a name
    else cookies.set(pair.slice(0, separator), pair.slice(separator + 1))
  }
  return cookies
}

function getCookie(name: string) {
  cookieCache ??= parseCookies(document.cookie)
  return cookieCache.get(name)
}

// Call after your own code writes document.cookie, so the next read sees the change
export function invalidateCookieCache() {
  cookieCache = null
}
```

Values stay raw: the cache does not decode them.

**Important (invalidate on external changes):**

The `storage` event can invalidate `localStorage` entries after another tab changes them. Cookie changes do not fire a `storage` event. Another tab or a server response can change a script-visible cookie while the page stays visible. The cache can return the old value until the next invalidation.

Where the browser exposes the Cookie Store API in a secure context, listen for `cookieStore`'s `change` event. It reports changes to cookies visible to the document through the event's `changed` and `deleted` lists. Delivery is asynchronous, so a read before the listener runs can still return the cached value. Keep invalidating after local writes and when the page becomes visible as fallbacks for browsers without Cookie Store support.

When a call needs the current value, invalidate immediately before calling `getCookie`, or read `document.cookie` directly. Use a fresh read even on a visible page if the call cannot wait for an invalidation signal.

```typescript
window.addEventListener('storage', (e) => {
  if (e.storageArea !== localStorage) return
  // key is null when clear() ran in another tab; '' is a valid key
  if (e.key === null) storageCache.clear()
  else storageCache.delete(e.key)
})

window.cookieStore?.addEventListener('change', invalidateCookieCache)

document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible') {
    storageCache.clear()
    invalidateCookieCache()  // the next getCookie() call parses document.cookie again
  }
})
```
