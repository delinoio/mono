// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import * as actual from "delino-i18n/react" with { rstest: "importActual" };
import OwnSand from "./embed.tsx";

// The workspace is replaced by a draft field: only a mounted field keeps it.
rs.mock("./App.tsx", () => ({
  Console: () => <input aria-label="Draft" />,
}));

// Catalog downloads fail while the network is down.
const network = rs.hoisted(() => ({ offline: false }));
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        if (network.offline) throw new TypeError("Failed to fetch");
        return options.load(lang);
      },
    }),
}));

beforeEach(() => {
  localStorage.clear();
  network.offline = true;
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

const onReset = rs.fn();

function embed(lang: string) {
  return (
    <OwnSand
      organizationPath="/orgs/acme"
      organizationId="studio"
      userId="alice"
      origin="https://api.example"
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

test("returning to the current language removes the failure", async () => {
  rs.spyOn(console, "error").mockImplementation(() => {});
  const view = render(embed("en"));
  await screen.findByRole("textbox", { name: "Draft" });
  view.rerender(embed("ko"));
  expect(
    await screen.findByText("The language could not be loaded.", {
      exact: false,
    }),
  ).toBeTruthy();
  view.rerender(embed("en"));
  expect(
    screen.queryByText("The language could not be loaded.", { exact: false }),
  ).toBeNull();
});
