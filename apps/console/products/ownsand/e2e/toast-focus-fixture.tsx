// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { createToaster, ToastRegion } from "delino-ui/toast";
import { createRoot } from "react-dom/client";

// Three persistent toasts with actions, tall enough that the stack does not fit
// a short viewport. The newest one is "Notice 3".
const toaster = createToaster();
const data = document.documentElement.dataset;
const expanded = new URLSearchParams(location.search).has("expanded");
let regionFocusCount = 0;

for (const n of [1, 2, 3]) {
  toaster(`Notice ${n}`, {
    description: "Line of local notice content. ".repeat(4),
    duration: Number.POSITIVE_INFINITY,
    action: {
      label: `Action ${n}`,
      dismiss: false,
      onAction: () => {
        data.actionRan = String(n);
      },
    },
  });
}

const root = document.getElementById("root");
if (!root) throw new Error("Missing #root element");
createRoot(root).render(
  <>
    <button type="button">Outside</button>
    {/* Makes the document scrollable, to catch a scrolled page. */}
    <div style={{ height: 1000 }} />
    <ToastRegion
      toaster={toaster}
      expanded={expanded}
      aria-label="Notifications"
      onFocus={() => {
        data.regionFocusCount = String(++regionFocusCount);
      }}
    />
  </>,
);
