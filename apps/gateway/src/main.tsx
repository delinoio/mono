// SPDX-License-Identifier: Apache-2.0
import { escapeInAppBrowser } from "delino-ui/in-app-browser";
import { createRoot } from "react-dom/client";
import { Console } from "./console";
import { LanguageProvider, loadInitialLanguage } from "./language";

const root = createRoot(document.getElementById("root")!);

// Load the selected catalog first, so that the first render uses it.
void loadInitialLanguage().then(async (initial) => {
  await escapeInAppBrowser(initial);
  root.render(
    <LanguageProvider initial={initial}>
      <Console />
    </LanguageProvider>,
  );
});
