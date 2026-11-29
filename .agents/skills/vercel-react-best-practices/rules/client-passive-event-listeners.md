---
title: Use Passive Event Listeners for Scrolling Performance
impact: MEDIUM
impactDescription: eliminates scroll delay caused by event listeners
tags: client, event-listeners, scrolling, performance, touch, wheel
---

## Use Passive Event Listeners for Scrolling Performance

Use `{ passive: true }` for touch and wheel listeners that only observe input. A non-passive listener can call `preventDefault()` on a cancelable event, so the browser may wait for the listener before scrolling. A passive listener lets the browser scroll without waiting for that decision.

In both examples, `scrollRef` is attached to an ordinary scrollable `<div>` that stays mounted for the effect's lifetime. On that element, `touchstart` and `wheel` listeners are non-passive when you omit the option.

**Non-passive by default:**

```typescript
useEffect(() => {
  const scrollElement = scrollRef.current
  if (!scrollElement) return

  const handleTouch = (e: TouchEvent) => console.log(e.touches[0].clientX)
  const handleWheel = (e: WheelEvent) => console.log(e.deltaY)

  scrollElement.addEventListener('touchstart', handleTouch)
  scrollElement.addEventListener('wheel', handleWheel)

  return () => {
    scrollElement.removeEventListener('touchstart', handleTouch)
    scrollElement.removeEventListener('wheel', handleWheel)
  }
}, [])
```

**Passive for listeners that only observe input:**

```typescript
useEffect(() => {
  const scrollElement = scrollRef.current
  if (!scrollElement) return

  const handleTouch = (e: TouchEvent) => console.log(e.touches[0].clientX)
  const handleWheel = (e: WheelEvent) => console.log(e.deltaY)

  scrollElement.addEventListener('touchstart', handleTouch, { passive: true })
  scrollElement.addEventListener('wheel', handleWheel, { passive: true })

  return () => {
    scrollElement.removeEventListener('touchstart', handleTouch)
    scrollElement.removeEventListener('wheel', handleWheel)
  }
}, [])
```

The DOM Standard defaults `touchstart`, `touchmove`, `wheel`, and `mousewheel` listeners to passive on `window`, `document`, the document element, and the body. Use `{ passive: false }` when a listener must call `preventDefault()` to cancel the default action, for example in a custom swipe or zoom control. [DOM Standard](https://dom.spec.whatwg.org/#default-passive-value)
