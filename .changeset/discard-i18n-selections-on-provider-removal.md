---
"delino-i18n": patch
---

Drop a pending language selection and its queued persistence write in the commit that removes its provider, not only after React runs the provider's passive cleanup. A load that resolves in between no longer changes the document language, the saved preference or the persistence callback of a replacement provider. A provider that a Suspense boundary only hides keeps its pending selection.
