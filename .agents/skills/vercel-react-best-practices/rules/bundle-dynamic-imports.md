---
title: Dynamic Imports for Heavy Components
impact: CRITICAL
impactDescription: directly affects TTI and LCP
tags: bundle, dynamic-import, code-splitting, next-dynamic
---

## Dynamic Imports for Heavy Components

Use `next/dynamic` to lazy-load large components not needed on initial render.

`next/dynamic` splits the component into its own chunk, which keeps it out of the main bundle. The chunk still loads on the first client render of the component. When the component is rendered unconditionally, as in the first example below, the browser fetches the chunk right after the page loads. To load the chunk only when a user needs it, also render the component conditionally, as in the second example below.

In the App Router, `next/dynamic` with `ssr: false` must be in the client module graph. Add `'use client'` before the imports so a Server Component can import this module directly.

**Incorrect (Monaco bundles with main chunk ~300KB):**

```tsx
import { MonacoEditor } from './monaco-editor'

function CodePanel({ code }: { code: string }) {
  return <MonacoEditor value={code} />
}
```

**Correct (Monaco is split into its own chunk, which loads after the page loads):**

```tsx
'use client'

import dynamic from 'next/dynamic'

const MonacoEditor = dynamic(
  () => import('./monaco-editor').then(m => m.MonacoEditor),
  { ssr: false }
)

function CodePanel({ code }: { code: string }) {
  return <MonacoEditor value={code} />
}
```

**Correct (Monaco chunk loads only when the user starts editing):**

```tsx
'use client'

import { useState } from 'react'
import dynamic from 'next/dynamic'

const MonacoEditor = dynamic(
  () => import('./monaco-editor').then(m => m.MonacoEditor),
  { ssr: false }
)

function CodePanel({ code }: { code: string }) {
  const [isEditing, setIsEditing] = useState(false)

  return isEditing ? (
    <MonacoEditor value={code} />
  ) : (
    <button onClick={() => setIsEditing(true)}>Edit code</button>
  )
}
```

`ssr: false` skips server rendering for the component. It does not delay loading the chunk.
