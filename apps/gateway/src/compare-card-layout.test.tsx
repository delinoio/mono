// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");

/** The declarations of the first rule that contains this selector. */
function declarations(selector: string): string {
  const marker = `${selector} {`;
  const start = css.indexOf(marker);
  expect(start).toBeGreaterThan(-1);
  const open = start + marker.length - 1;
  return css.slice(open + 1, css.indexOf("}", open));
}

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  window.localStorage.clear();
  rs.restoreAllMocks();
});

// Layout is not computed in happy-dom, so this test pins the rules that keep
// long provider names and model IDs inside each comparison card. Verified in
// Chromium at 320, 390 and 1280 px with an 88-character unbroken provider name
// and model ID: without them the first card ended at x=291, x=361 and x=633
// while its badge ended at x=734, x=734 and x=986, and the dialog scrolled
// horizontally at 320 and 390 px; with them each heading and badge stays
// inside its card and the dialog does not scroll horizontally.
test("comparison card headings and provider badges wrap inside the card", () => {
  const head = declarations(".compare-card-head");
  expect(head).toContain("min-width: 0;");
  const heading = declarations(".compare-card h3");
  expect(heading).toContain("min-width: 0;");
  expect(heading).toContain("overflow-wrap: anywhere;");
  const badge = declarations(".compare-card .badge");
  expect(badge).toContain("max-width: 100%;");
  expect(badge).toContain("overflow-wrap: anywhere;");
  expect(badge).toContain("white-space: normal;");
});

const longProvider = "p".repeat(88);
const longModel = "m".repeat(88);

async function compareModels(models: Values[], compared: Values[]) {
  const calls: { action: string; input: Values }[] = [];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view"] },
    },
    "model.review": [],
    "model.list": models,
    "model.compare": compared,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    calls.push({ action, input: JSON.parse(inputJson) });
    return Response.json({ resultJson: JSON.stringify(results[action] ?? []) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models");
  render(<Console />);
  await screen.findByRole("region", { name: "Models table" });
  for (const model of models) {
    fireEvent.click(
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: `Select ${String(model.ID)} from ${String(model.Provider)} for comparison`,
      }),
    );
  }
  fireEvent.click(screen.getByRole("button", { name: "Compare selected (2)" }));
  await screen.findByRole("heading", { name: "Compare models" });
  return {
    calls,
    cards: Array.from(document.querySelectorAll<HTMLElement>(".compare-card")),
  };
}

test("a long provider name stays inside its model comparison card", async () => {
  const models = [
    { Provider: longProvider, ID: "m1" },
    { Provider: "short", ID: "m2" },
  ];
  const { calls, cards } = await compareModels(models, models);
  expect(calls.find((call) => call.action === "model.compare")?.input).toEqual({
    Models: models,
  });
  expect(cards).toHaveLength(2);
  const [longCard, shortCard] = cards;
  expect(within(longCard!).getByRole("heading", { level: 3 }).textContent).toBe(
    `${longProvider} / m1`,
  );
  expect(
    longCard!.querySelector(".compare-card-head .badge")?.textContent,
  ).toBe(longProvider);
  expect(
    within(shortCard!).getByRole("heading", { level: 3 }).textContent,
  ).toBe("short / m2");
  expect(
    shortCard!.querySelector(".compare-card-head .badge")?.textContent,
  ).toBe("short");
});

test("a long model ID stays inside its model comparison card", async () => {
  const models = [
    { Provider: "alpha", ID: longModel },
    { Provider: "beta", ID: "m2" },
  ];
  const { calls, cards } = await compareModels(models, models);
  expect(calls.find((call) => call.action === "model.compare")?.input).toEqual({
    Models: models,
  });
  expect(cards).toHaveLength(2);
  const [longCard, shortCard] = cards;
  expect(within(longCard!).getByRole("heading", { level: 3 }).textContent).toBe(
    `alpha / ${longModel}`,
  );
  expect(
    within(shortCard!).getByRole("heading", { level: 3 }).textContent,
  ).toBe("beta / m2");
  expect(
    longCard!.querySelector(".compare-card-head .badge")?.textContent,
  ).toBe("alpha");
  expect(
    shortCard!.querySelector(".compare-card-head .badge")?.textContent,
  ).toBe("beta");
});
