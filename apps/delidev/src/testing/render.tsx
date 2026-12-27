// SPDX-License-Identifier: Apache-2.0
import { QueryClientProvider } from "@tanstack/react-query";
import { act, render } from "@testing-library/react";
import type { ComponentProps } from "react";
import { App } from "../App.tsx";
import { I18nProvider } from "../i18n.ts";
import source from "../../i18n/messages/en.json";
import { setBackend } from "../ipc.ts";
import { createQueryClient } from "../queries.ts";
import type { FakeBackend } from "./fake-backend.ts";

/** Shows the app at a route with a fake Rust shell. */
export function renderApp(
  backend: FakeBackend,
  route = "#/",
  initial: ComponentProps<typeof I18nProvider>["initial"] = {
    lang: "en",
    messages: source,
  },
) {
  setBackend(backend);
  window.location.hash = route;
  return render(
    <I18nProvider initial={initial}>
      <QueryClientProvider client={createQueryClient()}>
        <App />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

/** Follows a link, because happy-dom does not load a fragment link. */
export async function go(route: string) {
  await act(async () => {
    window.location.hash = route;
    window.dispatchEvent(new HashChangeEvent("hashchange"));
  });
}
