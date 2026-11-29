---
title: Use useTransition Over Manual Loading States
impact: LOW
impactDescription: reduces re-renders and improves code clarity
tags: rendering, transitions, useTransition, loading, state
---

## Use useTransition Over Manual Loading States

Use `useTransition` when the loading indicator should cover the transition, including any async actions that React groups with it.

**Incorrect (manual loading state):**

```tsx
type Result = Awaited<ReturnType<typeof fetchResults>>[number]

function SearchResults() {
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<Result[]>([])
  const [isLoading, setIsLoading] = useState(false)

  const handleSearch = async (value: string) => {
    setIsLoading(true)
    setQuery(value)
    const data = await fetchResults(value)
    setResults(data)
    setIsLoading(false)
  }

  return (
    <>
      <input onChange={(e) => handleSearch(e.target.value)} />
      {isLoading && <Spinner />}
      <ResultsList results={results} />
    </>
  )
}
```

**Correct (useTransition with built-in pending state):**

```tsx
import { useTransition, useState, useRef } from 'react'

type Result = Awaited<ReturnType<typeof fetchResults>>[number]

function SearchResults() {
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<Result[]>([])
  const [isPending, startTransition] = useTransition()
  const latestRequest = useRef(0)

  const handleSearch = (value: string) => {
    setQuery(value) // Update input immediately
    const requestId = ++latestRequest.current

    startTransition(async () => {
      let data
      try {
        data = await fetchResults(value)
      } catch (error) {
        // A newer search superseded this request: its failure is stale
        if (requestId !== latestRequest.current) return
        throw error
      }
      // React orders state updates, not async responses: ignore stale ones
      if (requestId !== latestRequest.current) return
      // Updates after an await need their own startTransition
      startTransition(() => setResults(data))
    })
  }

  return (
    <>
      <input value={query} onChange={(e) => handleSearch(e.target.value)} />
      {isPending && <Spinner />}
      <ResultsList results={results} />
    </>
  )
}
```

React currently batches overlapping transitions. The request ID guard runs after the fetch settles. If the newer search response arrives first, the earlier action can keep `isPending` true until its fetch settles. The spinner can stay visible, and React can defer rendering the newer results until both actions finish.

If the spinner should track only the latest request, track that request's loading state separately. Fetch outside the transition and use `startTransition` to render the latest results. Check the request ID before applying results, reporting errors, or clearing the loading state.

**Benefits:**

- **Automatic pending state**: React tracks the pending state of the grouped transitions
- **Error resilience**: Pending state correctly resets even if the transition throws
- **Better responsiveness**: Keeps the UI responsive during updates
- **Stale response guard**: The request id check keeps a slow earlier response from replacing newer results, and ignores the failure of a superseded request while the current request still rethrows to the error boundary

Reference: [useTransition](https://react.dev/reference/react/useTransition)
