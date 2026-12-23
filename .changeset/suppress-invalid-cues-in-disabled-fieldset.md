---
"delino-ui": patch
---

Remove `aria-invalid` and `data-invalid`, and with them the danger border, from a field that a native disabled `<fieldset>` disables, as the field already does for the `disabled` prop. The field keeps its description, and the supplied error and its cues return when the fieldset is enabled again.
