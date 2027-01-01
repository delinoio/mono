---
"@apps/accounts": patch
---

Keep Start subscription and Continue checkout disabled while the browser loads the checkout page, so a repeated activation cannot start a second checkout request. Restore the action when the page returns, when the browser cancels the navigation, or when the launch fails.
