// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

test("a Usage refresh keeps focus in the filter being edited", async () => {
  let usageListCalls = 0;
  let finishRefresh: (() => void) | undefined;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    if (action === "usage.list" && ++usageListCalls === 2) {
      await new Promise<void>((resolve) => {
        finishRefresh = resolve;
      });
    }
    const result =
      action === "identity.list"
        ? {
            Actor: "owner",
            InstallationOwner: true,
            Users: [{ ID: "owner", Email: "owner@example.org" }],
            Organizations: [],
            Teams: [],
            Workspaces: [{ ID: "w", Name: "Workspace one" }],
            Services: [],
            Bindings: [],
            Permissions: { w: ["manage", "view"] },
          }
        : [];
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/usage");
  render(<Console />);

  const refresh = await screen.findByRole("button", { name: "Refresh" });
  const provider = await screen.findByRole("textbox", { name: "Provider" });
  await waitFor(() =>
    expect(document.activeElement).toBe(
      screen.getByRole("heading", { name: "Usage" }),
    ),
  );
  await new Promise((resolve) => setTimeout(resolve, 5));
  fireEvent.click(refresh);
  await waitFor(() => expect(finishRefresh).toBeDefined());

  provider.focus();
  fireEvent.change(provider, { target: { value: "anthropic" } });
  expect(document.activeElement).toBe(provider);
  finishRefresh?.();
  await screen.findByRole("button", { name: "Apply" });
  await waitFor(() => expect(document.activeElement).toBe(provider));
});
