---
title: Defer Non-Critical Third-Party Libraries
impact: MEDIUM
impactDescription: smaller initial bundle; client-only chunk, not deferred until hydration ends
tags: bundle, third-party, analytics, defer
---

## Defer Non-Critical Third-Party Libraries

Analytics, logging, and error tracking don't block user interaction, so split their code out of the initial bundle. Code splitting with `ssr: false` skips server prerendering of the component and moves its code into a separate client chunk. It does not wait for hydration to finish: the browser can start importing the chunk on the first client render attempt, including while hydration is in progress, so the chunk can still compete with hydration work.

**Incorrect (blocks initial bundle):**

```tsx
import { Analytics } from '@vercel/analytics/react'

export default function RootLayout({ children }) {
  return (
    <html>
      <body>
        {children}
        <Analytics />
      </body>
    </html>
  )
}
```

**Correct (code-split, client-only rendering):**

`ssr: false` is not allowed with `next/dynamic` in Server Components, so keep the dynamic import in a Client Component and render it from the Server Component layout.

```tsx
// app/analytics.tsx
'use client'

import dynamic from 'next/dynamic'

const Analytics = dynamic(
  () => import('@vercel/analytics/react').then(m => m.Analytics),
  { ssr: false }
)

export function DeferredAnalytics() {
  return <Analytics />
}
```

```tsx
// app/layout.tsx (Server Component)
import { DeferredAnalytics } from './analytics'

export default function RootLayout({ children }) {
  return (
    <html>
      <body>
        {children}
        <DeferredAnalytics />
      </body>
    </html>
  )
}
```
