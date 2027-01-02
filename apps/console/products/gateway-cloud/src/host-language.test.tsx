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

// The workspace is replaced by a heading and a draft field: only a mounted
// field keeps the draft, and the heading shows the inherited language.
rs.mock("@apps/gateway/embed", () => ({
  ...gateway,
  Workspace: () => (
    <>
      <h1>Aliases</h1>
      <input aria-label="Draft" />
    </>
  ),
}));

// Catalog downloads fail while the network is down.
const network = rs.hoisted(() => ({
  offline: false,
  requests: [] as string[],
  hold: null as { lang: string; promise: Promise<void> } | null,
}));
rs.mock("delino-i18n/react", () => ({
  ...actual,
  createI18n: (options: Parameters<typeof actual.createI18n>[0]) =>
    actual.createI18n({
      ...options,
      load: async (lang) => {
        network.requests.push(lang);
        if (network.offline) throw new TypeError("Failed to fetch");
        const hold = network.hold;
        if (hold?.lang === lang) await hold.promise;
        return options.load(lang);
      },
    }),
}));

beforeEach(() => {
  localStorage.clear();
  document.documentElement.lang = "en";
  network.offline = true;
  network.requests.length = 0;
  network.hold = null;
});

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

const onReset = rs.fn();

function nearestLanguage(element: Element) {
  return element.closest("[lang]")?.getAttribute("lang") ?? null;
}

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

for (const { lang, label } of [
  { lang: "fr", label: "Français" },
  { lang: "ja", label: "日本語" },
]) {
  test(`retrying ${label} declares the workspace language and ignores another retry`, async () => {
    onReset.mockClear();
    rs.spyOn(console, "error").mockImplementation(() => {});
    const view = render(embed("en"));
    const heading = await screen.findByRole("heading", { name: "Aliases" });
    expect(nearestLanguage(heading)).toBe("en");
    const draft = await screen.findByRole<HTMLInputElement>("textbox", {
      name: "Draft",
    });
    fireEvent.change(draft, { target: { value: "unsent" } });

    // The Console shell translates while only the Gateway translation fails.
    document.documentElement.lang = lang;
    view.rerender(embed(lang));
    const failure = await screen.findByText(`Could not load ${label}.`, {
      exact: false,
    });
    expect(document.documentElement.lang).toBe(lang);
    expect(nearestLanguage(failure)).toBe("en");
    expect(
      nearestLanguage(screen.getByRole("heading", { name: "Aliases" })),
    ).toBe("en");
    expect(network.requests.filter((item) => item === lang)).toHaveLength(1);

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
    const retry = screen.getByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    await waitFor(() =>
      expect(network.requests.filter((item) => item === lang)).toHaveLength(2),
    );
    await waitFor(() =>
      expect(
        document.querySelector<HTMLElement>(".dui-host-banner [role='status']"),
      ).not.toBeNull(),
    );
    const status = document.querySelector<HTMLElement>(
      ".dui-host-banner [role='status']",
    )!;
    expect(status.getAttribute("aria-busy")).toBe("true");
    expect(status.textContent).toContain("Loading…");
    expect(retry.getAttribute("aria-busy")).toBe("true");
    expect(retry.getAttribute("aria-disabled")).toBe("true");
    expect(screen.queryByRole("alert")).toBeNull();
    fireEvent.click(retry);
    expect(network.requests.filter((item) => item === lang)).toHaveLength(2);

    network.hold = null;
    release();
    await waitFor(() => expect(document.documentElement.lang).toBe(lang));
    await waitFor(() =>
      expect(
        screen.queryByText(`Could not load ${label}.`, { exact: false }),
      ).toBeNull(),
    );
    await waitFor(() =>
      expect(document.querySelector(".dui-host-banner")).toBeNull(),
    );
    expect(
      nearestLanguage(screen.getByRole("heading", { name: "Aliases" })),
    ).toBe(lang);
    expect(screen.getByRole("textbox", { name: "Draft" })).toBe(draft);
    expect(draft.value).toBe("unsent");
    expect(onReset).not.toHaveBeenCalled();
  });
}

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
