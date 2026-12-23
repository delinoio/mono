---
"delino-ui": patch
---

Give each tab `aria-controls` for its panel in the server markup and the first hydration render when the panel is in the page and `Tabs` finds the `TabsPanel` in its own children, so assistive technology can follow the reference before and without client scripts. A tab without a mounted panel still has no reference.
