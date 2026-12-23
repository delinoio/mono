// SPDX-License-Identifier: Apache-2.0
import "delino-ui/styles.css";
import "../src/index.css";
import { toast, ToastRegion } from "delino-ui/toast";
import { createRoot } from "react-dom/client";

// Persistent toasts with an action and a description that is taller than a
// short viewport. `?count=2&expanded` shows an expanded stack of two, and
// `sentences` sets the description length.
const params = new URLSearchParams(window.location.search);
const count = Number(params.get("count") ?? "1");
const sentences = Number(params.get("sentences") ?? "36");

function show(index: number, length: number) {
  toast({
    id: `notice-${index}`,
    description: Array.from(
      { length },
      () => "Line of local notice content.",
    ).join(" "),
    action: { label: "Retry", dismiss: false },
    duration: Number.POSITIVE_INFINITY,
  });
}

createRoot(document.getElementById("root")!).render(
  <ToastRegion expanded={params.has("expanded")} />,
);
for (let index = 0; index < count; index++) show(index, sentences);

window.addEventListener("shorten-toast-fixture", () => show(0, 3));
