---
title: Cross-Request LRU Caching
impact: HIGH
impactDescription: caches across requests
tags: server, cache, lru, cross-request
---

## Cross-Request LRU Caching

`React.cache()` only works within one request. For data shared across sequential requests (user clicks button A then button B), use an LRU cache.

**Implementation:**

```typescript
import { LRUCache } from 'lru-cache'

type User = { id: string; name: string }

const cache = new LRUCache<string, User>({
  max: 1000,
  ttl: 5 * 60 * 1000  // 5 minutes
})

export async function getUser(id: string): Promise<User | null> {
  const cached = cache.get(id)
  if (cached !== undefined) return cached

  const user = await db.user.findUnique({ where: { id } })
  if (user !== null) cache.set(id, user)
  return user
}
```

The cache stores only found users. For a found user, the first lookup queries the database. Later lookups for the same ID on the same instance use the cached user until the entry expires or is evicted. For an absent user, the database returns `null`. Each lookup for that ID queries the database again while the user is absent.

Use when sequential user actions hit multiple endpoints needing the same data within seconds.

**With Vercel's [Fluid Compute](https://vercel.com/docs/fluid-compute):** LRU caching is especially effective because multiple concurrent requests can share the same function instance and cache. This means the cache persists across requests without needing external storage like Redis.

**In traditional serverless:** Each invocation runs in isolation, so consider Redis for cross-process caching.

Reference: [https://github.com/isaacs/node-lru-cache](https://github.com/isaacs/node-lru-cache)
