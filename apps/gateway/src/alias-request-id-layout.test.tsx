// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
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
  rs.restoreAllMocks();
});

// Layout is not computed in happy-dom, so this test pins the rule that keeps
// the simulation request ID inside its decision card. In Chromium at 360, 390
// and 1280 px with a 36-character request UUID and a 359 px unwrapped badge,
// the rule wraps the badge inside the card without widening the page.
test("the simulation request ID badge wraps inside the decision preview card", async () => {
  const rule = declarations(".decision-preview .card-header .badge");
  expect(rule).toContain("max-width: 100%;");
  expect(rule).toContain("overflow-wrap: anywhere;");
  expect(rule).toContain("white-space: normal;");

  const requestId = "12345678-1234-1234-1234-123456789abc";
  expect(requestId).toHaveLength(36);
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use"] },
    },
    "alias.list": [{ Name: "alpha", Routes: [] }],
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "simulate") {
      return Response.json({
        requestId,
        resultJson: JSON.stringify({
          Routes: [{ Provider: "north", Model: "small", Cost: 1200 }],
          Quotes: [{ Expected: 1200, Maximum: 2400, Known: true }],
          Denied: [],
          Denial: "",
          Selected: 0,
        }),
      });
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for alpha" });

  fireEvent.click(screen.getByRole("button", { name: "Simulate alpha" }));
  fireEvent.change(screen.getByLabelText("Virtual key ID"), {
    target: { value: "vk_1" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Simulate routing" }));
  expect(await screen.findByText(`Request ID ${requestId}`)).toBeTruthy();
  await waitFor(() => {
    const button = screen.getByRole("button", {
      name: "Simulate routing",
    }) as HTMLButtonElement;
    expect(button.disabled).toBe(false);
  });

  const preview = screen
    .getByRole("heading", { name: "Decision preview" })
    .closest("article") as HTMLElement;
  expect(preview.classList.contains("decision-preview")).toBe(true);
  const badge = preview.querySelector(".card-header .badge") as HTMLElement;
  expect(badge.textContent).toBe(`Request ID ${requestId}`);
  expect(preview.contains(badge)).toBe(true);
});
