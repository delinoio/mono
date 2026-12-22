---
"delino-ui": patch
---

Give each accordion trigger `aria-controls` for its panel in the server markup and the first hydration render, so assistive technology can follow the reference before and without client scripts. A trigger without a mounted panel still has no reference.
