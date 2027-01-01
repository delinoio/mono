// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import SandCrew from "./embed.tsx";

// The workspace is replaced by a draft field: only a mounted field keeps it.
rs.mock("./App.tsx", () => ({
  OrgPage: () => <input aria-label="Draft" />,
}));
rs.mock("./components/shell.tsx", () => ({
  OrgShell: ({ children }: { children: ReactNode }) => <main>{children}</main>,
}));

// Catalog downloads fail while the network is down.
const network = rs.hoisted(() => ({
  offline: false,
  hold: null as { lang: string; promise: Promise<void> } | null,
}));
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        if (network.offline) throw new TypeError("Failed to fetch");
        const hold = network.hold;
        if (hold?.lang === lang) await hold.promise;
        return options.load(lang);
      },
    }),
}));

beforeEach(() => {
  localStorage.clear();
  window.history.replaceState(null, "", "/orgs/acme/sandcrew/sessions/new");
  network.offline = true;
  network.hold = null;
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

const onReset = rs.fn();

function embed(lang: string) {
  return (
    <SandCrew
      organizationPath="/orgs/acme"
      organizationId="studio"
      userId="alice"
      lang={lang}
      token={async () => "token"}
      onSignOut={async () => {}}
      onReset={onReset}
    />
  );
}

test("a failed translation keeps the workspace and can be retried", async () => {
  onReset.mockClear();
  rs.spyOn(console, "error").mockImplementation(() => {});
  const view = render(embed("en"));
  const draft = await screen.findByRole<HTMLInputElement>("textbox", {
    name: "Draft",
  });
  fireEvent.change(draft, { target: { value: "unsent" } });

  view.rerender(embed("ko"));
  expect(
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    }),
  ).toBeTruthy();
  expect(onReset).not.toHaveBeenCalled();
  expect(screen.getByRole("textbox", { name: "Draft" })).toBe(draft);
  expect(draft.value).toBe("unsent");

  network.offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
  await waitFor(() =>
    expect(
      screen.queryByText("The language could not be loaded.", { exact: false }),
    ).toBeNull(),
  );
  expect(screen.getByRole("textbox", { name: "Draft" })).toBe(draft);
  expect(draft.value).toBe("unsent");
  expect(onReset).not.toHaveBeenCalled();
});

for (const lang of ["ko", "de", "fr"]) {
  test(`shows loading while the initial ${lang} catalog is pending`, async () => {
    onReset.mockClear();
    localStorage.setItem(
      "delino.language.selection",
      JSON.stringify({ lang, generation: 1 }),
    );
    let release: () => void = () => {};
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers. Remove this wrapper when the lib includes ES2024.
    network.hold = {
      lang,
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
    };
    network.offline = false;
    render(embed(lang));

    const status = await screen.findByRole("status", { name: "Loading" });
    expect(status.getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByRole("textbox", { name: "Draft" })).toBeNull();

    network.hold = null;
    release();
    expect(await screen.findByRole("textbox", { name: "Draft" })).toBeTruthy();
    expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
    expect(onReset).not.toHaveBeenCalled();
  });
}

test("a missing embedded path keeps product navigation and recovery", async () => {
  window.history.replaceState(null, "", "/orgs/acme/sandcrew/misc");
  network.offline = false;

  render(embed("en"));

  expect(
    await screen.findByRole("heading", { name: "Page not found" }),
  ).toBeTruthy();
  expect(screen.getByRole("main")).toBeTruthy();
  expect(
    screen.getByRole("link", { name: "Sessions" }).getAttribute("href"),
  ).toBe("/orgs/acme/sandcrew");
});

test("a translation that fails on the first load keeps the session", async () => {
  onReset.mockClear();
  rs.spyOn(console, "error").mockImplementation(() => {});
  localStorage.setItem(
    "delino.language.selection",
    JSON.stringify({ lang: "ko", generation: 1 }),
  );
  render(embed("ko"));
  expect(
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    }),
  ).toBeTruthy();
  expect(screen.getByRole("textbox", { name: "Draft" })).toBeTruthy();
  expect(onReset).not.toHaveBeenCalled();
});
