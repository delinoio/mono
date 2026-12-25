// SPDX-License-Identifier: Apache-2.0
import "@apps/delino-gateway/console.css";
import { createRoot } from "react-dom/client";
import { App } from "./App.tsx";
import { readConsoleConfig } from "./config.ts";

const root = document.getElementById("root");
if (!root) {
  throw new Error("Missing #root element");
}

const config = readConsoleConfig(import.meta.env, {
  production: import.meta.env.PROD === true,
});

// The embedded console closes its dialogs in an effect cleanup. Strict Mode
// repeats effects in development, and the queued close event would remove the
// dialog that just opened. Add Strict Mode when the console supports it.
createRoot(root).render(<App config={config} />);
