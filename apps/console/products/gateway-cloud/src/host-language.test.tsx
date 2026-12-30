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
import * as gateway from "@apps/gateway/embed" with { rstest: "importActual" };
import GatewayCloud from "./embed.tsx";

// The workspace is replaced by a draft field: only a mounted field keeps it.
rs.mock("@apps/gateway/embed", () => ({
  ...gateway,
  Workspace: () => <input aria-label="Draft" />,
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
    <GatewayCloud
      organizationId="studio"
      origin="https://api.example"
      lang={lang}
      token={async () => "token"}
      onSignOut={() => {}}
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
    await screen.findByText("Could not load 한국어.", { exact: false }),
  ).toBeTruthy();
  expect(document.querySelector(".dui-host-banner")).not.toBeNull();
  expect(onReset).not.toHaveBeenCalled();
  expect(screen.getByRole("textbox", { name: "Draft" })).toBe(draft);
  expect(draft.value).toBe("unsent");

  network.offline = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(document.documentElement.lang).toBe("ko"));
  await waitFor(() =>
    expect(
      screen.queryByText("Could not load 한국어.", { exact: false }),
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
    await screen.findByText("Could not load 한국어.", { exact: false }),
  ).toBeTruthy();
  expect(screen.getByRole("textbox", { name: "Draft" })).toBeTruthy();
  expect(onReset).not.toHaveBeenCalled();
});
