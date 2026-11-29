---
title: Use Activity Component for Show/Hide
impact: MEDIUM
impactDescription: preserves state/DOM
tags: rendering, activity, visibility, state-preservation
---

## Use Activity Component for Show/Hide

Use React's `<Activity>` to preserve state/DOM for expensive components that frequently toggle visibility.

**Usage:**

```tsx
import { Activity } from 'react'

function Dropdown({ isOpen }: Props) {
  return (
    <Activity mode={isOpen ? 'visible' : 'hidden'}>
      <ExpensiveMenu />
    </Activity>
  )
}
```

When the menu is hidden, React preserves its state and cleans up its Effects.
If the menu receives new props while hidden, React can still render it at a lower priority than visible content.
When the menu becomes visible again, React sets up its Effects again.

See the [React Activity reference](https://react.dev/reference/react/Activity).
