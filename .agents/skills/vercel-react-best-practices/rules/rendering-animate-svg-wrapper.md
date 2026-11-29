---
title: Profile SVG Spinner Animation
impact: LOW
impactDescription: helps identify avoidable paints
tags: rendering, svg, css, animation, performance
---

## Profile SVG Spinner Animation

Browsers can run eligible CSS transform animations on the compositor, including animations on an outer `<svg>`. Hardware acceleration depends on the browser, the animated property, and the element and its rendering context.

**CSS rotation on the outer SVG**

```tsx
function LoadingSpinner() {
  return (
    <svg 
      className="animate-spin"
      width="24" 
      height="24" 
      viewBox="0 0 24 24"
    >
      <circle
        cx="12"
        cy="12"
        r="10"
        stroke="currentColor"
        strokeWidth="2"
        fill="none"
        strokeDasharray="47 16"
      />
    </svg>
  )
}
```

**CSS rotation on an HTML wrapper**

```tsx
function LoadingSpinner() {
  return (
    <div className="inline-flex animate-spin">
      <svg 
        width="24" 
        height="24" 
        viewBox="0 0 24 24"
      >
        <circle
          cx="12"
          cy="12"
          r="10"
          stroke="currentColor"
          strokeWidth="2"
          fill="none"
          strokeDasharray="47 16"
        />
      </svg>
    </div>
  )
}
```

If a spinner stutters or the browser profile shows repeated paints during a transform-only spin, try animating an HTML wrapper. Compare both versions in the affected browser under the same conditions. Check for repeated paints and compare frame times before choosing the wrapper.

[Chrome for Developers: Hardware-accelerated SVG animations](https://developer.chrome.com/blog/hardware-accelerated-animations#hardware_accelerated_svg_animations)
